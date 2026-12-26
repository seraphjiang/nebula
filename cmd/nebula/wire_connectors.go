package main

// Connector packages register themselves with connector.Register in init(); a blank import links them into the binary.
import (
	_ "nebula.dev/nebula/core/server/connector/cloudwatch"
	_ "nebula.dev/nebula/core/server/connector/datadog"
)
