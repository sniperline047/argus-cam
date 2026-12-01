package cloud_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"argus/internal/cloud"
)

// The values below are AWS's published Signature Version 4 example for S3 ("GET Object" with a Range header,
// bucket examplebucket, 24 May 2013) and the signing-key example from the general reference.
const (
	exampleAccess = "AKIAIOSFODNN7EXAMPLE"
	exampleSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

func exampleRequest(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=0-9")
	return req
}

var exampleTime = time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)

func TestKnownAnswerGetObject(t *testing.T) {
	req := exampleRequest(t)
	req.Header.Set("X-Amz-Date", "20130524T000000Z")
	req.Header.Set("X-Amz-Content-Sha256", cloud.EmptyHash)
	canonical, signed := cloud.CanonicalRequest(req, cloud.EmptyHash)
	wantCanonical := "GET\n/test.txt\n\nhost:examplebucket.s3.amazonaws.com\nrange:bytes=0-9\n" +
		"x-amz-content-sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n" +
		"x-amz-date:20130524T000000Z\n\nhost;range;x-amz-content-sha256;x-amz-date\n" +
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if canonical != wantCanonical {
		t.Errorf("canonical request:\n%s\nwant\n%s", canonical, wantCanonical)
	}
	if signed != "host;range;x-amz-content-sha256;x-amz-date" {
		t.Errorf("signed headers = %s", signed)
	}
	toSign := cloud.StringToSign(exampleTime, cloud.Scope(exampleTime, "us-east-1", "s3"), canonical)
	wantToSign := "AWS4-HMAC-SHA256\n20130524T000000Z\n20130524/us-east-1/s3/aws4_request\n" +
		"7344ae5b7ee6c3e7e6b0fe0640412a37625d1fbfff95c48bbb2dc43964946972"
	if toSign != wantToSign {
		t.Errorf("string to sign:\n%s\nwant\n%s", toSign, wantToSign)
	}

	signedReq := exampleRequest(t)
	cloud.Signer{AccessKey: exampleAccess, SecretKey: exampleSecret, Region: "us-east-1", Service: "s3"}.Sign(signedReq, cloud.EmptyHash, exampleTime)
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request," +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date," +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := signedReq.Header.Get("Authorization"); got != want {
		t.Errorf("Authorization:\n%s\nwant\n%s", got, want)
	}
}

func TestKnownAnswerSigningKey(t *testing.T) {
	got := hex.EncodeToString(cloud.SigningKey("wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "20120215", "us-east-1", "iam"))
	if want := "f4780e2d9f65fa895f9c67b32ce1baf0b0d8a43505a000a1a9e090d414db404d"; got != want {
		t.Errorf("signing key = %s, want %s", got, want)
	}
}

func TestURIEncode(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"/a b/c~d.e_f-g", ""}:    "/a%20b/c~d.e_f-g",
		{"a/b+c=d&é", "slash"}:    "a%2Fb%2Bc%3Dd%26%C3%A9",
		{"/argus/cam1/x.mp4", ""}: "/argus/cam1/x.mp4",
	} {
		if got := cloud.URIEncode(in[0], in[1] != ""); got != want {
			t.Errorf("URIEncode(%q) = %q, want %q", in[0], got, want)
		}
	}
}

func TestQueryIsSortedAndEncoded(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://s3.example/bucket/key?b=2&a=x%20y&a=1", nil)
	canonical, _ := cloud.CanonicalRequest(req, cloud.EmptyHash)
	if line := strings.Split(canonical, "\n")[2]; line != "a=1&a=x%20y&b=2" {
		t.Errorf("canonical query = %q", line)
	}
}

func canonicalLines(t *testing.T, req *http.Request, hash string) []string {
	t.Helper()
	c, _ := cloud.CanonicalRequest(req, hash)
	return strings.Split(c, "\n")
}

