package netguard_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// R143-01: netguard is the one place that decides whether an address is internal. A second copy (wasmhost had one that missed NAT64, 6to4 and
// the reserved blocks) is a weaker guard waiting to be used. This test fails when any other non test file under core/ tests an address for
// private, link-local or shared ranges, or lists those ranges. Checks that only ask "is this peer on this machine" (IsLoopback) are not outbound
// guards and are allowed.
func TestNoOtherPrivateAddressCheckOutsideNetguard(t *testing.T) {
	root := filepath.Join("..", "..", "..") // core/
	bad := regexp.MustCompile(`\.IsPrivate\(\)|\.IsLinkLocalUnicast\(\)|\.IsLinkLocalMulticast\(\)|func\s+\w*[pP]rivate\w*\(|10\.0\.0\.0/8|172\.16\.0\.0/12|192\.168\.0\.0/16|169\.254\.|100, 64, 0, 0|fc00::/7|64:ff9b::`)
	var hits []string
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if strings.HasSuffix(filepath.ToSlash(p), "server/connector/netguard") || info.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if l := strings.TrimSpace(line); strings.HasPrefix(l, "//") {
				continue
			}
			if bad.MatchString(line) {
				hits = append(hits, filepath.ToSlash(p)+":"+itoa(i+1)+": "+strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("a private address check outside connector/netguard (use netguard.NewClient or netguard.Check):\n%s", strings.Join(hits, "\n"))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
