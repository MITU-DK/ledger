package projection

import (
	"context"
	"ledger/domain"
	"time"
)

// StateLoader is the contract for loading an account's projected state.
// Both the basic Loader and the optimized SnapshotLoader implement this interface.
// This allows the command handlers and HTTP API to seamlessly switch between
// the two implementations without changing their own code.
type StateLoader interface {
	// Load returns the current AccountState.
	Load(ctx context.Context, accountID domain.AccountID) (AccountState, error)
	
	// LoadAsOf returns the AccountState as of a specific historical timestamp.
	LoadAsOf(ctx context.Context, accountID domain.AccountID, asOf time.Time) (AccountState, error)
	
	// Invalidate clears the cache for an account after a successful write.
	Invalidate(accountID domain.AccountID)
}
