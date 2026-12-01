package lockbox_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"argus/internal/lockbox"
)

func TestKeysSurviveBeingWrittenOutAndReadBack(t *testing.T) {
	key := newKey(t)
	text, err := key.Text()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, lockbox.PrivatePrefix) || len(text) != len(lockbox.PrivatePrefix)+43 || strings.ContainsAny(text, " \n=+/") {
		t.Fatalf("the unlocking key is not one short line of plain characters (length %d)", len(text))
	}
	public := key.Public().String()
	if !strings.HasPrefix(public, lockbox.PublicPrefix) || len(public) != len(lockbox.PublicPrefix)+43 {
		t.Fatalf("the locking key reads %q", public)
	}
	back, err := lockbox.ParsePrivateKey("  " + text + "\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if back.Public().String() != public {
		t.Error("the unlocking key read back belongs to a different locking key")
	}
	to, err := lockbox.ParsePublicKey("\t" + public + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if to.IsZero() || to.String() != public {
		t.Errorf("the locking key read back as %q", to.String())
	}
	plain := clip(3000)
	got, _, err := unlock(lock(t, plain, to), back)
	if err != nil || !bytes.Equal(got, plain) {
		t.Errorf("keys read back from text do not lock and unlock: %v", err)
	}

	other := newKey(t)
	if other.Public().String() == public {
		t.Error("two new key pairs are the same")
	}
	var none lockbox.PublicKey
	if !none.IsZero() || none.String() != "" {
		t.Errorf("no key reads %q", none.String())
	}
}

func TestTheKeyNumberIsTheSameForBothKeysOfAPairAndIsWhatLockedFilesCarry(t *testing.T) {
	key, other := newKey(t), newKey(t)
	number := key.Public().Number()
	if !regexp.MustCompile(`^[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}$`).MatchString(number) {
		t.Fatalf("the key number reads %q, want four groups of four characters that are easy to compare by eye", number)
	}
	text, err := key.Text()
	if err != nil {
		t.Fatal(err)
	}
	back, err := lockbox.ParsePrivateKey(text)
	if err != nil {
		t.Fatal(err)
	}
	fromSettings, err := lockbox.ParsePublicKey(key.Public().String())
	if err != nil {
		t.Fatal(err)
	}
	if back.Public().Number() != number || fromSettings.Number() != number {
		t.Errorf("the unlocking key file gives %s and the settings line %s, want both %s", back.Public().Number(), fromSettings.Number(), number)
	}
	if other.Public().Number() == number {
		t.Error("two pairs have the same key number")
	}
	locked := lock(t, clip(100), fromSettings)
	if inFile := strings.ToUpper(hex.EncodeToString(locked[9:17])); inFile != strings.ReplaceAll(number, "-", "") {
		t.Errorf("the key number is %s but the locked file carries %s", number, inFile)
	}
	var none lockbox.PublicKey
	if none.Number() != "" {
		t.Errorf("no key has the number %q", none.Number())
	}
	if strings.Contains(number, strings.TrimPrefix(text, lockbox.PrivatePrefix)[:8]) {
		t.Error("the key number shows the start of the unlocking key")
	}
}

func TestTheUnlockingKeyIsRefusedWhereTheLockingKeyBelongs(t *testing.T) {
	key := newKey(t)
	text, _ := key.Text()
	_, err := lockbox.ParsePublicKey(text)
	if !errors.Is(err, lockbox.ErrPrivateGiven) {
		t.Fatalf("the unlocking key given as the locking key: %v", err)
	}
	secret := strings.TrimPrefix(text, lockbox.PrivatePrefix)
	if strings.Contains(err.Error(), secret) {
		t.Error("the refusal repeats the unlocking key")
	}
	if !strings.Contains(err.Error(), "never be on the hub") {
		t.Errorf("the refusal does not say why: %q", err)
	}
}

func TestKeysThatAreNotKeysAreRefused(t *testing.T) {
	key := newKey(t)
	public := key.Public().String()
	body := strings.TrimPrefix(public, lockbox.PublicPrefix)
	zero := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for what, text := range map[string]string{
		"nothing":                 "",
		"only the start":          lockbox.PublicPrefix,
		"no start":                body,
		"another start":           "argus-lock-v2:" + body,
		"too short":               public[:len(public)-2],
		"too long":                public + "AA",
		"padding":                 public + "=",
		"a space inside":          public[:30] + " " + public[30:],
		"the other base64 letter": lockbox.PublicPrefix + strings.Repeat("+", 43),
		"a point with no partner": lockbox.PublicPrefix + zero,
		"two lines":               public + "\n" + public,
	} {
		if k, err := lockbox.ParsePublicKey(text); !errors.Is(err, lockbox.ErrBadPublic) || !k.IsZero() {
			t.Errorf("%s was taken as a locking key: %v", what, err)
		}
	}
	text, _ := key.Text()
	for what, bad := range map[string]string{
		"nothing":         "",
		"the locking key": public,
		"too short":       text[:len(text)-1],
		"too long":        text + "A",
		"not base64":      lockbox.PrivatePrefix + strings.Repeat("*", 43),
	} {
		_, err := lockbox.ParsePrivateKey(bad)
		if !errors.Is(err, lockbox.ErrBadPrivate) {
			t.Errorf("%s was taken as an unlocking key: %v", what, err)
		}
		if err != nil && len(bad) > 20 && strings.Contains(err.Error(), bad[len(bad)-20:]) {
			t.Errorf("%s: the refusal repeats what was given", what)
		}
	}
}

func TestTheUnlockingKeyNeverShowsWhenPrinted(t *testing.T) {
	key := newKey(t)
	text, _ := key.Text()
	secret := strings.TrimPrefix(text, lockbox.PrivatePrefix)
	raw, _ := base64.RawURLEncoding.DecodeString(secret)
	holder := struct {
		Name string
		Key  lockbox.PrivateKey
		Ptr  *lockbox.PrivateKey
	}{"owner", key, &key}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
		for what, printed := range map[string]string{
			"the key":           fmt.Sprintf(verb, key),
			"a pointer to it":   fmt.Sprintf(verb, &key),
			"a struct with it":  fmt.Sprintf(verb, holder),
			"an error about it": fmt.Errorf("could not use "+verb, key).Error(),
		} {
			lower := strings.ToLower(printed)
			if strings.Contains(printed, secret) || strings.Contains(lower, hex.EncodeToString(raw)) || strings.Contains(lower, hex.EncodeToString(raw[:6])) {
				t.Errorf("printing %s with %s shows the key: %s", what, verb, printed)
			}
		}
	}
	if got := fmt.Sprint(key); got != "(unlocking key, not shown)" {
		t.Errorf("printed key = %q", got)
	}
}
