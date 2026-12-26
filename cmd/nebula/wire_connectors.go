package main

// Connector packages register themselves with connector.Register in init(); a blank import links them into the binary.
import (
	_ "nebula.dev/nebula/core/server/connector/clickhouse"
	_ "nebula.dev/nebula/core/server/connector/cloudwatch"
	_ "nebula.dev/nebula/core/server/connector/datadog"
	_ "nebula.dev/nebula/core/server/connector/opensearch"
	_ "nebula.dev/nebula/core/server/connector/prometheus"
	_ "nebula.dev/nebula/core/server/connector/s3"
)
