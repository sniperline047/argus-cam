package lockbox_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"argus/internal/lockbox"
)

const clipName = "cam1/2026-12-01/20261201T093000.250Z-58750ms.mp4"

// headSize is the size of everything before the first sealed chunk of a file locked under clipName.
const headSize = 8 + 1 + 8 + 2 + len(clipName) + 32

const sealed = lockbox.ChunkSize + lockbox.TagSize

func newKey(t *testing.T) lockbox.PrivateKey {
	t.Helper()
	k, err := lockbox.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// clip makes n bytes that never repeat within a chunk in a way two chunks could be mistaken for each other.
func clip(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i*31 + i/251 + i/lockbox.ChunkSize*7)
	}
	return out
}

func lock(t *testing.T, plain []byte, to lockbox.PublicKey) []byte {
	t.Helper()
	var out bytes.Buffer
	n, err := lockbox.Lock(&out, bytes.NewReader(plain), to, clipName)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(out.Len()) || n != lockbox.LockedSize(int64(len(plain)), clipName) {
		t.Fatalf("locking %d bytes wrote %d, said %d, LockedSize says %d", len(plain), out.Len(), n, lockbox.LockedSize(int64(len(plain)), clipName))
	}
	return out.Bytes()
}

func unlock(locked []byte, with lockbox.PrivateKey) ([]byte, string, error) {
	var out bytes.Buffer
	name, err := lockbox.Unlock(&out, bytes.NewReader(locked), with)
	return out.Bytes(), name, err
}

var sizes = map[string]int{
	"empty":                     0,
	"one byte":                  1,
	"one byte short of a chunk": lockbox.ChunkSize - 1,
	"exactly one chunk":         lockbox.ChunkSize,
	"one chunk and one byte":    lockbox.ChunkSize + 1,
	"exactly three chunks":      3 * lockbox.ChunkSize,
	"many chunks and a bit":     9*lockbox.ChunkSize + 12345,
}

func TestRoundTripAtEverySize(t *testing.T) {
	key := newKey(t)
	for what, n := range sizes {
		plain := clip(n)
		locked := lock(t, plain, key.Public())
		got, name, err := unlock(locked, key)
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		if !bytes.Equal(got, plain) {
			t.Errorf("%s: the unlocked clip differs from the original", what)
		}
		if name != clipName {
			t.Errorf("%s: name = %q, want %q", what, name, clipName)
		}
		if n >= 64 && bytes.Contains(locked, plain[:64]) {
			t.Errorf("%s: the locked file holds a stretch of the original clip", what)
		}
	}
}

func TestRoundTripThroughReadersThatGiveLittleAtATime(t *testing.T) {
	key := newKey(t)
	plain := clip(2*lockbox.ChunkSize + 77)
	for what, slow := range map[string]func(io.Reader) io.Reader{
		"one byte at a time": iotest.OneByteReader,
		"half at a time":     iotest.HalfReader,
		"data with the end":  iotest.DataErrReader,
	} {
		var locked bytes.Buffer
		if _, err := lockbox.Lock(&locked, slow(bytes.NewReader(plain)), key.Public(), clipName); err != nil {
			t.Fatalf("%s: locking: %v", what, err)
		}
		var out bytes.Buffer
		if _, err := lockbox.Unlock(&out, slow(bytes.NewReader(locked.Bytes())), key); err != nil {
			t.Fatalf("%s: unlocking: %v", what, err)
		}
		if !bytes.Equal(out.Bytes(), plain) {
			t.Errorf("%s: the unlocked clip differs from the original", what)
		}
	}
}

func TestTheSameClipLocksDifferentlyEveryTime(t *testing.T) {
	key := newKey(t)
	plain := clip(1000)
	a, b := lock(t, plain, key.Public()), lock(t, plain, key.Public())
	if bytes.Equal(a[headSize:], b[headSize:]) || bytes.Equal(a[headSize-32:headSize], b[headSize-32:headSize]) {
		t.Error("two locked copies of one clip are the same")
	}
}

