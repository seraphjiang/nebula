package s3

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/netguard"
)

const listBucketsXML = `<?xml version="1.0" encoding="UTF-8"?>
<ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Owner><ID>abc</ID><DisplayName>me</DisplayName></Owner>
<Buckets><Bucket><Name>logs-prod</Name><CreationDate>2023-01-02T03:04:05.000Z</CreationDate></Bucket>
<Bucket><Name>data</Name><CreationDate>2022-11-12T00:00:00.000Z</CreationDate></Bucket></Buckets></ListAllMyBucketsResult>`

const listPage1 = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>logs-prod</Name><Prefix>app/</Prefix><KeyCount>3</KeyCount><MaxKeys>1000</MaxKeys><Delimiter>/</Delimiter><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated><NextContinuationToken>1ueGcxLPRx1Tr/XYExHnhbYLgveDs2J/wm36Hy4vbOwM=</NextContinuationToken>
<Contents><Key>app/a+b%2Bc%20d.csv</Key><LastModified>2024-05-01T10:00:00.000Z</LastModified><ETag>&quot;9b2cf535f27731c974343645a3985328&quot;</ETag><Size>1234</Size><StorageClass>STANDARD</StorageClass></Contents>
<CommonPrefixes><Prefix>app/2024/</Prefix></CommonPrefixes></ListBucketResult>`

const listPage2 = `<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsTruncated>false</IsTruncated>
<Contents><Key>app/z.json</Key><LastModified>2024-05-02T10:00:00.000Z</LastModified><ETag>&quot;e&quot;</ETag><Size>5</Size><StorageClass>GLACIER</StorageClass></Contents></ListBucketResult>`

const csvObj = "id,name,score,active,seen,zip\n1,alice,1.5,true,2024-05-01T10:00:00Z,00123\n2,\"bob, jr\",,false,2024-05-02T10:00:00Z,00456\n3,carol,3,true,2024-05-03T10:00:00Z,\n"

func errXML(code, msg string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><Error><Code>` + code + `</Code><Message>` + msg + `</Message><RequestId>4442587FB7D0A2F9</RequestId></Error>`
}

type fake struct {
	mu    sync.Mutex
	paths []string
	auths []string
	reqs  []*http.Request
	objs  map[string][]byte // "bucket/key"
}

func (f *fake) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.RequestURI())
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.reqs = append(f.reqs, r)
		f.mu.Unlock()
		p := r.URL.EscapedPath()
		switch {
		case p == "/":
			fmt.Fprint(w, listBucketsXML)
		case strings.HasSuffix(p, "/") || p == "/logs-prod":
			if r.URL.Query().Get("continuation-token") != "" {
				fmt.Fprint(w, listPage2)
			} else {
				fmt.Fprint(w, listPage1)
			}
		default:
			if strings.HasPrefix(p, "/denied/") {
				w.WriteHeader(403)
				fmt.Fprint(w, errXML("AccessDenied", "Access Denied"))
				return
			}
			b, ok := f.objs[strings.TrimPrefix(r.URL.Path, "/")]
			if !ok {
				w.WriteHeader(404)
				fmt.Fprint(w, errXML("NoSuchKey", "The specified key does not exist."))
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(b)))
			w.Write(b)
		}
	})
}

func setup(t *testing.T, objs map[string][]byte, extraCfg string) (*Connector, connector.Instance, *fake) {
	f := &fake{objs: objs}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	c := New()
	c.now = func() time.Time { return time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC) }
	cfg := `{"endpoint":"` + srv.URL + `","region":"eu-west-1","allowLoopback":true` + extraCfg + `}`
	return c, connector.Instance{Config: json.RawMessage(cfg), Secrets: map[string]string{
		"accessKeyId": "AKIDEXAMPLE", "secretAccessKey": "topsecretkey", "sessionToken": "sess"}}, f
}

func q(t *testing.T, c *Connector, in connector.Instance, query string, max int) (connector.Frame, error) {
	t.Helper()
	fr, err := c.Query(context.Background(), in, connector.Request{Query: json.RawMessage(query), MaxRows: max})
	if err != nil {
		return connector.Frame{}, err
	}
	return fr[0], nil
}

func code(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return "NOT-APIERR:" + fmt.Sprint(err)
}

