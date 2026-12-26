package httpapi

import "context"

// RequestID returns the id of the HTTP request being served (also sent back in error bodies), or "".
// Modules use it to tie audit records to the request that caused them.
func RequestID(ctx context.Context) string { return requestID(ctx) }
