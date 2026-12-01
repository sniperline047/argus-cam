// Package cloud uploads files to any S3-compatible storage service, with a request signer written on the standard
// library and a queue that survives restarts.
package cloud

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"time"
)

// EmptyHash is the SHA-256 of nothing, the payload hash of a request with no body.
const EmptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

const amzDate = "20060102T150405Z"

// Signer signs requests with AWS Signature Version 4.
type Signer struct {
	AccessKey string
	SecretKey string
	Region    string
	Service   string
}

// Sign adds X-Amz-Date, X-Amz-Content-Sha256 and Authorization to req for time t. payloadHash is the hex SHA-256
// of the body. Host, every X-Amz-* header, Content-Type, Content-MD5 and Range are signed.
func (s Signer) Sign(req *http.Request, payloadHash string, t time.Time) {
	t = t.UTC()
	req.Header.Set("X-Amz-Date", t.Format(amzDate))
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	canonical, signed := CanonicalRequest(req, payloadHash)
	scope := Scope(t, s.Region, s.Service)
	toSign := StringToSign(t, scope, canonical)
	sig := hex.EncodeToString(hmacSHA256(SigningKey(s.SecretKey, t.Format("20060102"), s.Region, s.Service), toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+s.AccessKey+"/"+scope+
		",SignedHeaders="+signed+",Signature="+sig)
}

// Scope is the credential scope: date/region/service/aws4_request.
func Scope(t time.Time, region, service string) string {
	return t.UTC().Format("20060102") + "/" + region + "/" + service + "/aws4_request"
}

// CanonicalRequest builds the canonical request for req and returns it with the signed header list.
func CanonicalRequest(req *http.Request, payloadHash string) (canonical, signedHeaders string) {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	headers := map[string]string{"host": host}
	for name, values := range req.Header {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-amz-") || lower == "content-type" || lower == "content-md5" || lower == "range" {
			for i, v := range values {
				values[i] = strings.Join(strings.Fields(v), " ")
			}
			headers[lower] = strings.Join(values, ",")
		}
	}
	names := make([]string, 0, len(headers))
	for n := range headers {
		names = append(names, n)
	}
	sort.Strings(names)
	var hb strings.Builder
	for _, n := range names {
		hb.WriteString(n + ":" + headers[n] + "\n")
	}
	signedHeaders = strings.Join(names, ";")

	query := req.URL.Query()
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var qs []string
	for _, k := range keys {
		vals := append([]string(nil), query[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			qs = append(qs, URIEncode(k, true)+"="+URIEncode(v, true))
		}
	}
	path := req.URL.Path
	if path == "" {
		path = "/"
	}
	canonical = strings.Join([]string{req.Method, URIEncode(path, false), strings.Join(qs, "&"), hb.String(),
		signedHeaders, payloadHash}, "\n")
	return canonical, signedHeaders
}

// StringToSign is the second step of the signature: algorithm, time, scope and the hash of the canonical request.
func StringToSign(t time.Time, scope, canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return "AWS4-HMAC-SHA256\n" + t.UTC().Format(amzDate) + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
}

// SigningKey derives the key for one day, region and service from the secret key.
func SigningKey(secret, date, region, service string) []byte {
	k := hmacSHA256([]byte("AWS4"+secret), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	return hmacSHA256(k, "aws4_request")
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// URIEncode encodes s as Signature Version 4 requires: every byte except A-Z a-z 0-9 - _ . ~ is written %XX in
// upper case, and "/" is kept as it is unless encodeSlash is set.
func URIEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && !encodeSlash:
			b.WriteByte(c)
		default:
			b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
		}
	}
	return b.String()
}