func TestAnotherKeyDoesNotUnlock(t *testing.T) {
	key, other := newKey(t), newKey(t)
	locked := lock(t, clip(lockbox.ChunkSize+5), key.Public())
	got, _, err := unlock(locked, other)
	if !errors.Is(err, lockbox.ErrWrongKey) {
		t.Errorf("unlocking with another key: %v, want ErrWrongKey", err)
	}
	var wrong *lockbox.WrongKeyError
	if !errors.As(err, &wrong) || wrong.Locked != key.Public().Number() || wrong.Given != other.Public().Number() {
		t.Errorf("unlocking with another key: %#v; want the key number the file was locked with, %s, and the number of the key that was tried, %s", wrong, key.Public().Number(), other.Public().Number())
	}
	if err != nil && (!strings.Contains(err.Error(), "locked with key number "+key.Public().Number()) || !strings.Contains(err.Error(), "the key given has key number "+other.Public().Number())) {
		t.Errorf("the refusal does not let the owner see which key is which: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("another key still produced %d bytes", len(got))
	}

	forged := bytes.Clone(locked)
	otherLocked := lock(t, nil, other.Public())
	copy(forged[9:17], otherLocked[9:17])
	got, _, err = unlock(forged, other)
	if !errors.Is(err, lockbox.ErrDamaged) || len(got) != 0 {
		t.Errorf("another key, with the file relabelled as that key's: %v and %d bytes, want ErrDamaged and nothing", err, len(got))
	}
}

func TestAnyChangedByteIsCaught(t *testing.T) {
	key := newKey(t)
	plain := clip(2*lockbox.ChunkSize + 500)
	locked := lock(t, plain, key.Public())
	positions := map[int]string{}
	for i := range headSize {
		positions[i] = "in the header"
	}
	for i := headSize; i < len(locked); i += 997 {
		positions[i] = "in a chunk"
	}
	positions[headSize] = "first byte of the first chunk"
	positions[headSize+sealed-1] = "last byte of the first chunk's tag"
	positions[headSize+2*sealed] = "first byte of the last chunk"
	positions[len(locked)-lockbox.TagSize-1] = "last byte of the clip in the last chunk"
	positions[len(locked)-1] = "last byte of the file"
	for pos, where := range positions {
		for _, bit := range []byte{0x01, 0x80} {
			bad := bytes.Clone(locked)
			bad[pos] ^= bit
			got, _, err := unlock(bad, key)
			if err == nil {
				t.Fatalf("a changed byte at %d (%s) went unnoticed", pos, where)
			}
			if !bytes.Equal(got, plain[:len(got)]) {
				t.Fatalf("a changed byte at %d (%s) let changed video through before failing", pos, where)
			}
			if pos < headSize && len(got) != 0 {
				t.Fatalf("a changed header byte at %d still unlocked %d bytes", pos, len(got))
			}
		}
	}
}

func TestHeaderProblemsSayWhatIsWrong(t *testing.T) {
	key := newKey(t)
	locked := lock(t, clip(10), key.Public())
	newer := bytes.Clone(locked)
	newer[8] = 2
	for what, tc := range map[string]struct {
		file []byte
		want error
	}{
		"an empty file":           {nil, lockbox.ErrNotLocked},
		"a plain video":           {append([]byte("\x00\x00\x00\x18ftypisom"), clip(500)...), lockbox.ErrNotLocked},
		"three bytes":             {locked[:3], lockbox.ErrNotLocked},
		"only the magic":          {locked[:8], lockbox.ErrDamaged},
		"a newer layout":          {newer, lockbox.ErrVersion},
		"cut inside the name":     {locked[:25], lockbox.ErrDamaged},
		"cut inside the lock":     {locked[:headSize-1], lockbox.ErrDamaged},
		"header but no chunk":     {locked[:headSize], lockbox.ErrDamaged},
		"a name longer than fits": {append(append(bytes.Clone(locked[:17]), 0xff, 0xff), locked[19:]...), lockbox.ErrDamaged},
	} {
		if _, _, err := unlock(tc.file, key); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", what, err, tc.want)
		}
	}
}

