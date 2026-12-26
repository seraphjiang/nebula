package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters (OWASP minimum profile: 19 MiB, 2 iterations, 1 lane). They are stored in every hash,
// so they can be raised later without invalidating existing passwords.
type hashParams struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
}

var defaultHash = hashParams{Memory: 19 * 1024, Time: 2, Threads: 1}

const (
	minPassword = 12
	maxPassword = 256 // bounds the work an attacker can make us do
)

func validatePassword(pw, username string) error {
	if len(pw) < minPassword {
		return fmt.Errorf("the password must be at least %d characters", minPassword)
	}
	if len(pw) > maxPassword {
		return fmt.Errorf("the password must be at most %d characters", maxPassword)
	}
	if strings.EqualFold(pw, username) {
		return errors.New("the password must differ from the username")
	}
	return nil
}

func hashPassword(pw string, hp hashParams) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, hp.Time, hp.Memory, hp.Threads, 32)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, hp.Memory, hp.Time, hp.Threads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// verifyPassword is constant-time in the comparison. Malformed or absurd stored parameters fail closed.
func verifyPassword(pw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var v int
	var hp hashParams
	var p uint
	if _, err := fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &hp.Memory, &hp.Time, &p); err != nil || p == 0 || p > 16 {
		return false
	}
	hp.Threads = uint8(p)
	if hp.Memory > 256*1024 || hp.Memory < 8 || hp.Time == 0 || hp.Time > 10 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) < 16 || len(salt) < 8 {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, hp.Time, hp.Memory, hp.Threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
