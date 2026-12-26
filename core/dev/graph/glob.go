package graph

import "strings"

// Match reports whether a slash-separated relative path matches a glob pattern.
// Supported: "*" (within a segment), "?" (one char), "**" (any number of segments, including none).
func Match(pattern, path string) bool {
	return matchSegs(strings.Split(pattern, "/"), strings.Split(path, "/"))
}

func matchSegs(pat, path []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			rest := pat[1:]
			if len(rest) == 0 {
				return true
			}
			for i := 0; i <= len(path); i++ {
				if matchSegs(rest, path[i:]) {
					return true
				}
			}
			return false
		}
		if len(path) == 0 || !matchSeg(pat[0], path[0]) {
			return false
		}
		pat, path = pat[1:], path[1:]
	}
	return len(path) == 0
}

func matchSeg(p, s string) bool {
	for len(p) > 0 {
		switch p[0] {
		case '*':
			for i := 0; i <= len(s); i++ {
				if matchSeg(p[1:], s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if len(s) == 0 {
				return false
			}
		default:
			if len(s) == 0 || s[0] != p[0] {
				return false
			}
		}
		p, s = p[1:], s[1:]
	}
	return len(s) == 0
}

// staticDir returns the directory prefix of a pattern that contains no wildcard, used to limit directory walks.
func staticDir(pattern string) string {
	segs := strings.Split(pattern, "/")
	var keep []string
	for _, s := range segs[:len(segs)-1] {
		if strings.ContainsAny(s, "*?") {
			break
		}
		keep = append(keep, s)
	}
	return strings.Join(keep, "/")
}
