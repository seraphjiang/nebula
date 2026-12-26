package s3

import (
	"net/http"
	"time"
)

// SignRequest signs req for Amazon S3 (or an S3 compatible store) with Signature Version 4. payloadHash is the
// lowercase hex SHA-256 of the body (EmptyPayloadHash for no body). Other packages that speak the S3 protocol
// (extension registries and package storage) use it so there is one signer in the binary.
func SignRequest(req *http.Request, c Credentials, region, payloadHash string, now time.Time) {
	signer{Creds: c, Region: region, Service: "s3", S3: true, ContentSHA256Header: true}.Sign(req, payloadHash, now)
}

// EmptyPayloadHash is the SHA-256 of an empty body.
const EmptyPayloadHash = emptySHA256
