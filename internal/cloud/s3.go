package cloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"argus/internal/config"
	"argus/internal/lockbox"
)

// Uploader puts files somewhere off this machine.
type Uploader interface {
	// Upload stores the open file f under key.
	Upload(ctx context.Context, key string, f *os.File) error
}

// The plain-words outcomes of a failed upload, the only text the owner sees about cloud problems.
const (
	Unreachable    = "could not reach the storage service"
	SignInRefused  = "the storage service refused the sign-in (check CLOUD_ACCESS_KEY and CLOUD_SECRET_KEY)"
	BucketNotFound = "the bucket was not found (check CLOUD_BUCKET and CLOUD_REGION)"
	ServiceProblem = "the storage service had a problem; it will be tried again later"
	FileProblem    = "a recording to upload could not be read"
)

// Failure is a failed request: Plain is one of the sentences above, Cause a technical reason for the log, which
// never holds the service's address, a key or a file path. Log, when set, is the sentence the log uses in place of
// Plain, for a failure that none of the sentences above describes truly.
type Failure struct {
	Plain string
	Cause string
	Log   string
}

func (f *Failure) Error() string { return "cloud: " + f.Plain }

// Explain returns the plain sentence and the log cause for err.
func Explain(err error) (plain, cause string) {
	var f *Failure
	if errors.As(err, &f) {
		return f.Plain, f.Cause
	}
	return ServiceProblem, "unexpected error"
}

// ExplainForLog returns the sentence the log uses for err and the log cause.
func ExplainForLog(err error) (said, cause string) {
	said, cause = Explain(err)
	var f *Failure
	if errors.As(err, &f) && f.Log != "" {
		said = f.Log
	}
	return said, cause
}

// S3 talks to an S3-compatible service with path-style addresses: <endpoint>/<bucket>/<prefix>/<key>. It never
// follows a redirect: any 3xx answer is a failure.
type S3 struct {
	Endpoint *url.URL
	Bucket   string
	Prefix   string
	Signer   Signer
	Client   *http.Client
	Now      func() time.Time
}

// NewS3 builds an S3 sender from the settings file's CLOUD_ keys.
func NewS3(c config.Cloud) (*S3, error) {
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Host == "" {
		return nil, errors.New("cloud: CLOUD_ENDPOINT is not a web address")
	}
	return &S3{
		Endpoint: u, Bucket: c.Bucket, Prefix: c.Prefix,
		Signer: Signer{AccessKey: c.AccessKey, SecretKey: c.SecretKey, Region: c.Region, Service: "s3"},
		Client: uploadClient(),
		Now:    time.Now,
	}, nil
}

// uploadClient waits at most two minutes for the storage service to answer once a request is sent, with no limit on
// how long sending a large file over a slow line may take.
func uploadClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 2 * time.Minute
	return &http.Client{Transport: t}
}

func (c *S3) objectURL(key string) *url.URL {
	u := *c.Endpoint
	p := "/" + c.Bucket + "/"
	if c.Prefix != "" {
		p += c.Prefix + "/"
	}
	u.Path = p + key
	u.RawPath = ""
	u.RawQuery = ""
	return &u
}

// Upload sends f with PUT. The body is hashed first so the signature covers it.
func (c *S3) Upload(ctx context.Context, key string, f *os.File) error {
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		return &Failure{Plain: FileProblem, Cause: plainFileError(err).Error()}
	}
	return c.put(ctx, key, f, size, hex.EncodeToString(h.Sum(nil)), ContentType(key))
}

// ContentType is what an uploaded file is declared as: video, or plain bytes for a locked file.
func ContentType(key string) string {
	if strings.HasSuffix(key, lockbox.Suffix) {
		return "application/octet-stream"
	}
	return "video/mp4"
}

// PutBytes stores data under key.
func (c *S3) PutBytes(ctx context.Context, key string, data []byte, contentType string) error {
	sum := sha256.Sum256(data)
	return c.put(ctx, key, bytes.NewReader(data), int64(len(data)), hex.EncodeToString(sum[:]), contentType)
}

// UploadDeadline is how long one upload of size bytes may take: two minutes plus one second for every 16 KB, so a
// slow line is enough for a large file while a stalled upload still ends.
func UploadDeadline(size int64) time.Duration {
	return 2*time.Minute + time.Duration(size/(16<<10))*time.Second
}

func (c *S3) put(ctx context.Context, key string, body io.Reader, size int64, hash, contentType string) error {
	ctx, cancel := context.WithTimeout(ctx, UploadDeadline(size))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.objectURL(key).String(), body)
	if err != nil {
		return &Failure{Plain: ServiceProblem, Cause: "the storage address or file name is not valid"}
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", contentType)
	return c.do(req, hash)
}

// Delete removes key.
func (c *S3) Delete(ctx context.Context, key string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.objectURL(key).String(), nil)
	if err != nil {
		return &Failure{Plain: ServiceProblem, Cause: "the storage address or file name is not valid"}
	}
	return c.do(req, EmptyHash)
}

var errorCode = regexp.MustCompile(`<Code>([A-Za-z0-9.]{1,64})</Code>`)

func (c *S3) do(req *http.Request, hash string) error {
	c.Signer.Sign(req, hash, c.Now())
	client := *c.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		if ctx := req.Context(); ctx.Err() != nil {
			return ctx.Err()
		}
		return &Failure{Plain: Unreachable, Cause: networkCause(err)}
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return nil
	}
	code := ""
	if m := errorCode.FindSubmatch(data); m != nil {
		code = string(m[1])
	}
	return statusFailure(resp.StatusCode, code)
}

var signInCodes = map[string]bool{"AccessDenied": true, "SignatureDoesNotMatch": true, "InvalidAccessKeyId": true,
	"InvalidToken": true, "ExpiredToken": true, "AuthorizationHeaderMalformed": true}

// statusFailure maps an answer to a plain outcome. A code from the body is named in the cause only when it fits
// the status.
func statusFailure(status int, code string) *Failure {
	cause := fmt.Sprintf("HTTP %d", status)
	switch {
	case status == 401 || status == 403:
		if signInCodes[code] {
			cause += " " + code
		}
		return &Failure{Plain: SignInRefused, Cause: cause}
	case status == 404:
		if code == "NoSuchBucket" {
			cause += " " + code
		}
		return &Failure{Plain: BucketNotFound, Cause: cause}
	case status >= 300 && status <= 399:
		return &Failure{Plain: ServiceProblem, Cause: cause + " (a redirect, which is not followed)"}
	}
	return &Failure{Plain: ServiceProblem, Cause: cause}
}

// networkCause describes a failed connection without the address.
func networkCause(err error) string {
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var rec tls.RecordHeaderError
	switch {
	case errors.As(err, &dns):
		return "the storage service's name could not be looked up"
	case errors.As(err, &cert):
		return "the storage service's certificate could not be verified"
	case errors.As(err, &rec):
		return "the storage service did not answer with HTTPS"
	case errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err):
		return "the storage service did not answer in time"
	case errors.As(err, &op) && op.Err != nil:
		var sys *os.SyscallError
		if errors.As(op.Err, &sys) {
			return sys.Syscall + ": " + sys.Err.Error()
		}
		return op.Op + " failed"
	}
	return "the connection failed"
}

// plainFileError drops the file path from err, keeping what went wrong and whether the file is missing.
func plainFileError(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
