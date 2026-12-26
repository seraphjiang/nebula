// Package all registers every built in translator with translate.Default and migrate.Default.
package all

import (
	_ "nebula.dev/nebula/core/migrate/translate/clickhouse"
	_ "nebula.dev/nebula/core/migrate/translate/dsl"
	_ "nebula.dev/nebula/core/migrate/translate/promql"
	_ "nebula.dev/nebula/core/migrate/translate/spl"
)