func TestListBucketsAndSigning(t *testing.T) {
	c, in, f := setup(t, nil, "")
	fr, err := q(t, c, in, `{"op":"listBuckets"}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if fr.Values[0][0] != "logs-prod" || fr.Fields[1].Type != connector.TypeTime {
		t.Fatalf("%+v", fr)
	}
	a := f.auths[0]
	if !strings.HasPrefix(a, "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20240501/eu-west-1/s3/aws4_request") ||
		!strings.Contains(a, "SignedHeaders=host;x-amz-content-sha256;x-amz-date;x-amz-security-token") {
		t.Fatalf("auth: %s", a)
	}
	if strings.Contains(a, "topsecretkey") || f.reqs[0].Header.Get("X-Amz-Security-Token") != "sess" {
		t.Fatal("secret handling")
	}
	// server-side recomputation of the signature over the real HTTP request
	r := f.reqs[0]
	got := r.Header.Get("Authorization")
	r2 := httptest.NewRequest("GET", "http://"+r.Host+r.URL.RequestURI(), nil)
	r2.Host = r.Host
	r2.Header = http.Header{"X-Amz-Security-Token": {"sess"}}
	signer{Creds: Credentials{"AKIDEXAMPLE", "topsecretkey", "sess"}, Region: "eu-west-1", Service: "s3", S3: true, ContentSHA256Header: true}.
		Sign(r2, emptySHA256, c.now())
	if r2.Header.Get("Authorization") != got {
		t.Fatalf("signature mismatch\n%s\n%s", r2.Header.Get("Authorization"), got)
	}
}

func TestListPaginationAndKeyDecoding(t *testing.T) {
	c, in, f := setup(t, nil, "")
	fr, err := q(t, c, in, `{"op":"list","bucket":"logs-prod","prefix":"app/"}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr.Values[0]) != 3 || len(f.paths) != 2 {
		t.Fatalf("rows=%d reqs=%v", len(fr.Values[0]), f.paths)
	}
	if fr.Values[0][0] != "prefix" || fr.Values[1][0] != "app/2024/" {
		t.Errorf("prefix row: %v", fr.Values[1])
	}
	if fr.Values[1][1] != "app/a b+c d.csv" {
		t.Errorf("url decoding: %q", fr.Values[1][1])
	}
	if fr.Values[2][1] != float64(1234) || fr.Values[4][1] != "9b2cf535f27731c974343645a3985328" {
		t.Errorf("size/etag: %v %v", fr.Values[2][1], fr.Values[4][1])
	}
	if !strings.Contains(f.paths[1], "continuation-token=1ueGcxLPRx1Tr%2FXYExHnhbYLgveDs2J%2Fwm36Hy4vbOwM%3D") {
		t.Errorf("token not encoded: %s", f.paths[1])
	}
	// row cap
	fr, err = q(t, c, in, `{"op":"list","bucket":"logs-prod","prefix":"app/"}`, 2)
	if err != nil || len(fr.Values[0]) != 2 || !fr.Meta.Truncated {
		t.Fatalf("cap: %v %+v ", err, fr.Meta)
	}
}

