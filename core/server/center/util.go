package center

import (
	"strconv"
	"time"
)

func fmtInt(n int64) string { return strconv.FormatInt(n, 10) }

func timeFromUnix(u int64) time.Time { return time.Unix(u, 0).UTC() }
