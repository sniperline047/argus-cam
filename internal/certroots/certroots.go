// Package certroots gives Go an up-to-date list of trusted certificate authorities on Termux, where the only
// list Go finds by itself is the Android system's, which on an old phone no longer trusts some services.
package certroots

import (
	"os"
	"path/filepath"
)

// FileEnv is the environment variable Go reads for the certificate authority list.
const FileEnv = "SSL_CERT_FILE"

// Bundle returns Termux's certificate authority list, $PREFIX/etc/tls/cert.pem, when FileEnv is not already
// set and that file exists. It returns "" when nothing should change.
func Bundle(getenv func(string) string, exists func(string) bool) string {
	if getenv(FileEnv) != "" {
		return ""
	}
	prefix := getenv("PREFIX")
	if prefix == "" {
		return ""
	}
	path := filepath.Join(prefix, "etc", "tls", "cert.pem")
	if !exists(path) {
		return ""
	}
	return path
}

// Apply points Go at Bundle's file for the rest of the process. It must run before the first secure
// connection. It returns the file it chose, or "" when it changed nothing.
func Apply() string {
	path := Bundle(os.Getenv, func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && info.Mode().IsRegular()
	})
	if path == "" {
		return ""
	}
	if err := os.Setenv(FileEnv, path); err != nil {
		return ""
	}
	return path
}