func TestGetCSVTypeInference(t *testing.T) {
	c, in, _ := setup(t, map[string][]byte{"logs-prod/app/d ir/t.csv": []byte(csvObj)}, "")
	fr, err := q(t, c, in, `{"op":"get","bucket":"logs-prod","key":"app/d ir/t.csv"}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []connector.FieldType{connector.TypeNumber, connector.TypeString, connector.TypeNumber, connector.TypeBool, connector.TypeTime, connector.TypeString}
	for i, w := range want {
		if fr.Fields[i].Type != w {
			t.Errorf("%s: %s want %s", fr.Fields[i].Name, fr.Fields[i].Type, w)
		}
	}
	if fr.Values[1][1] != "bob, jr" || fr.Values[2][1] != nil || fr.Values[2][2] != float64(3) || fr.Values[5][0] != "00123" || fr.Values[3][1] != false {
		t.Errorf("values: %v", fr.Values)
	}
	// row cap
	fr, _ = q(t, c, in, `{"op":"get","bucket":"logs-prod","key":"app/d ir/t.csv"}`, 2)
	if len(fr.Values[0]) != 2 || !fr.Meta.Truncated {
		t.Errorf("row cap: %+v", fr.Meta)
	}
	// no header
	fr, _ = q(t, c, in, `{"op":"get","bucket":"logs-prod","key":"app/d ir/t.csv","csvHeader":false}`, 0)
	if fr.Fields[0].Name != "col1" || len(fr.Values[0]) != 4 {
		t.Errorf("headerless: %+v", fr.Fields)
	}
}

func TestGetJSONAndNDJSON(t *testing.T) {
	nd := "{\"ts\":\"2024-05-01T10:00:00Z\",\"n\":1,\"tags\":[\"a\"]}\n{\"ts\":\"2024-05-01T11:00:00Z\",\"n\":2.5,\"extra\":true}\n"
	arr := `[{"a":1,"b":{"x":1}},{"a":2,"b":null},3]`
	obj := `{"name":"x","count":4}`
	c, in, _ := setup(t, map[string][]byte{"b/x.ndjson": []byte(nd), "b/x.json": []byte(arr), "b/o.json": []byte(obj)}, "")
	fr, err := q(t, c, in, `{"op":"get","bucket":"bkt","key":"x.ndjson"}`, 0)
	_ = fr
	if code(err) != "not_found" {
		t.Fatalf("wrong bucket should be not found: %v", err)
	}
	c, in, _ = setup(t, map[string][]byte{"bkt/x.ndjson": []byte(nd), "bkt/x.json": []byte(arr), "bkt/o.json": []byte(obj)}, "")
	fr, err = q(t, c, in, `{"op":"get","bucket":"bkt","key":"x.ndjson"}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	ty := map[string]connector.FieldType{}
	col := map[string][]any{}
	for i, fl := range fr.Fields {
		ty[fl.Name], col[fl.Name] = fl.Type, fr.Values[i]
	}
	if ty["ts"] != connector.TypeTime || ty["n"] != connector.TypeNumber || ty["tags"] != connector.TypeJSON || ty["extra"] != connector.TypeBool {
		t.Errorf("%+v", fr.Fields)
	}
	if col["extra"][0] != nil || col["extra"][1] != true || col["n"][1] != 2.5 {
		t.Errorf("%v", fr.Values)
	}
	fr, err = q(t, c, in, `{"op":"get","bucket":"bkt","key":"x.json"}`, 0)
	if err != nil || len(fr.Values[0]) != 3 || fr.Fields[len(fr.Fields)-1].Name != "value" {
		t.Fatalf("array: %v %+v", err, fr.Fields)
	}
	fr, err = q(t, c, in, `{"op":"get","bucket":"bkt","key":"x.json"}`, 1)
	if err != nil || len(fr.Values[0]) != 1 || !fr.Meta.Truncated {
		t.Fatalf("array cap: %v %+v", err, fr.Meta)
	}
	fr, err = q(t, c, in, `{"op":"get","bucket":"bkt","key":"o.json"}`, 0)
	if err != nil || len(fr.Values[0]) != 1 || fr.Values[0][0] != float64(4) {
		t.Fatalf("object: %v %+v", err, fr)
	}
}

func TestGzipAndByteCaps(t *testing.T) {
	var gzb bytes.Buffer
	zw := gzip.NewWriter(&gzb)
	zw.Write([]byte(csvObj))
	zw.Close()
	big := strings.Repeat("0123456789", 100000) // compresses to almost nothing
	var bomb bytes.Buffer
	zw = gzip.NewWriter(&bomb)
	zw.Write([]byte("a\n" + big))
	zw.Close()
	var rows strings.Builder
	rows.WriteString("n\n")
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&rows, "%d\n", i)
	}
	c, in, _ := setup(t, map[string][]byte{
		"bkt/t.csv.gz": gzb.Bytes(), "bkt/bomb.csv.gz": bomb.Bytes(), "bkt/rows.csv": []byte(rows.String()),
		"bkt/huge.json": []byte(`[` + strings.Repeat(`{"a":1},`, 5000) + `{"a":1}]`), "bkt/bad.csv.gz": []byte("not gzip"),
	}, `,"maxObjectBytes":4096`)
	fr, err := q(t, c, in, `{"op":"get","bucket":"bkt","key":"t.csv.gz"}`, 0)
	if err != nil || len(fr.Values[0]) != 3 {
		t.Fatalf("gz: %v", err)
	}
	fr, err = q(t, c, in, `{"op":"get","bucket":"bkt","key":"bomb.csv.gz"}`, 0)
	if err != nil || !fr.Meta.Truncated {
		t.Fatalf("decompression bomb must be capped: %v %+v", err, fr.Meta)
	}
	fr, err = q(t, c, in, `{"op":"get","bucket":"bkt","key":"rows.csv"}`, 0)
	if err != nil || !fr.Meta.Truncated || len(fr.Values[0]) == 0 || len(fr.Values[0]) >= 5000 {
		t.Fatalf("byte cap: %v rows=%d", err, len(fr.Values[0]))
	}
	last := fr.Values[0][len(fr.Values[0])-1]
	if last != float64(len(fr.Values[0])-1) { // partial trailing record was dropped, so the sequence is intact
		t.Errorf("last row %v for %d rows", last, len(fr.Values[0]))
	}
	if _, err = q(t, c, in, `{"op":"get","bucket":"bkt","key":"huge.json"}`, 0); code(err) != "result_too_large" {
		t.Fatalf("json over cap: %v", err)
	}
	if _, err = q(t, c, in, `{"op":"get","bucket":"bkt","key":"bad.csv.gz"}`, 0); code(err) != "query_invalid" {
		t.Fatalf("bad gzip: %v", err)
	}
}

