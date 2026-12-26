package s3

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Vectors from the AWS Signature V4 test suite (credential scope 20150830/us-east-1/service) and the
// Amazon S3 documentation ("Examples: Signature Calculations in AuthorizationHeader").

var suiteCreds = Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}
var suiteTime = time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)

func TestSigV4SuiteVectors(t *testing.T) {
	cases := []struct {
		name, method, target, body, sig string
		hdr                             map[string]string
		signed                          string
	}{
		{"get-vanilla", "GET", "/", "", "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31", nil, "host;x-amz-date"},
		{"get-vanilla-query-order-key-case", "GET", "/?Param2=value2&Param1=value1", "", "b97d918cfa904a5beff61c982a1b6f458b799221646efd99d3219ec94cdf2500", nil, "host;x-amz-date"},
		{"get-vanilla-query", "GET", "/?Param1=value1", "", "a67d582fa61cc504c4bae71f336f98b97f1ea3c7a6bfe1b6e45aec72011b9aeb", nil, "host;x-amz-date"},
		{"post-vanilla", "POST", "/", "", "5da7c1a2acd57cee7505fc6676e4e544621c30862966e37dddb68e92efbe5d6b", nil, "host;x-amz-date"},
		{"post-x-www-form-urlencoded", "POST", "/", "Param1=value1", "ff11897932ad3f4e8b18135d722051e5ac45fc38421b1da7b9d196a0fe09473a",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, "content-type;host;x-amz-date"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, "http://example.amazonaws.com"+c.target, strings.NewReader(c.body))
			req.Host = "example.amazonaws.com"
			req.Header = http.Header{}
			for k, v := range c.hdr {
				req.Header.Set(k, v)
			}
			signer{Creds: suiteCreds, Region: "us-east-1", Service: "service"}.Sign(req, hexSHA256([]byte(c.body)), suiteTime)
			want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=" +
				c.signed + ", Signature=" + c.sig
			if got := req.Header.Get("Authorization"); got != want {
				t.Fatalf("\n got %s\nwant %s", got, want)
			}
		})
	}
}

func TestSigV4S3DocExamples(t *testing.T) {
	creds := Credentials{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
	now := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name, target, sig, signed string
		hdr                       map[string]string
	}{
		{"get-object-range", "/test.txt", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
			"host;range;x-amz-content-sha256;x-amz-date", map[string]string{"Range": "bytes=0-9"}},
		{"get-bucket-lifecycle", "/?lifecycle", "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543",
			"host;x-amz-content-sha256;x-amz-date", nil},
		{"list-objects", "/?max-keys=2&prefix=J", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7",
			"host;x-amz-content-sha256;x-amz-date", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://examplebucket.s3.amazonaws.com"+c.target, nil)
			req.Host = "examplebucket.s3.amazonaws.com"
			req.Header = http.Header{}
			for k, v := range c.hdr {
				req.Header.Set(k, v)
			}
			signer{Creds: creds, Region: "us-east-1", Service: "s3", S3: true, ContentSHA256Header: true}.Sign(req, emptySHA256, now)
			want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=" + c.signed + ",Signature=" + c.sig
			want = strings.ReplaceAll(want, ",", ", ")
			if got := req.Header.Get("Authorization"); got != want {
				t.Fatalf("\n got %s\nwant %s", got, want)
			}
		})
	}
}

func TestSigV4SessionTokenSigned(t *testing.T) {
	req := httptest.NewRequest("GET", "http://b.s3.amazonaws.com/k", nil)
	req.Header = http.Header{}
	c := suiteCreds
	c.SessionToken = "tok"
	signer{Creds: c, Region: "us-east-1", Service: "s3", S3: true, ContentSHA256Header: true}.Sign(req, emptySHA256, suiteTime)
	if !strings.Contains(req.Header.Get("Authorization"), "x-amz-security-token") || req.Header.Get("X-Amz-Security-Token") != "tok" {
		t.Fatal(req.Header)
	}
}

func TestURIEncode(t *testing.T) {
	if got := uriEncode("a b/ü~-_.*", false); got != "a%20b/%C3%BC~-_.%2A" {
		t.Fatal(got)
	}
	if got := uriEncode("a/b", true); got != "a%2Fb" {
		t.Fatal(got)
	}
}