func TestCanonicalURIForAwkwardObjectNames(t *testing.T) {
	for _, tc := range []struct{ key, want string }{
		{"plain.mp4", "/home-videos/plain.mp4"},
		{"with space.mp4", "/home-videos/with%20space.mp4"},
		{"plus+sign.mp4", "/home-videos/plus%2Bsign.mp4"},
		{"cam1/2026-11-30/040000.mp4", "/home-videos/cam1/2026-11-30/040000.mp4"},
		{"ünïcødé/日本.mp4", "/home-videos/%C3%BCn%C3%AFc%C3%B8d%C3%A9/%E6%97%A5%E6%9C%AC.mp4"},
		{"100%.mp4", "/home-videos/100%25.mp4"},
		{"q?x=1#frag.mp4", "/home-videos/q%3Fx%3D1%23frag.mp4"},
		{"tilde~under_score-dash.mp4", "/home-videos/tilde~under_score-dash.mp4"},
		{"star*paren(1)!.mp4", "/home-videos/star%2Aparen%281%29%21.mp4"},
		{"double//slash", "/home-videos/double//slash"},
	} {
		u := &url.URL{Scheme: "https", Host: "s3.example.com", Path: "/home-videos/" + tc.key}
		req, err := http.NewRequest("PUT", u.String(), nil)
		if err != nil {
			t.Fatalf("%q: %v", tc.key, err)
		}
		if got := canonicalLines(t, req, cloud.EmptyHash)[1]; got != tc.want {
			t.Errorf("key %q: canonical path %q, want %q", tc.key, got, tc.want)
		}
	}
	if got := cloud.URIEncode("a/b c", true); got != "a%2Fb%20c" {
		t.Errorf("query encoding of a slash: %q", got)
	}
	if got := cloud.URIEncode("abcXYZ019-_.~", true); got != "abcXYZ019-_.~" {
		t.Errorf("unreserved characters were encoded: %q", got)
	}
	if got := cloud.URIEncode("\x00\xff", false); got != "%00%FF" {
		t.Errorf("raw bytes: %q, want upper-case escapes", got)
	}
}

func TestHeadersAreCanonicalisedAndOrdered(t *testing.T) {
	req, err := http.NewRequest("PUT", "https://s3.example.com/b/k", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Amz-Meta-Camera", "  Patio   camera  ")
	req.Header.Add("X-Amz-Meta-Tag", "one")
	req.Header.Add("X-Amz-Meta-Tag", "two  words")
	req.Header.Set("Content-Type", "video/mp4")
	req.Header.Set("User-Agent", "argus")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Range", "bytes=0-9")
	canonical, signed := cloud.CanonicalRequest(req, "abc123")
	if signed != "content-type;host;range;x-amz-meta-camera;x-amz-meta-tag" {
		t.Errorf("signed headers = %q", signed)
	}
	want := strings.Join([]string{
		"PUT",
		"/b/k",
		"",
		"content-type:video/mp4",
		"host:s3.example.com",
		"range:bytes=0-9",
		"x-amz-meta-camera:Patio camera",
		"x-amz-meta-tag:one,two words",
		"",
		"content-type;host;range;x-amz-meta-camera;x-amz-meta-tag",
		"abc123",
	}, "\n")
	if canonical != want {
		t.Errorf("canonical request:\n%s\nwant:\n%s", canonical, want)
	}
	if strings.Contains(canonical, "user-agent") || strings.Contains(canonical, "accept:") {
		t.Error("an unsigned header was put in the canonical request")
	}

	withPort, _ := http.NewRequest("GET", "http://127.0.0.1:9000/b/k", nil)
	if lines := canonicalLines(t, withPort, cloud.EmptyHash); lines[3] != "host:127.0.0.1:9000" {
		t.Errorf("host with a port = %q", lines[3])
	}
	override, _ := http.NewRequest("GET", "http://127.0.0.1:9000/b/k", nil)
	override.Host = "storage.example"
	if lines := canonicalLines(t, override, cloud.EmptyHash); lines[3] != "host:storage.example" {
		t.Errorf("an explicit Host = %q", lines[3])
	}
	root, _ := http.NewRequest("GET", "https://s3.example.com", nil)
	if lines := canonicalLines(t, root, cloud.EmptyHash); lines[1] != "/" {
		t.Errorf("an empty path = %q, want /", lines[1])
	}
}

func TestPayloadHashScopeAndDayBoundary(t *testing.T) {
	s := cloud.Signer{AccessKey: "AKIDTEST", SecretKey: "SECRETTEST", Region: "eu-central-1", Service: "s3"}
	for _, tc := range []struct {
		at        time.Time
		date, day string
	}{
		{time.Date(2026, 11, 30, 23, 59, 59, 999e6, time.UTC), "20261130T235959Z", "20261130"},
		{time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "20261201T000000Z", "20261201"},
		{time.Date(2026, 12, 1, 4, 0, 0, 0, time.FixedZone("UTC+5:30", 19800)), "20261130T223000Z", "20261130"},
		{time.Date(2026, 11, 30, 20, 0, 0, 0, time.FixedZone("UTC-5", -18000)), "20261201T010000Z", "20261201"},
	} {
		req, _ := http.NewRequest("PUT", "https://s3.example.com/b/k", nil)
		s.Sign(req, "deadbeef", tc.at)
		if got := req.Header.Get("X-Amz-Date"); got != tc.date {
			t.Errorf("%v: X-Amz-Date %s, want %s", tc.at, got, tc.date)
		}
		if got := req.Header.Get("X-Amz-Content-Sha256"); got != "deadbeef" {
			t.Errorf("payload hash header %q", got)
		}
		auth := req.Header.Get("Authorization")
		if !strings.Contains(auth, "Credential=AKIDTEST/"+tc.day+"/eu-central-1/s3/aws4_request,") {
			t.Errorf("%v: credential scope in %s, want day %s", tc.at, auth, tc.day)
		}
		if cloud.Scope(tc.at, "eu-central-1", "s3") != tc.day+"/eu-central-1/s3/aws4_request" {
			t.Errorf("%v: Scope disagrees with the header", tc.at)
		}
		lines := canonicalLines(t, req, "deadbeef")
		if lines[len(lines)-1] != "deadbeef" {
			t.Errorf("the payload hash is not the last line of the canonical request")
		}
		if strings.Contains(auth, "SECRETTEST") {
			t.Error("the secret key is in the Authorization header")
		}
	}
	sts := cloud.StringToSign(time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC), "20261130/r/s3/aws4_request", "x")
	lines := strings.Split(sts, "\n")
	if len(lines) != 4 || lines[0] != "AWS4-HMAC-SHA256" || lines[1] != "20261130T235959Z" || len(lines[3]) != 64 {
		t.Errorf("string to sign = %q", sts)
	}
	a := hex.EncodeToString(cloud.SigningKey("k", "20261130", "r", "s3"))
	b := hex.EncodeToString(cloud.SigningKey("k", "20261201", "r", "s3"))
	if a == b {
		t.Error("the signing key does not change with the day")
	}
}