func TestAChangedVersionOrKeyNumberIsNotBlamedOnTheWrongThing(t *testing.T) {
	key := newKey(t)
	locked := lock(t, clip(10), key.Public())
	for _, version := range []byte{0, 2, 0xff} {
		changed := bytes.Clone(locked)
		changed[8] = version
		got, _, err := unlock(changed, key)
		if !errors.Is(err, lockbox.ErrVersion) || len(got) != 0 {
			t.Fatalf("version byte %d: %v and %d bytes, want ErrVersion and nothing", version, err, len(got))
		}
		if !strings.Contains(err.Error(), "damaged") || !strings.Contains(err.Error(), "or a newer argus locked it") || strings.Contains(err.Error(), "was locked by a newer version") {
			t.Errorf("version byte %d: %q; a changed byte in a file from this very version must not be called a newer version for certain", version, err)
		}
	}
	changed := bytes.Clone(locked)
	changed[12] ^= 0x10
	got, _, err := unlock(changed, key)
	if !errors.Is(err, lockbox.ErrWrongKey) || len(got) != 0 {
		t.Fatalf("a changed key number: %v and %d bytes, want ErrWrongKey and nothing", err, len(got))
	}
	if !strings.Contains(err.Error(), "is marked as locked with key number") || !strings.Contains(err.Error(), "damaged") || strings.Contains(err.Error(), "it was locked with a different key") {
		t.Errorf("a changed key number in a file locked with this very key: %q; it must not say for certain that another key locked it", err)
	}
	for _, err := range []error{lockbox.ErrVersion, lockbox.ErrWrongKey, err} {
		if text := err.Error(); strings.Contains(text, "%!") || strings.ContainsAny(text, "\n\t") {
			t.Errorf("not plain words: %q", text)
		}
	}
}

func TestTheLabelIsReadWithoutTheKeyAndWithoutTakingMoreThanItself(t *testing.T) {
	key := newKey(t)
	plain := clip(lockbox.ChunkSize + 77)
	locked := lock(t, plain, key.Public())
	src := bytes.NewReader(locked)
	var taken bytes.Buffer
	label, err := lockbox.ReadLabel(io.TeeReader(src, &taken))
	if err != nil {
		t.Fatal(err)
	}
	if label.Name != clipName || label.KeyNumber != key.Public().Number() {
		t.Errorf("label = %+v, want the name %q and the key number %s", label, clipName, key.Public().Number())
	}
	if taken.Len() != 8+1+8+2+len(clipName) {
		t.Errorf("reading the label took %d bytes, want only the %d before the lock", taken.Len(), 8+1+8+2+len(clipName))
	}
	var out bytes.Buffer
	if name, err := lockbox.Unlock(&out, io.MultiReader(&taken, src), key); err != nil || name != clipName || !bytes.Equal(out.Bytes(), plain) {
		t.Errorf("unlocking with the label put back in front of the rest: %q, %v", name, err)
	}

	newer := bytes.Clone(locked)
	newer[8] = 2
	notText := bytes.Clone(locked)
	notText[19] = 0xff
	for what, tc := range map[string]struct {
		file []byte
		want error
	}{
		"an empty file":           {nil, lockbox.ErrNotLocked},
		"a plain video":           {append([]byte("\x00\x00\x00\x18ftypisom"), clip(500)...), lockbox.ErrNotLocked},
		"only the magic":          {locked[:8], lockbox.ErrDamaged},
		"another layout":          {newer, lockbox.ErrVersion},
		"cut inside the name":     {locked[:25], lockbox.ErrDamaged},
		"a name longer than fits": {append(append(bytes.Clone(locked[:17]), 0xff, 0xff), locked[19:]...), lockbox.ErrDamaged},
		"a name that is not text": {notText, lockbox.ErrDamaged},
	} {
		if label, err := lockbox.ReadLabel(bytes.NewReader(tc.file)); !errors.Is(err, tc.want) || label != (lockbox.Label{}) {
			t.Errorf("%s: %+v, %v; want %v and no label", what, label, err, tc.want)
		}
	}
}

