package main

import (
	"flag"
	"strings"
	"testing"
)

func moduleIndex(name string) int {
	for i, m := range serveModules {
		if m.Name == name {
			return i
		}
	}
	return -1
}

// X34.2d-2: a module that decides access must never start without the authorization engine (the engine is built by wire_authz.go, and modules are
// built in file name order). Without it the module refuses to start with a message that names the cause, instead of failing open or answering
// 500 to every request.
func TestModulesThatNeedTheEngineRefuseToStartWithoutIt(t *testing.T) {
	for _, name := range []string{"alerting", "notify"} {
		idx := moduleIndex(name)
		if idx < 0 {
			t.Fatalf("module %s is not registered", name)
		}
		for label, env := range map[string]ServeEnv{"no services": {}, "services without the engine": {Services: &Services{}}} {
			_, _, err := serveModules[idx].Flags(flag.NewFlagSet("t", flag.ContinueOnError))(env)
			if err == nil || !strings.Contains(err.Error(), "authorization engine") {
				t.Errorf("%s with %s: want a refusal naming the authorization engine, got %v", name, label, err)
			}
		}
	}
}

// The engine is built before every module that uses it: the order is the registration order, which is file name order.
func TestTheEngineIsBuiltBeforeItsUsers(t *testing.T) {
	a := moduleIndex("authz")
	for _, name := range []string{"alerting", "notify", "svcid", "workflow"} {
		if i := moduleIndex(name); i >= 0 && i < a {
			t.Errorf("module %s is built before authz; rename its wire_ file so that it sorts after wire_authz.go", name)
		}
	}
}
