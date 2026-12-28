package authztest

import (
	"os"
	"strconv"
)

func envSeed() int64 {
	n, _ := strconv.ParseInt(os.Getenv("AUTHZ_SEED"), 10, 64)
	return n
}
