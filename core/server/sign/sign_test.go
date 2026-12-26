package sign

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

func TestBlake2bVectors(t *testing.T) {
	// RFC 7693 appendix A and the empty string.
	cases := map[string]string{
		"abc": "ba80a53f981c4d0d6a2797b69f12f6e94c212f14685ac4b74b12bb6fdbffa2d17d87c5392aab792dc252d5de4533cc9518d38aa8dbf1925ab92386edd4009923",
		"":    "786a02f742015903c6c6fd852552d272912f4740e15847618a86e217f71f5419d25e1031afee585313896444934eb04b903a685b1448b755d56f701afe9be2ce",
	}
	for in, want := range cases {
		got := blake2b512([]byte(in))
		if hex.EncodeToString(got[:]) != want {
			t.Errorf("blake2b(%q) = %x", in, got)
		}
	}
	// multi-block input must not equal a truncated one and be stable
	big := []byte(strings.Repeat("x", 1000))
	a, b := blake2b512(big), blake2b512(big[:999])
	if a == b {
		t.Fatal("different inputs hashed equal")
	}
}

func TestSignVerifyRoundTrip(t *testing.T) {
	sk, pk, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("package bytes")
	for _, legacy := range []bool{false, true} {
		var sg Signature
		if legacy {
			sg = sk.SignLegacy(msg, "id=a version=1.0.0")
		} else {
			sg = sk.Sign(msg, "id=a version=1.0.0")
		}
		parsed, err := ParseSignature(sg.String())
		if err != nil {
			t.Fatal(err)
		}
		if err := Verify(pk, msg, parsed); err != nil {
			t.Fatalf("legacy=%v: %v", legacy, err)
		}
		if err := Verify(pk, []byte("other"), parsed); !errors.Is(err, ErrBadSignature) {
			t.Fatalf("tampered message accepted: %v", err)
		}
		parsed.TrustedComment = "id=a version=9.9.9"
		if err := Verify(pk, msg, parsed); !errors.Is(err, ErrBadSignature) {
			t.Fatalf("tampered trusted comment accepted: %v", err)
		}
	}
}

func TestKeyringRejectsUnknownKeyAndBitFlips(t *testing.T) {
	sk, pk, _ := GenerateKey()
	other, _, _ := GenerateKey()
	msg := []byte("m")
	ring := NewKeyring(pk)
	if _, _, err := ring.Verify(msg, sk.Sign(msg, "c").String()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ring.Verify(msg, other.Sign(msg, "c").String()); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("unknown key: %v", err)
	}
	// forge: another key's signature relabelled with the trusted key id must fail the math
	forged := other.Sign(msg, "c")
	forged.KeyID = pk.ID
	if _, _, err := ring.Verify(msg, forged.String()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("forged key id: %v", err)
	}
	for _, bad := range []string{"", "garbage", "untrusted comment: x\nAAAA\ntrusted comment: y\nAAAA\n"} {
		if _, _, err := ring.Verify(msg, bad); !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestPublicKeyAndSecretKeyFormats(t *testing.T) {
	sk, pk, _ := GenerateKey()
	back, err := ParsePublicKey(pk.File())
	if err != nil || back.ID != pk.ID || string(back.Key) != string(pk.Key) {
		t.Fatalf("pub round trip: %v", err)
	}
	if _, err := ParsePublicKey(pk.String() + "\nextra"); err == nil {
		t.Fatal("extra line accepted")
	}
	sk2, err := ParseSecretKey(sk.String())
	if err != nil || sk2.Public().String() != pk.String() {
		t.Fatalf("secret round trip: %v", err)
	}
	id, err := ParseKeyID(pk.ID.String())
	if err != nil || id != pk.ID {
		t.Fatalf("key id round trip: %v", err)
	}
}

// Digest of blake2b-512 outputs for inputs of length 0..519, computed with Python's hashlib.
func TestBlake2bMatchesReferenceAcrossBlockBoundaries(t *testing.T) {
	acc := sha256.New()
	for n := 0; n < 520; n++ {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte((i*7 + n) % 256)
		}
		h := blake2b512(b)
		acc.Write(h[:])
	}
	if got := hex.EncodeToString(acc.Sum(nil)); got != "4887908cfa8dfbe6a806a66971634699c98c69f2789bb92d82f85050230d6bf8" {
		t.Fatalf("got %s", got)
	}
}