func TestParquetUnsupportedAndBadFormats(t *testing.T) {
	c, in, f := setup(t, nil, "")
	if _, err := q(t, c, in, `{"op":"get","bucket":"bkt","key":"a.parquet"}`, 0); code(err) != "format_unsupported" {
		t.Fatal(err)
	}
	if _, err := q(t, c, in, `{"op":"get","bucket":"bkt","key":"a.bin"}`, 0); code(err) != "validation_failed" {
		t.Fatal(err)
	}
	if len(f.paths) != 0 {
		t.Fatal("must not hit the network for unsupported formats")
	}
}

func TestKeyAndBucketSafety(t *testing.T) {
	c, in, f := setup(t, map[string][]byte{"bkt/ok.csv": []byte("a\n1\n")}, `,"keyPrefix":"pub/","allowedBuckets":["bkt"]`)
	bad := []string{
		`{"op":"get","bucket":"bkt","key":"pub/../secret.csv"}`, `{"op":"get","bucket":"bkt","key":"pub/./x.csv"}`,
		`{"op":"get","bucket":"bkt","key":"/pub/x.csv"}`, `{"op":"get","bucket":"bkt","key":"pub/x\u0000.csv"}`,
		`{"op":"get","bucket":"bkt","key":"pub/..\\x.csv"}`, `{"op":"get","bucket":"bkt","key":"other/x.csv"}`,
		`{"op":"get","bucket":"bkt","key":""}`, `{"op":"get","bucket":"other","key":"pub/x.csv"}`,
		`{"op":"get","bucket":"bkt/../x","key":"pub/x.csv"}`, `{"op":"list","bucket":"bkt","prefix":"private/"}`,
		`{"op":"list","bucket":"bkt","prefix":"pub/../"}`, `{"op":"get","bucket":"bkt","key":"pub/x.csv","extra":1}`, `{"op":"nope"}`,
	}
	for _, s := range bad {
		if _, err := q(t, c, in, s, 0); err == nil {
			t.Errorf("accepted %s", s)
		} else if strings.HasPrefix(code(err), "NOT-APIERR") {
			t.Errorf("%s: %v", s, err)
		}
	}
	if len(f.paths) != 0 {
		t.Fatalf("rejected input reached the server: %v", f.paths)
	}
	// allowedBuckets hides other buckets in listBuckets without calling S3
	fr, err := q(t, c, in, `{"op":"listBuckets"}`, 0)
	if err != nil || len(fr.Values[0]) != 1 || fr.Values[0][0] != "bkt" || len(f.paths) != 0 {
		t.Fatalf("%v %+v", err, fr)
	}
	// default list prefix is the key prefix
	if _, err = q(t, c, in, `{"op":"list","bucket":"bkt"}`, 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.paths[0], "prefix=pub%2F") {
		t.Errorf("prefix not enforced: %s", f.paths[0])
	}
}

func TestKeyEncodedOnTheWire(t *testing.T) {
	c, in, f := setup(t, map[string][]byte{"bkt/a b/ü+x.csv": []byte("a\n1\n")}, "")
	if _, err := q(t, c, in, `{"op":"get","bucket":"bkt","key":"a b/ü+x.csv"}`, 0); err != nil {
		t.Fatal(err)
	}
	if f.paths[0] != "/bkt/a%20b/%C3%BC%2Bx.csv" {
		t.Errorf("wire path %s", f.paths[0])
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		body   string
		code   string
	}{
		{403, errXML("InvalidAccessKeyId", "The AWS Access Key Id you provided does not exist in our records."), "datasource_auth_failed"},
		{403, errXML("SignatureDoesNotMatch", "The request signature we calculated does not match"), "datasource_auth_failed"},
		{400, errXML("ExpiredToken", "The provided token has expired."), "datasource_auth_failed"},
		{403, errXML("AccessDenied", "Access Denied"), "datasource_auth_failed"},
		{403, "", "datasource_auth_failed"},
		{404, errXML("NoSuchBucket", "The specified bucket does not exist"), "not_found"},
		{404, errXML("NoSuchKey", "The specified key does not exist."), "not_found"},
		{301, errXML("PermanentRedirect", "The bucket you are attempting to access must be addressed using the specified endpoint."), "datasource_region_mismatch"},
		{400, errXML("AuthorizationHeaderMalformed", "the region 'us-east-1' is wrong; expecting 'eu-west-1'"), "datasource_region_mismatch"},
		{503, errXML("SlowDown", "Please reduce your request rate."), "datasource_busy"},
		{400, errXML("InvalidBucketName", "The specified bucket is not valid."), "query_invalid"},
		{500, "<html>boom</html>", "datasource_error"},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		in := connector.Instance{Config: json.RawMessage(`{"endpoint":"` + srv.URL + `","allowLoopback":true}`), Secrets: map[string]string{"accessKeyId": "A", "secretAccessKey": "topsecretkey"}}
		_, err := New().Query(context.Background(), in, connector.Request{Query: json.RawMessage(`{"op":"get","bucket":"bkt","key":"a.csv"}`)})
		srv.Close()
		if code(err) != tc.code {
			t.Errorf("%d %.40s: got %v want %s", tc.status, tc.body, err, tc.code)
		}
		if err != nil && strings.Contains(err.Error(), "topsecretkey") {
			t.Error("secret leaked")
		}
	}
}

