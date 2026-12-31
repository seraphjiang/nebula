package extkv

import (
	"encoding/json"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// G7.2: a managed document written by a provisioning request carries the mark; an ordinary write or delete (and its dry run) is refused with
// 409 dashboard_provisioned, only a provisioning request may change or delete it, and a person who may not write it learns nothing from the mark.
func TestProvisionedManagedDocumentIsReadOnlyForOrdinaryRequests(t *testing.T) {
	e := newMEnv(t, "alice", "adam")
	pctx := tenant.WithProvisioning(bg)
	m, _ := managedFor(dash, "dashboards:ws")
	val := json.RawMessage(`{"id":"ws","name":"n"}`)

	// a provisioning request writes a workspace document: marked
	it, err := e.kv.Put(pctx, admin, dash, "tenant", "dashboards:ws", val)
	if err != nil || !it.Provisioned {
		t.Fatalf("put by provisioning: %+v %v", it, err)
	}
	got, err := e.kv.Get(bg, alice, dash, "tenant", "dashboards:ws")
	if err != nil || got == nil || !got.Provisioned {
		t.Fatalf("a reader does not see the mark: %+v %v", got, err)
	}
	listed, err := e.kv.List(bg, alice, dash, "tenant", "dashboards:", 10)
	if err != nil || len(listed) != 1 || !listed[0].Provisioned {
		t.Fatalf("list: %+v %v", listed, err)
	}

	// an ordinary administrator: refused, also as a dry run, for put and delete; nothing changed
	if _, err := e.kv.Put(bg, admin, dash, "tenant", "dashboards:ws", json.RawMessage(`{"id":"ws","name":"hijack"}`)); code(err) != "dashboard_provisioned" {
		t.Fatalf("put: %v", err)
	}
	if _, err := e.kv.mPut(bg, admin, m, "tenant", "dashboards:ws", val, nil, true); code(err) != "dashboard_provisioned" {
		t.Fatalf("dry run put: %v", err)
	}
	if err := e.kv.Delete(bg, admin, dash, "tenant", "dashboards:ws"); code(err) != "dashboard_provisioned" {
		t.Fatalf("delete: %v", err)
	}
	if err := e.kv.mDelete(bg, admin, m, "tenant", "dashboards:ws", true); code(err) != "dashboard_provisioned" {
		t.Fatalf("dry run delete: %v", err)
	}
	if got, _ := e.kv.Get(bg, alice, dash, "tenant", "dashboards:ws"); got == nil || string(got.Value) != string(val) {
		t.Fatalf("a refused request changed it: %+v", got)
	}

	// somebody who may not write it gets the ordinary denial, not the 409 (the mark is no hint about a document they cannot change)
	if _, err := e.kv.Put(bg, bob, dash, "tenant", "dashboards:ws", val); err == nil || code(err) == "dashboard_provisioned" {
		t.Fatalf("a person without write access: %v", err)
	}
	if err := e.kv.Delete(bg, bob, dash, "tenant", "dashboards:ws"); code(err) == "dashboard_provisioned" {
		t.Fatalf("a person without delete access: %v", err)
	}

	// a provisioning request changes it, keeps the mark, and may delete it
	it, err = e.kv.Put(pctx, admin, dash, "tenant", "dashboards:ws", json.RawMessage(`{"id":"ws","name":"v2"}`))
	if err != nil || !it.Provisioned {
		t.Fatalf("%+v %v", it, err)
	}
	if err := e.kv.Delete(pctx, admin, dash, "tenant", "dashboards:ws"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.kv.Get(bg, alice, dash, "tenant", "dashboards:ws"); got != nil {
		t.Fatalf("still there: %+v", got)
	}
}

func TestProvisioningTakesOverAWorkspaceDocumentAndNeverMarksPersonalOnes(t *testing.T) {
	e := newMEnv(t, "alice", "adam")
	pctx := tenant.WithProvisioning(bg)
	// a workspace document made by hand is taken over by the next provisioning write
	if _, err := e.kv.Put(bg, admin, dash, "tenant", "dashboards:old", json.RawMessage(`{"id":"old","name":"by hand"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.kv.Get(bg, admin, dash, "tenant", "dashboards:old"); got == nil || got.Provisioned {
		t.Fatalf("%+v", got)
	}
	if _, err := e.kv.Put(pctx, admin, dash, "tenant", "dashboards:old", json.RawMessage(`{"id":"old","name":"from file"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.kv.Put(bg, admin, dash, "tenant", "dashboards:old", json.RawMessage(`{"id":"old","name":"again"}`)); code(err) != "dashboard_provisioned" {
		t.Fatalf("taken over: %v", err)
	}
	// a provisioning request for a personal document (scope user) does not mark it
	if it, err := e.kv.Put(pctx, admin, dash, "user", "dashboards:mine", json.RawMessage(`{"id":"mine","name":"n"}`)); err != nil || it.Provisioned {
		t.Fatalf("%+v %v", it, err)
	}
	if got, _ := e.kv.Get(bg, admin, dash, "user", "dashboards:mine"); got == nil || got.Provisioned {
		t.Fatalf("%+v", got)
	}
	if _, err := e.kv.Put(bg, admin, dash, "user", "dashboards:mine", json.RawMessage(`{"id":"mine","name":"edited"}`)); err != nil {
		t.Fatalf("a personal document must stay editable: %v", err)
	}
	// ordinary documents are never marked
	if it, err := e.kv.Put(bg, alice, dash, "user", "dashboards:a", json.RawMessage(`{"id":"a","name":"n"}`)); err != nil || it.Provisioned {
		t.Fatalf("%+v %v", it, err)
	}
	// other extensions' keys are not managed and have no mark
	if it, err := e.kv.Put(pctx, admin, "nebula.other", "tenant", "k", json.RawMessage(`1`)); err != nil || it.Provisioned {
		t.Fatalf("%+v %v", it, err)
	}
}
