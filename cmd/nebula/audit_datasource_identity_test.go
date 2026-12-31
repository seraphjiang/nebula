package main

import (
	"context"
	"testing"

	"nebula.dev/nebula/core/server/datasource"
)

// p73a: the audit row of a datasource that uses the server's own AWS identity says which role was lent; others carry no such field.
func TestDatasourceAuditRowNamesTheLentIdentity(t *testing.T) {
	a := newAuditLogAuditor(nil, nil)
	for _, act := range []string{"create", "update", "test", "query"} {
		en, ok := a.entry(context.Background(), datasource.AuditEvent{Action: act, DatasourceID: "ds_1", Type: "opensearch", Outcome: "ok", Identity: "search-reader-prod"})
		if !ok || en.Detail["awsIdentity"] != "search-reader-prod" {
			t.Errorf("%s: %v", act, en.Detail)
		}
		en, _ = a.entry(context.Background(), datasource.AuditEvent{Action: act, DatasourceID: "ds_1", Type: "opensearch", Outcome: "ok"})
		if _, has := en.Detail["awsIdentity"]; has {
			t.Errorf("%s: a datasource without the lent role names one", act)
		}
	}
}
