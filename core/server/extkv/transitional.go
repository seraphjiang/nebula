package extkv

import (
	"fmt"
	"sort"
	"strings"
)

// transitionalShared lists keys of first-party extensions that count as shared without the owner saying so, because the
// shipped dashboards and explore extensions predate the shared flag and the first-party search extension reads them with
// kv:read:<id>. It is a closed table, never extended: a new extension passes shared:true instead. It goes away when those
// two extensions mark their keys. This is the only place core names extension ids (allowed in tests/vanilla/guard.test.mjs).
var transitionalShared = map[string]string{"nebula.dashboards": "dashboards:", "nebula.explore": "queries:"}

// transitionalMigration marks the rows written before the shared column existed that the table above covers.
func transitionalMigration() string {
	ids := make([]string, 0, len(transitionalShared))
	for id := range transitionalShared {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var parts []string
	for _, id := range ids {
		pre := transitionalShared[id]
		parts = append(parts, fmt.Sprintf("(ext='%s' AND substr(key,1,%d)='%s')", id, len(pre), pre))
	}
	return "UPDATE ext_kv SET shared=1 WHERE " + strings.Join(parts, " OR ")
}
