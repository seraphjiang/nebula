package registry

import (
	"strconv"
	"strings"
)

// CompareVersions compares semver-ish strings (MAJOR.MINOR.PATCH[-pre]); build metadata is ignored.
// A prerelease sorts below its release. Returns -1, 0 or 1.
func CompareVersions(a, b string) int {
	an, ap := splitVer(a)
	bn, bp := splitVer(b)
	for i := 0; i < 3; i++ {
		if an[i] != bn[i] {
			if an[i] < bn[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case ap == bp:
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	}
	as, bs := strings.Split(ap, "."), strings.Split(bp, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, xe := strconv.Atoi(as[i])
		y, ye := strconv.Atoi(bs[i])
		switch {
		case xe == nil && ye == nil && x != y:
			return cmpInt(x, y)
		case xe == nil && ye != nil:
			return -1
		case xe != nil && ye == nil:
			return 1
		case xe != nil && ye != nil && as[i] != bs[i]:
			return strings.Compare(as[i], bs[i])
		}
	}
	return cmpInt(len(as), len(bs))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	} else if a > b {
		return 1
	}
	return 0
}

func splitVer(v string) ([3]int, string) {
	v, _, _ = strings.Cut(v, "+")
	v, pre, _ := strings.Cut(v, "-")
	var n [3]int
	for i, part := range strings.SplitN(v, ".", 3) {
		n[i], _ = strconv.Atoi(part)
	}
	return n, pre
}
