// Package lockbox locks (encrypts) a clip with the owner's public key before it leaves the hub, and unlocks it again
// with the private key the owner keeps elsewhere. The hub holds only the public key: it can lock, never unlock.
//
// It is HPKE (RFC 9180) in base mode with DHKEM(X25519, HKDF-SHA256), HKDF-SHA256 and AES-256-GCM, all from
// the standard library. A clip is sealed in chunks of ChunkSize bytes, in order, with one HPKE context per file; the
// last chunk is marked, so a changed, cut short, reordered or shortened file does not unlock. The file layout is
// written out in docs/ARCHITECTURE.md.
package lockbox

import (
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// The layout of a locked file, version 1.
const (
	// Magic starts every locked file.
	Magic = "ARGUSENC"
	// Version is the layout version this package writes and reads.
	Version = 1
	// ChunkSize is how many bytes of the clip go into each sealed chunk; only the last chunk may hold fewer.
	ChunkSize = 64 << 10
	// TagSize is how much longer a sealed chunk is than what it holds.
	TagSize = 16
	// MaxName is the longest name a locked file may carry.
	MaxName = 1024
	// Suffix is added to the name of a locked file, so it is recognisable in the storage.
	Suffix = ".enc"

	keyIDSize  = 8
	encSize    = 32
	fixedSize  = len(Magic) + 1 + keyIDSize + 2
	sealedSize = ChunkSize + TagSize
)

// ErrReading marks a failure of Lock to read the clip it was given, as opposed to locking or writing it.
var ErrReading = errors.New("reading it")

// Additional data of a sealed chunk: whether more chunks follow it or it is the last.
var (
	moreFollows = []byte{0}
	lastChunk   = []byte{1}
)

// Why a file did not unlock. The text is for the owner. The version and the key number at the start of a file are
// read before anything in it can be checked, so ErrVersion and ErrWrongKey say what the file is marked as and leave
// room for a damaged or changed file.
var (
	ErrNotLocked = errors.New("this is not a file locked by argus")
	ErrVersion   = errors.New("this file is marked as locked in a way this version of argus does not know: either it is damaged, or a newer argus locked it. Download it again; if it still does not open, try the newest argus")
	ErrWrongKey  = errors.New("this unlocking key does not fit this file")
	ErrDamaged   = errors.New("the locked file is damaged or incomplete; download it again")
)

// WrongKeyError is the ErrWrongKey a file is refused with: Locked is the key number the file is marked with, Given
// the key number of the unlocking key that was tried. Neither is a secret.
type WrongKeyError struct {
	Locked, Given string
}

func (e *WrongKeyError) Error() string {
	return fmt.Sprintf("%v: the file is marked as locked with key number %s, and the key given has key number %s. Use the unlocking key with number %s; if you have none, the file is damaged or was not locked for you",
		ErrWrongKey, e.Locked, e.Given, e.Locked)
}

// Is makes errors.Is(err, ErrWrongKey) hold for a WrongKeyError.
func (e *WrongKeyError) Is(target error) bool { return target == ErrWrongKey }

// Label is what the start of a locked file says about it: the key number it is marked with and the name it carries.
// Nothing in it is proven until Unlock has opened the whole file.
type Label struct {
	KeyNumber string
	Name      string
}

// ReadLabel reads the label from the start of a locked file and nothing after it, so the bytes it took can be put
// back in front of the rest for Unlock.
func ReadLabel(src io.Reader) (Label, error) {
	fixed, name, err := readHead(src, 0)
	if err != nil {
		return Label{}, err
	}
	if !utf8.Valid(name) {
		return Label{}, ErrDamaged
	}
	return Label{KeyNumber: number(idIn(fixed)), Name: string(name)}, nil
}

// readHead reads the fixed start of a locked file and the name, plus extra bytes that follow the name.
func readHead(src io.Reader, extra int) (fixed, rest []byte, err error) {
	fixed = make([]byte, fixedSize)
	n, err := io.ReadFull(src, fixed)
	short := err == io.EOF || err == io.ErrUnexpectedEOF
	switch {
	case err != nil && !short:
		return nil, nil, fmt.Errorf("unlocking a clip: reading the locked file: %w", err)
	case n < len(Magic) || string(fixed[:len(Magic)]) != Magic:
		return nil, nil, ErrNotLocked
	case short:
		return nil, nil, ErrDamaged
	case fixed[len(Magic)] != Version:
		return nil, nil, ErrVersion
	}
	nameLen := int(binary.BigEndian.Uint16(fixed[fixedSize-2:]))
	if nameLen > MaxName {
		return nil, nil, ErrDamaged
	}
	rest = make([]byte, nameLen+extra)
	if _, err := io.ReadFull(src, rest); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, nil, ErrDamaged
		}
		return nil, nil, fmt.Errorf("unlocking a clip: reading the locked file: %w", err)
	}
	return fixed, rest, nil
}

func idIn(fixed []byte) [keyIDSize]byte {
	return [keyIDSize]byte(fixed[len(Magic)+1 : len(Magic)+1+keyIDSize])
}

func kem() hpke.KEM { return hpke.DHKEM(ecdh.X25519()) }

// LockedSize is the size of the locked file for a clip of plain bytes carried under name.
func LockedSize(plain int64, name string) int64 {
	chunks := max((plain+ChunkSize-1)/ChunkSize, 1)
	return int64(fixedSize+len(name)+encSize) + plain + chunks*TagSize
}

// header builds the part of a locked file that comes before the encapsulated key. It is also the HPKE info, so a
// change to any byte of it makes every chunk fail to open.
func header(to PublicKey, name string) []byte {
	h := make([]byte, 0, fixedSize+len(name))
	h = append(h, Magic...)
	h = append(h, Version)
	h = append(h, to.id[:]...)
	h = binary.BigEndian.AppendUint16(h, uint16(len(name)))
	return append(h, name...)
}

