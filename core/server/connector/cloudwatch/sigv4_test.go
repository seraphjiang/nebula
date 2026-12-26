package cloudwatch

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Vector "get-vanilla" from the AWS SigV4 test suite.
func TestSignV4KnownVector(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://example.amazonaws.com/", nil)
	c := credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}
	signV4(req, nil, c, "us-east-1", "service", time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestSignV4SessionTokenAndQuery(t *testing.T) {
	req, _ := http.NewRequest("POST", "https://monitoring.us-east-1.amazonaws.com/?b=2&a=1+x", nil)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	signV4(req, []byte("x"), credentials{"AK", "SK", "TOK"}, "us-east-1", "monitoring", time.Unix(0, 0))
	a := req.Header.Get("Authorization")
	if !strings.Contains(a, "SignedHeaders=content-type;host;x-amz-date;x-amz-security-token") {
		t.Fatal(a)
	}
	if got := canonicalQuery(req.URL.Query()); got != "a=1%20x&b=2" {
		t.Fatal(got)
	}
}