func TestACutShortFileIsCaught(t *testing.T) {
	key := newKey(t)
	for what, n := range map[string]int{"three chunks and a bit": 3*lockbox.ChunkSize + 900, "exactly three chunks": 3 * lockbox.ChunkSize} {
		plain := clip(n)
		locked := lock(t, plain, key.Public())
		cuts := map[string]int{
			"to nothing":                   0,
			"in the header":                20,
			"after the header":             headSize,
			"inside the first chunk":       headSize + 1000,
			"inside the first chunk's tag": headSize + sealed - 3,
			"at the first chunk boundary":  headSize + sealed,
			"one byte into the second":     headSize + sealed + 1,
			"at the second chunk boundary": headSize + 2*sealed,
			"inside the third chunk":       headSize + 2*sealed + 4000,
			"at the third chunk boundary":  headSize + 3*sealed,
			"inside the last chunk's tag":  len(locked) - 5,
			"one byte before the very end": len(locked) - 1,
		}
		for where, at := range cuts {
			if at >= len(locked) {
				continue
			}
			got, _, err := unlock(locked[:at], key)
			if err == nil {
				t.Errorf("%s cut %s (%d of %d bytes) unlocked without complaint", what, where, at, len(locked))
			}
			if !bytes.Equal(got, plain[:len(got)]) {
				t.Errorf("%s cut %s gave out bytes that are not the clip's", what, where)
			}
		}
	}
}

func TestMovedDroppedRepeatedOrAddedChunksAreCaught(t *testing.T) {
	key := newKey(t)
	plain := clip(3*lockbox.ChunkSize + 900)
	locked := lock(t, plain, key.Public())
	head := locked[:headSize]
	chunk := func(i int) []byte {
		return locked[headSize+i*sealed : min(headSize+(i+1)*sealed, len(locked))]
	}
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	other := lock(t, plain, key.Public())
	short := lock(t, plain[:900], key.Public())
	for what, bad := range map[string][]byte{
		"first two chunks swapped":              join(head, chunk(1), chunk(0), chunk(2), chunk(3)),
		"middle chunks swapped":                 join(head, chunk(0), chunk(2), chunk(1), chunk(3)),
		"first chunk dropped":                   join(head, chunk(1), chunk(2), chunk(3)),
		"a middle chunk dropped":                join(head, chunk(0), chunk(2), chunk(3)),
		"last chunk dropped":                    join(head, chunk(0), chunk(1), chunk(2)),
		"a chunk sent twice":                    join(head, chunk(0), chunk(1), chunk(1), chunk(2), chunk(3)),
		"the last chunk sent twice":             join(locked, chunk(3)),
		"one byte added at the end":             join(locked, []byte{0}),
		"a full chunk added at the end":         join(locked, chunk(0)),
		"last chunk moved to the front":         join(head, chunk(3), chunk(0), chunk(1), chunk(2)),
		"only the last chunk":                   join(head, chunk(3)),
		"a chunk from another copy":             join(head, chunk(0), other[headSize+sealed:headSize+2*sealed], chunk(2), chunk(3)),
		"another copy's header":                 join(other[:headSize], locked[headSize:]),
		"another clip's last chunk as the end":  join(head, chunk(0), short[headSize:]),
		"another clip's body under this header": join(head, short[headSize:]),
	} {
		got, _, err := unlock(bad, key)
		if !errors.Is(err, lockbox.ErrDamaged) {
			t.Errorf("%s: %v, want ErrDamaged", what, err)
		}
		if !bytes.Equal(got, plain[:len(got)]) {
			t.Errorf("%s: gave out bytes that are not the clip's from the start", what)
		}
	}
}

