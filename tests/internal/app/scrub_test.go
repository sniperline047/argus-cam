package app_test

import (
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strings"
	"testing"

	"argus/internal/app"
)

func TestScrubbedHidesEverySecret(t *testing.T) {
	var out strings.Builder
	w := app.Scrubbed(&out, append(app.SecretForms("p@ss word"), "", "CLOUDSECRET"))
	line := "rtsp://admin:p%40ss%20word@cam and p@ss word and p%40ss+word and CLOUDSECRET\n"
	n, err := w.Write([]byte(line))
	if err != nil || n != len(line) {
		t.Fatalf("write: %d, %v", n, err)
	}
	for _, leak := range []string{"p@ss word", "p%40ss%20word", "p%40ss+word", "CLOUDSECRET"} {
		if strings.Contains(out.String(), leak) {
			t.Errorf("%q leaked: %s", leak, out.String())
		}
	}
	if strings.Count(out.String(), "***") != 4 {
		t.Errorf("output = %s", out.String())
	}
}

const (
	cameraPassword = "p@ss:w/rd+1 ü%"
	cloudSecret    = "wJalrXUtn/K7MDENG+bPxRfiCY=EXAMPLE"
)

func scrubbedLogger() (*log.Logger, *strings.Builder) {
	var out strings.Builder
	secrets := append(app.SecretForms(cameraPassword), app.SecretForms(cloudSecret)...)
	return log.New(app.Scrubbed(&out, secrets), "", 0), &out
}

func TestEverySpellingOfBothSecretsIsHidden(t *testing.T) {
	logger, out := scrubbedLogger()
	cam := url.URL{Scheme: "rtsp", User: url.UserPassword("admin", cameraPassword), Host: "192.0.2.1:554", Path: "/stream1"}
	cloudURL := url.URL{Scheme: "https", User: url.UserPassword("AKID", cloudSecret), Host: "s3.example.com"}
	spellings := map[string]string{
		"raw":              cameraPassword,
		"query escaped":    url.QueryEscape(cameraPassword),
		"path escaped":     url.PathEscape(cameraPassword),
		"camera address":   cam.String(),
		"camera userinfo":  strings.TrimPrefix(url.UserPassword("x", cameraPassword).String(), "x:"),
		"in a sentence":    "could not open rtsp://admin:" + url.PathEscape(cameraPassword) + "@cam: refused",
		"cloud raw":        cloudSecret,
		"cloud query":      url.QueryEscape(cloudSecret),
		"cloud path":       url.PathEscape(cloudSecret),
		"cloud in address": cloudURL.String(),
		"quoted":           fmt.Sprintf("%q", cameraPassword),
		"twice in a line":  cloudSecret + " and again " + cloudSecret,
	}
	for name, text := range spellings {
		out.Reset()
		logger.Printf("argus: %s", text)
		got := out.String()
		for _, secret := range []string{cameraPassword, cloudSecret} {
			for _, form := range app.SecretForms(secret) {
				if strings.Contains(got, form) {
					t.Errorf("%s: a spelling of a secret is still in %q", name, got)
				}
			}
		}
		if !strings.Contains(got, "***") {
			t.Errorf("%s: nothing was hidden in %q", name, got)
		}
	}
}

func TestJSONSpellingIsHidden(t *testing.T) {
	const pw = `a&b"c<d`
	var out strings.Builder
	logger := log.New(app.Scrubbed(&out, app.SecretForms(pw)), "", 0)
	data, _ := json.Marshal(map[string]string{"password": pw})
	logger.Printf("%s", data)
	if strings.Contains(out.String(), "password\":\"a") {
		t.Errorf("the JSON spelling of the password leaked: %s", out.String())
	}
}

func TestSecretSplitAcrossTwoLogCalls(t *testing.T) {
	logger, out := scrubbedLogger()
	half := len(cloudSecret) / 2
	logger.Print("first part ", cloudSecret[:half])
	logger.Print("second part ", cloudSecret[half:])
	got := out.String()
	if !strings.Contains(got, cloudSecret[:half]) || !strings.Contains(got, cloudSecret[half:]) {
		t.Fatalf("expected each half to pass through unchanged, got %q", got)
	}
	t.Logf("a secret split across two log calls is not hidden: each half is written as it is (%d lines)", strings.Count(got, "\n"))
}

func TestEmptySecretsHideNothing(t *testing.T) {
	var out strings.Builder
	w := app.Scrubbed(&out, append(app.SecretForms(""), "", ""))
	line := "argus: every camera is answering\n"
	if _, err := w.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	if out.String() != line {
		t.Errorf("with empty secrets the line became %q", out.String())
	}
	out.Reset()
	none := app.Scrubbed(&out, nil)
	if _, err := none.Write([]byte(line)); err != nil || out.String() != line {
		t.Errorf("with no secrets: %q, %v", out.String(), err)
	}
	for _, f := range app.SecretForms("") {
		if f != "" {
			t.Errorf("an empty password has the non-empty spelling %q", f)
		}
	}
}

func TestOverlappingSecretsLeaveNoTail(t *testing.T) {
	var out strings.Builder
	w := app.Scrubbed(&out, []string{"short", "short-and-longer"})
	if _, err := w.Write([]byte("x short-and-longer y\n")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "and-longer") {
		t.Errorf("one secret inside another left part of the longer one: %q", out.String())
	}
}

func TestScrubbedReportsTheBytesItWasGiven(t *testing.T) {
	var out strings.Builder
	w := app.Scrubbed(&out, []string{"x"})
	n, err := w.Write([]byte("xxxx\n"))
	if err != nil || n != 5 {
		t.Errorf("write of 5 bytes reported %d, %v", n, err)
	}
	if out.String() != "************\n" {
		t.Errorf("output = %q", out.String())
	}
	broken := app.Scrubbed(failingWriter{}, []string{"x"})
	if n, err := broken.Write([]byte("abc")); err == nil || n != 0 {
		t.Errorf("a failing writer: %d, %v", n, err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("disk full") }
