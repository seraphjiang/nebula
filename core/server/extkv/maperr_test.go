package extkv

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"nebula.dev/nebula/core/server/apierr"
)

// R183-02: a deadline that ran out is a 504 with a plain reason, not a 500 internal error; another unknown error stays internal.
func TestMapErrAnswersADeadlineWith504(t *testing.T) {
	for _, err := range []error{context.DeadlineExceeded, fmt.Errorf("list: %w", context.DeadlineExceeded)} {
		ae, ok := mapErr(err).(*apierr.Error)
		if !ok || ae.Status != http.StatusGatewayTimeout || ae.Code != "storage_timeout" || ae.Message == "" || ae.Hint == "" {
			t.Fatalf("%v -> %#v", err, ae)
		}
	}
	if ae := mapErr(fmt.Errorf("boom")).(*apierr.Error); ae.Status != http.StatusInternalServerError {
		t.Fatalf("an unknown error is %d", ae.Status)
	}
}
