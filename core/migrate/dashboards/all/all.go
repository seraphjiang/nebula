// Package all registers every built in dashboard importer and translator.
package all

import (
	_ "nebula.dev/nebula/core/migrate/dashboards/grafana"
	_ "nebula.dev/nebula/core/migrate/dashboards/osd"
	_ "nebula.dev/nebula/core/migrate/dashboards/splunk"
	_ "nebula.dev/nebula/core/migrate/translate/all"
)
