package app

import (
	"encoding/json"
	"io"
	"sort"
	"strings"
)

// Scrubbed returns a writer that replaces every one of secrets, and each one as it is written inside JSON, with ***
// before passing text on to out; longer secrets are replaced first, so one inside another leaves nothing behind. The app's
// logger writes through it, so the camera password and the cloud secret key cannot reach any log line.
func Scrubbed(out io.Writer, secrets []string) io.Writer {
	var all []string
	for _, s := range secrets {
		if s == "" {
			continue
		}
		all = append(all, s)
		for _, html := range []bool{true, false} {
			var b strings.Builder
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(html)
			if enc.Encode(s) == nil {
				if j := strings.TrimSuffix(strings.TrimSuffix(b.String(), "\n"), `"`); len(j) > 1 && j[1:] != s {
					all = append(all, j[1:])
				}
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return len(all[i]) > len(all[j]) })
	var pairs []string
	for _, s := range all {
		pairs = append(pairs, s, "***")
	}
	return scrubber{out: out, r: strings.NewReplacer(pairs...)}
}

type scrubber struct {
	out io.Writer
	r   *strings.Replacer
}

func (s scrubber) Write(p []byte) (int, error) {
	if _, err := io.WriteString(s.out, s.r.Replace(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