func TestSSRFAndConfig(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	run := func(cfg string, sec map[string]string) error {
		return New().Test(context.Background(), connector.Instance{Config: json.RawMessage(cfg), Secrets: sec})
	}
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.DefaultPolicy())
	for _, cfg := range []string{`{"endpoint":"` + srv.URL + `"}`, `{"endpoint":"` + srv.URL + `","allowLoopback":true}`} {
		if err := run(cfg, nil); code(err) != "datasource_address_blocked" {
			t.Errorf("loopback without operator allowance (%s): %v", cfg, err)
		}
	}
	netguard.SetPlatform(old)
	if err := run(`{"endpoint":"http://169.254.169.254","allowLoopback":true}`, nil); code(err) != "datasource_address_blocked" {
		t.Errorf("metadata: %v", err)
	}
	if err := run(`{"endpoint":"http://[fd00:ec2::254]","allowLoopback":true}`, nil); code(err) != "datasource_address_blocked" {
		t.Errorf("metadata v6: %v", err)
	}
	for _, cfg := range []string{`{"endpoint":"ftp://x"}`, `{"endpoint":"http://u:p@x"}`, `{"region":"../x"}`, `{"allowedBuckets":["A_B"]}`, `{"keyPrefix":"a/../b"}`, `nope`} {
		if err := run(cfg, nil); code(err) != "validation_failed" {
			t.Errorf("%s: %v", cfg, err)
		}
	}
	if err := run(`{}`, map[string]string{"accessKeyId": "A"}); code(err) != "validation_failed" {
		t.Errorf("half credentials: %v", err)
	}
	// a redirect to the metadata IP must not be followed
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/", 302)
	}))
	defer redir.Close()
	if err := run(`{"endpoint":"`+redir.URL+`","allowLoopback":true}`, nil); code(err) != "datasource_region_mismatch" {
		t.Errorf("redirect: %v", err)
	}
}

func TestTestAndAnonymousAndRegistration(t *testing.T) {
	c, in, f := setup(t, nil, "")
	if err := c.Test(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	in.Secrets = nil
	if _, err := q(t, c, in, `{"op":"listBuckets"}`, 0); err != nil {
		t.Fatal(err)
	}
	if f.auths[len(f.auths)-1] != "" {
		t.Error("anonymous requests must be unsigned")
	}
	c2, in2, f2 := setup(t, nil, `,"allowedBuckets":["logs-prod"]`)
	if err := c2.Test(context.Background(), in2); err != nil || !strings.Contains(f2.paths[0], "max-keys=1") {
		t.Fatalf("%v %v", err, f2.paths)
	}
	reg, ok := connector.Default.Get("s3")
	if !ok {
		t.Fatal("not registered")
	}
	for _, s := range [][]byte{reg.ConfigSchema(), reg.SecretsSchema(), reg.QuerySchema()} {
		if !json.Valid(s) {
			t.Fatal("schema")
		}
	}
}

func TestAWSURLs(t *testing.T) {
	tg, _ := parseInstance(connector.Instance{Config: json.RawMessage(`{"region":"eu-west-1"}`)})
	if u := tg.buildURL("my-bucket", "a b/c.csv", nil).String(); u != "https://my-bucket.s3.eu-west-1.amazonaws.com/a%20b/c.csv" {
		t.Error(u)
	}
	if u := tg.buildURL("my.bucket", "k", nil).String(); u != "https://s3.eu-west-1.amazonaws.com/my.bucket/k" {
		t.Error(u)
	}
	if u := tg.buildURL("", "", nil).String(); u != "https://s3.eu-west-1.amazonaws.com/" {
		t.Error(u)
	}
}
