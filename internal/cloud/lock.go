package cloud

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"argus/internal/config"
	"argus/internal/lockbox"
)

// ScratchPattern names the scratch file a locked copy is written to. It matches the half-saved files OpenQueueIn
// clears away, should a stop ever leave one behind.
const ScratchPattern = ".queue-locked-*"

// NewUploader builds the uploader the settings ask for. It is nil when cloud upload is off. With a locking key every
// file is locked before it is sent; a plain uploader is returned only when the settings say CLOUD_ENCRYPT=off, and
// settings with neither are refused. scratch is the private folder locked copies pass through.
func NewUploader(c config.Cloud, scratch string) (Uploader, error) {
	if !c.On() {
		return nil, nil
	}
	if err := c.UploadCheck(); err != nil {
		return nil, err
	}
	s3, err := NewS3(c)
	if err != nil {
		return nil, err
	}
	if c.LockKey.IsZero() {
		return s3, nil
	}
	return Locking(s3, c.LockKey, scratch), nil
}

// CopyProblem is what the log says when the locked copy of a recording could not be written on this machine. The
// page keeps FileProblem for it.
const CopyProblem = "the locked copy of a recording could not be written to this machine's storage, which may be full; the recording itself is untouched"

// LockProblem is what the log says when a recording could be read but not locked. The page keeps FileProblem for it.
const LockProblem = "a recording could not be locked, so it was not sent"

// UploadNotice is the line the app logs when it starts about how clips leave this machine: unlocked, or locked and
// with which key number, so the owner can compare the number with their unlocking key's. It is empty when cloud
// upload is off.
func UploadNotice(c config.Cloud) string {
	switch {
	case !c.On():
		return ""
	case c.LockKey.IsZero():
		return fmt.Sprintf("argus: warning: cloud upload is set up for bucket %s and clips are uploaded unlocked (CLOUD_ENCRYPT=off), so whoever runs the storage can watch them", c.Bucket)
	}
	return fmt.Sprintf("argus: cloud upload is set up for bucket %s; every clip is locked on this machine before it is uploaded, with key number %s. Only the unlocking key with the same number can open them", c.Bucket, c.LockKey.Number())
}

// Locking returns an uploader that locks each file with key and hands next the locked copy under the file's name
// plus lockbox.Suffix; next never sees the file itself. The locked copy goes through a scratch file in dir that has
// no name on disk while it is in use, so it needs no more memory than a plain upload and leaves nothing behind.
func Locking(next Uploader, key lockbox.PublicKey, dir string) Uploader {
	return LockingWith(next, key, func() (*os.File, error) { return os.CreateTemp(dir, ScratchPattern) })
}

// LockingWith is Locking with the scratch file for each locked copy made by scratch: a new, empty file, which the
// uploader removes and closes.
func LockingWith(next Uploader, key lockbox.PublicKey, scratch func() (*os.File, error)) Uploader {
	return &locking{next: next, key: key, scratch: scratch}
}

type locking struct {
	next    Uploader
	key     lockbox.PublicKey
	scratch func() (*os.File, error)
}

func (l *locking) Upload(ctx context.Context, key string, f *os.File) error {
	tmp, err := l.scratch()
	if err != nil {
		return &Failure{Plain: FileProblem, Log: CopyProblem, Cause: "the locked copy could not be started: " + plainFileError(err).Error()}
	}
	defer tmp.Close()
	if err := os.Remove(tmp.Name()); err != nil {
		defer os.Remove(tmp.Name())
	}
	copy := &noting{to: tmp}
	if _, err := lockbox.Lock(copy, f, l.key, key); err != nil {
		switch {
		case copy.err != nil:
			return &Failure{Plain: FileProblem, Log: CopyProblem, Cause: plainFileError(copy.err).Error()}
		case errors.Is(err, lockbox.ErrReading):
			return &Failure{Plain: FileProblem, Cause: "the recording could not be locked: " + plainFileError(err).Error()}
		}
		return &Failure{Plain: FileProblem, Log: LockProblem, Cause: plainFileError(err).Error()}
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return &Failure{Plain: FileProblem, Log: CopyProblem, Cause: "the locked copy could not be read back: " + plainFileError(err).Error()}
	}
	return l.next.Upload(ctx, key+lockbox.Suffix, tmp)
}

// noting passes writes on and keeps the first failure, so a failure to write the locked copy can be told from a
// failure to read the recording.
type noting struct {
	to  io.Writer
	err error
}

func (n *noting) Write(b []byte) (int, error) {
	written, err := n.to.Write(b)
	if err != nil && n.err == nil {
		n.err = err
	}
	return written, err
}