func TestTheNameIsPartOfWhatIsChecked(t *testing.T) {
	key := newKey(t)
	locked := lock(t, clip(100), key.Public())
	renamed := bytes.Clone(locked)
	at := bytes.Index(renamed, []byte("cam1/"))
	renamed[at+3] = '2'
	if _, name, err := unlock(renamed, key); !errors.Is(err, lockbox.ErrDamaged) || name != "" {
		t.Errorf("a file relabelled from cam1 to cam2 unlocked as %q with %v", name, err)
	}

	var out bytes.Buffer
	if _, err := lockbox.Lock(&out, strings.NewReader("x"), key.Public(), ""); err != nil {
		t.Fatal(err)
	}
	if _, name, err := unlock(out.Bytes(), key); err != nil || name != "" {
		t.Errorf("a file locked with no name: %q, %v", name, err)
	}
	long := strings.Repeat("n", lockbox.MaxName)
	out.Reset()
	if _, err := lockbox.Lock(&out, strings.NewReader("x"), key.Public(), long); err != nil {
		t.Fatal(err)
	}
	if _, name, err := unlock(out.Bytes(), key); err != nil || name != long {
		t.Errorf("the longest name did not come back: %v", err)
	}
	for what, name := range map[string]string{"too long": long + "n", "not text": "cam\xff1"} {
		out.Reset()
		if _, err := lockbox.Lock(&out, strings.NewReader("x"), key.Public(), name); err == nil || out.Len() != 0 {
			t.Errorf("a name that is %s was accepted", what)
		}
	}
}

type failingWriter struct{ after int }

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.after -= len(p); w.after < 0 {
		return 0, errors.New("disk full")
	}
	return len(p), nil
}

func TestReadAndWriteFailuresAreReported(t *testing.T) {
	key := newKey(t)
	plain := clip(2*lockbox.ChunkSize + 10)
	locked := lock(t, plain, key.Public())
	broken := errors.New("the drive went away")

	for what, src := range map[string]io.Reader{
		"at once":             iotest.ErrReader(broken),
		"after the first":     io.MultiReader(bytes.NewReader(plain[:lockbox.ChunkSize]), iotest.ErrReader(broken)),
		"part-way in a chunk": io.MultiReader(bytes.NewReader(plain[:lockbox.ChunkSize+50]), iotest.ErrReader(broken)),
	} {
		if _, err := lockbox.Lock(io.Discard, src, key.Public(), clipName); !errors.Is(err, broken) {
			t.Errorf("locking a clip that fails to read %s: %v", what, err)
		}
	}
	for what, after := range map[string]int{"the header": 0, "the first chunk": headSize, "the last chunk": headSize + 2*sealed} {
		if _, err := lockbox.Lock(&failingWriter{after: after}, bytes.NewReader(plain), key.Public(), clipName); err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Errorf("locking when writing %s fails: %v", what, err)
		}
	}

	for what, src := range map[string]io.Reader{
		"at once":            iotest.ErrReader(broken),
		"in the header":      io.MultiReader(bytes.NewReader(locked[:30]), iotest.ErrReader(broken)),
		"after one chunk":    io.MultiReader(bytes.NewReader(locked[:headSize+sealed]), iotest.ErrReader(broken)),
		"inside a chunk":     io.MultiReader(bytes.NewReader(locked[:headSize+sealed+9]), iotest.ErrReader(broken)),
		"in the first chunk": io.MultiReader(bytes.NewReader(locked[:headSize+9]), iotest.ErrReader(broken)),
	} {
		_, err := lockbox.Unlock(io.Discard, src, key)
		if !errors.Is(err, broken) || errors.Is(err, lockbox.ErrDamaged) {
			t.Errorf("unlocking a file that fails to read %s: %v, want the read failure, not a damaged file", what, err)
		}
	}
	if _, err := lockbox.Unlock(&failingWriter{after: lockbox.ChunkSize}, bytes.NewReader(locked), key); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("unlocking when writing fails: %v", err)
	}

	if _, err := lockbox.Lock(io.Discard, bytes.NewReader(plain), lockbox.PublicKey{}, clipName); err == nil {
		t.Error("locking with no key was accepted")
	}
	if _, err := lockbox.Unlock(io.Discard, bytes.NewReader(locked), lockbox.PrivateKey{}); err == nil {
		t.Error("unlocking with no key was accepted")
	}
}