func TestReceiverCanCheckEverySignature(t *testing.T) {
	s := cloud.Signer{AccessKey: "AKIDTEST", SecretKey: "SECRETTEST/with+odd=chars", Region: "auto", Service: "s3"}
	at := time.Date(2026, 11, 30, 4, 0, 0, 0, time.UTC)
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		r.Header.Del("Authorization")
		canonical, signed := cloud.CanonicalRequest(r, r.Header.Get("X-Amz-Content-Sha256"))
		scope := cloud.Scope(at, s.Region, s.Service)
		sig := hex.EncodeToString(hmacOf(cloud.SigningKey(s.SecretKey, "20261130", s.Region, s.Service), cloud.StringToSign(at, scope, canonical)))
		want := "AWS4-HMAC-SHA256 Credential=AKIDTEST/" + scope + ",SignedHeaders=" + signed + ",Signature=" + sig
		if auth == want {
			got <- "ok"
		} else {
			got <- "server computed " + want + " but got " + auth
		}
	}))
	defer srv.Close()
	for _, key := range []string{"a b+c/ü%.mp4", "cam1/2026-11-30/040000.mp4", "x!*'();:@&=$,?#[]"} {
		u, _ := url.Parse(srv.URL)
		u.Path = "/bucket/" + key
		req, _ := http.NewRequest("PUT", u.String(), strings.NewReader("data"))
		req.Header.Set("Content-Type", "video/mp4")
		s.Sign(req, "6667b2d1aab6a00caa5aee5af8ad9f1465e567abf1c209d15727d57b3e8f6e5f", at)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if msg := <-got; msg != "ok" {
			t.Errorf("key %q: %s", key, msg)
		}
	}
}

func hmacOf(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}
