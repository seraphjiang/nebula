package s3

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

var reBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func validateBucket(b string) error {
	if !reBucket.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, ".-") || strings.Contains(b, "-.") {
		return errors.New("invalid bucket name")
	}
	return nil
}

// validateKey rejects keys that could escape a prefix restriction or be rewritten by a proxy or client:
// dot segments, backslashes, control characters, a leading slash, and over-long or non-UTF-8 keys.
func validateKey(k string, allowEmpty bool) error {
	if k == "" {
		if allowEmpty {
			return nil
		}
		return errors.New("key is required")
	}
	if len(k) > 1024 || !utf8.ValidString(k) {
		return errors.New("key must be valid UTF-8 and at most 1024 bytes")
	}
	if k[0] == '/' {
		return errors.New("key must not start with '/'")
	}
	for _, r := range k {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return errors.New("key contains a control character or backslash")
		}
	}
	for _, seg := range strings.Split(k, "/") {
		if seg == ".." || seg == "." {
			return errors.New("key must not contain '.' or '..' path segments")
		}
	}
	return nil
}