// zeros is an endless clip.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

func TestALargeClipIsLockedPieceByPiece(t *testing.T) {
	key := newKey(t)
	const size = 48 << 20
	var out counter
	n, err := lockbox.Lock(&out, io.LimitReader(zeros{}, size), key.Public(), clipName)
	if err != nil {
		t.Fatal(err)
	}
	if n != out.n || n != lockbox.LockedSize(size, clipName) {
		t.Errorf("locked size = %d, written %d, LockedSize says %d", n, out.n, lockbox.LockedSize(size, clipName))
	}
	allocs := testing.AllocsPerRun(1, func() {
		_, _ = lockbox.Lock(io.Discard, io.LimitReader(zeros{}, 4<<20), key.Public(), clipName)
	})
	if allocs > 400 {
		t.Errorf("locking 4 MB made %v allocations; it should make about one per chunk", allocs)
	}
}

// labeled is RFC 9180's LabeledExtract and LabeledExpand for one suite id.
type labeled struct{ suite []byte }

func (l labeled) extract(salt []byte, label string, ikm []byte) []byte {
	prk, err := hkdf.Extract(sha256.New, bytes.Join([][]byte{[]byte("HPKE-v1"), l.suite, []byte(label), ikm}, nil), salt)
	if err != nil {
		panic(err)
	}
	return prk
}

func (l labeled) expand(prk []byte, label string, info []byte, length int) []byte {
	full := bytes.Join([][]byte{binary.BigEndian.AppendUint16(nil, uint16(length)), []byte("HPKE-v1"), l.suite, []byte(label), info}, nil)
	out, err := hkdf.Expand(sha256.New, prk, string(full), length)
	if err != nil {
		panic(err)
	}
	return out
}

// unlockByTheBook unlocks a locked file following only the layout in docs/ARCHITECTURE.md and RFC 9180, with no
// code from the lockbox package and none of the standard library's HPKE.
func unlockByTheBook(locked, privateRaw []byte) (clip []byte, name string, err error) {
	if string(locked[:8]) != "ARGUSENC" || locked[8] != 1 {
		return nil, "", errors.New("not a version 1 locked file")
	}
	nameLen := int(binary.BigEndian.Uint16(locked[17:19]))
	info := locked[:19+nameLen]
	name = string(locked[19 : 19+nameLen])
	enc := locked[19+nameLen : 19+nameLen+32]
	body := locked[19+nameLen+32:]

	private, err := ecdh.X25519().NewPrivateKey(privateRaw)
	if err != nil {
		return nil, "", err
	}
	ephemeral, err := ecdh.X25519().NewPublicKey(enc)
	if err != nil {
		return nil, "", err
	}
	dh, err := private.ECDH(ephemeral)
	if err != nil {
		return nil, "", err
	}
	public := private.PublicKey().Bytes()
	if id := sha256.Sum256(public); !bytes.Equal(id[:8], locked[9:17]) {
		return nil, "", errors.New("the key id is not that of this key")
	}
	kem := labeled{suite: []byte{'K', 'E', 'M', 0x00, 0x20}}
	shared := kem.expand(kem.extract(nil, "eae_prk", dh), "shared_secret", append(bytes.Clone(enc), public...), 32)

	suite := labeled{suite: []byte{'H', 'P', 'K', 'E', 0x00, 0x20, 0x00, 0x01, 0x00, 0x02}}
	context := bytes.Join([][]byte{{0x00}, suite.extract(nil, "psk_id_hash", nil), suite.extract(nil, "info_hash", info)}, nil)
	secret := suite.extract(shared, "secret", nil)
	key := suite.expand(secret, "key", context, 32)
	baseNonce := suite.expand(secret, "base_nonce", context, 12)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, "", err
	}
	const sealedChunk = 65536 + 16
	for i := 0; ; i++ {
		piece := body[:min(len(body), sealedChunk)]
		body = body[len(piece):]
		last := len(body) == 0
		nonce := bytes.Clone(baseNonce)
		var count [8]byte
		binary.BigEndian.PutUint64(count[:], uint64(i))
		for j := range count {
			nonce[4+j] ^= count[j]
		}
		aad := []byte{0}
		if last {
			aad = []byte{1}
		}
		plain, err := gcm.Open(nil, nonce, piece, aad)
		if err != nil {
			return nil, "", fmt.Errorf("chunk %d: %w", i, err)
		}
		clip = append(clip, plain...)
		if last {
			return clip, name, nil
		}
	}
}

