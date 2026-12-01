package lockbox

import (
	"crypto/hpke"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// The text forms of the two keys: a fixed start, then 32 bytes in base64 (the URL alphabet, no padding).
const (
	// PublicPrefix starts the locking key, the one that goes in the hub's settings file.
	PublicPrefix = "argus-lock-v1:"
	// PrivatePrefix starts the unlocking key, the one the owner keeps away from the hub.
	PrivatePrefix = "argus-unlock-v1:"
)

// Why a key was not accepted. Neither text ever holds the key.
var (
	ErrPrivateGiven = errors.New("this is the unlocking key, not the locking key; the unlocking key must never be on the hub")
	ErrBadPublic    = errors.New("this is not a locking key; it is one line that starts with " + PublicPrefix)
	ErrBadPrivate   = errors.New("this is not an unlocking key; it is one line that starts with " + PrivatePrefix)
)

var keyText = base64.RawURLEncoding.Strict()

// PublicKey is the locking key. It can lock clips and cannot unlock them. It is still kept private: anyone who has
// it can make a file that unlocks as if the hub had locked it.
type PublicKey struct {
	key hpke.PublicKey
	id  [keyIDSize]byte
}

// PrivateKey is the unlocking key. It never appears in what fmt prints.
type PrivateKey struct {
	key hpke.PrivateKey
}

// GenerateKey makes a new key pair.
func GenerateKey() (PrivateKey, error) {
	k, err := kem().GenerateKey()
	if err != nil {
		return PrivateKey{}, fmt.Errorf("making a new key pair: %w", err)
	}
	return PrivateKey{key: k}, nil
}

// IsZero reports whether k holds no key.
func (k PublicKey) IsZero() bool { return k.key == nil }

// String is the key as it is written in the settings file.
func (k PublicKey) String() string {
	if k.key == nil {
		return ""
	}
	return PublicPrefix + keyText.EncodeToString(k.key.Bytes())
}

// Number is the key number of the pair k belongs to: the key id every file locked with k carries, written as
// sixteen characters in four groups so that two of them can be compared by eye. It is not a secret, and it is empty
// when there is no key.
func (k PublicKey) Number() string {
	if k.key == nil {
		return ""
	}
	return number(k.id)
}

// Public returns the locking key that belongs to k.
func (k PrivateKey) Public() PublicKey {
	pub := k.key.PublicKey()
	return PublicKey{key: pub, id: keyID(pub.Bytes())}
}

// Text is the key as it is written to the key file. Keep it out of logs and error text.
func (k PrivateKey) Text() (string, error) {
	raw, err := k.key.Bytes()
	if err != nil {
		return "", fmt.Errorf("writing out the unlocking key: %w", err)
	}
	return PrivatePrefix + keyText.EncodeToString(raw), nil
}

// Format keeps the key out of anything printed with fmt, whatever the verb.
func (k PrivateKey) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte("(unlocking key, not shown)"))
}

// ParsePublicKey reads the locking key from its text form. Given the unlocking key instead it says so, without
// repeating it.
func ParsePublicKey(text string) (PublicKey, error) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, PrivatePrefix) {
		return PublicKey{}, ErrPrivateGiven
	}
	raw, ok := decode(text, PublicPrefix)
	if !ok {
		return PublicKey{}, ErrBadPublic
	}
	pub, err := kem().NewPublicKey(raw)
	if err != nil {
		return PublicKey{}, ErrBadPublic
	}
	if _, _, err := hpke.NewSender(pub, hpke.HKDFSHA256(), hpke.AES256GCM(), nil); err != nil {
		return PublicKey{}, ErrBadPublic
	}
	return PublicKey{key: pub, id: keyID(pub.Bytes())}, nil
}

// ParsePrivateKey reads the unlocking key from its text form, ignoring spaces and line ends around it.
func ParsePrivateKey(text string) (PrivateKey, error) {
	raw, ok := decode(strings.TrimSpace(text), PrivatePrefix)
	if !ok {
		return PrivateKey{}, ErrBadPrivate
	}
	k, err := kem().NewPrivateKey(raw)
	if err != nil {
		return PrivateKey{}, ErrBadPrivate
	}
	return PrivateKey{key: k}, nil
}

func decode(text, prefix string) ([]byte, bool) {
	body, found := strings.CutPrefix(text, prefix)
	if !found {
		return nil, false
	}
	raw, err := keyText.DecodeString(body)
	if err != nil || len(raw) != encSize {
		return nil, false
	}
	return raw, true
}