// Lock reads the clip from src and writes it to dst locked for the holder of to's private key. name is carried in
// the file and checked when it is unlocked, so a locked file that is renamed or swapped for another still says what
// it really is; it is not hidden. Lock holds one chunk in memory at a time and returns how many bytes it wrote.
func Lock(dst io.Writer, src io.Reader, to PublicKey, name string) (int64, error) {
	if to.key == nil {
		return 0, errors.New("locking a clip: there is no locking key")
	}
	if len(name) > MaxName || !utf8.ValidString(name) {
		return 0, errors.New("locking a clip: its name is too long or not text")
	}
	head := header(to, name)
	enc, sender, err := hpke.NewSender(to.key, hpke.HKDFSHA256(), hpke.AES256GCM(), head)
	if err != nil {
		return 0, fmt.Errorf("locking a clip: preparing the lock: %w", err)
	}
	if len(enc) != encSize {
		return 0, errors.New("locking a clip: the lock came out with an unexpected size")
	}
	var written int64
	put := func(b []byte) error {
		n, err := dst.Write(b)
		written += int64(n)
		if err != nil {
			return fmt.Errorf("locking a clip: writing the locked copy: %w", err)
		}
		return nil
	}
	if err := put(append(head, enc...)); err != nil {
		return written, err
	}
	chunks := chunker{src: src, buf: make([]byte, ChunkSize)}
	for {
		plain, last, err := chunks.next()
		if err != nil {
			return written, fmt.Errorf("locking a clip: %w: %w", ErrReading, err)
		}
		aad := moreFollows
		if last {
			aad = lastChunk
		}
		sealed, err := sender.Seal(aad, plain)
		if err != nil {
			return written, fmt.Errorf("locking a clip: sealing a chunk: %w", err)
		}
		if err := put(sealed); err != nil {
			return written, err
		}
		if last {
			return written, nil
		}
	}
}

// Unlock reads a locked file from src and writes the clip to dst. It returns the name the file was locked under.
// Chunks are written to dst as they are opened, so when Unlock fails part-way dst holds the start of the clip and
// the caller must throw it away: only a nil error means dst is the whole clip, unchanged.
func Unlock(dst io.Writer, src io.Reader, with PrivateKey) (name string, err error) {
	if with.key == nil {
		return "", errors.New("unlocking a clip: there is no unlocking key")
	}
	fixed, rest, err := readHead(src, encSize)
	if err != nil {
		return "", err
	}
	nameLen := len(rest) - encSize
	pub := with.Public()
	if locked := idIn(fixed); locked != pub.id {
		return "", &WrongKeyError{Locked: number(locked), Given: number(pub.id)}
	}
	head := append(fixed, rest[:nameLen]...)
	recipient, err := hpke.NewRecipient(rest[nameLen:], with.key, hpke.HKDFSHA256(), hpke.AES256GCM(), head)
	if err != nil {
		return "", ErrDamaged
	}
	chunks := chunker{src: src, buf: make([]byte, sealedSize)}
	for first := true; ; first = false {
		sealed, last, err := chunks.next()
		if err != nil {
			return "", fmt.Errorf("unlocking a clip: reading the locked file: %w", err)
		}
		aad := moreFollows
		if last {
			aad = lastChunk
		}
		plain, err := recipient.Open(aad, sealed)
		if err != nil || len(plain) == 0 && !first {
			return "", ErrDamaged
		}
		if _, err := dst.Write(plain); err != nil {
			return "", fmt.Errorf("unlocking a clip: writing the clip: %w", err)
		}
		if last {
			if !utf8.Valid(rest[:nameLen]) {
				return "", ErrDamaged
			}
			return string(rest[:nameLen]), nil
		}
	}
}

// chunker cuts a stream into pieces of len(buf) bytes and says which piece is the last. A stream whose length is an
// exact number of pieces ends with a full last piece; an empty stream is one empty last piece.
type chunker struct {
	src    io.Reader
	buf    []byte
	ahead  byte
	primed bool
}

// next returns the next piece, valid until the following call, and whether it is the last one. Only a plain end of
// the stream ends it; any other failure to read is returned, never taken for the end.
func (c *chunker) next() (piece []byte, last bool, err error) {
	have := 0
	if c.primed {
		c.buf[0], have, c.primed = c.ahead, 1, false
	}
	n, ended, err := fill(c.src, c.buf[have:])
	have += n
	if err != nil {
		return nil, false, err
	}
	if ended {
		return c.buf[:have], true, nil
	}
	var one [1]byte
	_, ended, err = fill(c.src, one[:])
	if err != nil {
		return nil, false, err
	}
	if ended {
		return c.buf, true, nil
	}
	c.ahead, c.primed = one[0], true
	return c.buf, false, nil
}

// fill reads into buf until it is full or src ends with io.EOF, and says which.
func fill(src io.Reader, buf []byte) (n int, ended bool, err error) {
	for n < len(buf) {
		m, err := src.Read(buf[n:])
		n += m
		switch {
		case err == io.EOF:
			return n, n < len(buf), nil
		case err != nil:
			return n, false, err
		}
	}
	return n, false, nil
}

func keyID(public []byte) [keyIDSize]byte {
	sum := sha256.Sum256(public)
	return [keyIDSize]byte(sum[:keyIDSize])
}

// number writes a key id the way people compare it: sixteen characters in four groups.
func number(id [keyIDSize]byte) string {
	return fmt.Sprintf("%X-%X-%X-%X", id[0:2], id[2:4], id[4:6], id[6:8])
}