func TestAnUnlockerWrittenFromTheDocumentedLayoutOpensOurFiles(t *testing.T) {
	key := newKey(t)
	text, err := key.Text()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(text, "argus-unlock-v1:"))
	if err != nil || len(raw) != 32 {
		t.Fatalf("the unlocking key is not 32 bytes of base64 after its prefix: %v", err)
	}
	for what, n := range sizes {
		plain := clip(n)
		got, name, err := unlockByTheBook(lock(t, plain, key.Public()), raw)
		if err != nil {
			t.Errorf("%s: %v", what, err)
			continue
		}
		if !bytes.Equal(got, plain) || name != clipName {
			t.Errorf("%s: the independent unlocker got a different clip or name (%q)", what, name)
		}
	}
}

func TestAClipThatStopsArrivingIsNotLockedAsIfItWereWhole(t *testing.T) {
	key := newKey(t)
	plain := clip(lockbox.ChunkSize + 700)
	for what, cut := range map[string]error{"an unexpected end": io.ErrUnexpectedEOF, "a closed pipe": io.ErrClosedPipe} {
		for where, at := range map[string]int{"inside a chunk": 300, "at a chunk boundary": lockbox.ChunkSize, "in the last chunk": lockbox.ChunkSize + 10} {
			var out bytes.Buffer
			_, err := lockbox.Lock(&out, io.MultiReader(bytes.NewReader(plain[:at]), iotest.ErrReader(cut)), key.Public(), clipName)
			if !errors.Is(err, cut) {
				t.Errorf("a clip cut off by %s %s was locked without complaint: %v", what, where, err)
			}
			if _, _, err := unlock(out.Bytes(), key); err == nil {
				t.Errorf("what was written before %s %s unlocks as a whole clip", what, where)
			}
		}
	}
	locked := lock(t, plain, key.Public())
	_, err := lockbox.Unlock(io.Discard, io.MultiReader(bytes.NewReader(locked[:headSize+sealed]), iotest.ErrReader(io.ErrUnexpectedEOF)), key)
	if err == nil {
		t.Error("a download that broke off at a chunk boundary unlocked without complaint")
	}
}

func TestALockThatIsNotAPointIsRefusedWithoutFuss(t *testing.T) {
	key := newKey(t)
	locked := lock(t, clip(100), key.Public())
	for what, fill := range map[string]byte{"all zeros": 0x00, "all ones": 0xff} {
		bad := bytes.Clone(locked)
		for i := headSize - 32; i < headSize; i++ {
			bad[i] = fill
		}
		got, _, err := unlock(bad, key)
		if !errors.Is(err, lockbox.ErrDamaged) || len(got) != 0 {
			t.Errorf("a lock of %s: %v and %d bytes, want ErrDamaged and nothing", what, err, len(got))
		}
	}
}
