package redact

import (
	"strings"
	"testing"
)

// S-078: credential shapes that driver errors carry.
func TestFloorDriverErrorShapes(t *testing.T) {
	for in, secret := range map[string]string{
		"Error 1045: Access denied; dsn app:s3cr3tpassw@tcp(db.internal:3306)/prod":              "s3cr3tpassw",
		"dial failed app:s3cr3tpassw@unix(/var/run/x.sock)/db":                                   "s3cr3tpassw",
		"AWSAccessKeyId=AKIAIOSFODNN7EXAMPLE Signature=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY": "wJalrXUtnFEMI/K7MDENG",
		"x?X-Amz-Signature=0123456789abcdef0123456789abcdef&X-Amz-Date=20260101T000000Z":         "0123456789abcdef",
		"X-Amz-Security-Token=IQoJb3JpZ2luX2VjEXAMPLETOKENVALUE123":                              "IQoJb3JpZ2luX2VjEXAMPLE",
	} {
		out, n := Floor(in, "[x]")
		if n == 0 || strings.Contains(out, secret) {
			t.Errorf("%q -> %q", in, out)
		}
	}
	// nothing useful is lost from text without a credential
	for _, in := range []string{"Code: 516. DB::Exception: Table default.x doesn't exist", "signature mismatch in column list", "user:name@host is not valid"} {
		if out, n := Floor(in, "[x]"); out != in || n != 0 {
			t.Errorf("%q changed to %q", in, out)
		}
	}
}

func TestCppStyleNamesAreNotAddresses(t *testing.T) {
	in := "Code: 516. DB::Exception: Authentication failed"
	if out := Default().Message(SinkLog, in); out != in {
		t.Fatalf("%q", out)
	}
	if out := Default().Message(SinkLog, "client 2001:db8::8a2e:370:7334 refused"); strings.Contains(out, "2001:db8") {
		t.Fatalf("a real IPv6 address survived: %q", out)
	}
}
