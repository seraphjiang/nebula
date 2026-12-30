package tenant

import "context"

type successorKey struct{}

// WithSuccessor names the administrator who takes over content a removed person owned that other people use (shared dashboards and the like).
// Only server code that removes a person sets it (auth.Service.RemoveUser); the erasure hooks read it with SuccessorFrom.
func WithSuccessor(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, successorKey{}, userID)
}

// SuccessorFrom is the administrator named by WithSuccessor ("" when none: a hook must then not hand anything over and must refuse).
func SuccessorFrom(ctx context.Context) string { s, _ := ctx.Value(successorKey{}).(string); return s }

type addressesKey struct{}

// WithAddresses carries the addresses the server knows for a person who is being removed (the sign-in name when it is an address). Only
// auth.Service.DeleteUser sets it; the erasure hooks of modules that keep typed addresses (notify) read it with AddressesFrom (R149-01).
func WithAddresses(ctx context.Context, addrs []string) context.Context {
	return context.WithValue(ctx, addressesKey{}, addrs)
}

// AddressesFrom is the list set by WithAddresses (nil when none).
func AddressesFrom(ctx context.Context) []string {
	a, _ := ctx.Value(addressesKey{}).([]string)
	return a
}
