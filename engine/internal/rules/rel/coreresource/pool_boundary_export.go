package coreresource

// PoolTransactionBoundary is read by the pg-transaction-on-pool site fix: "begin", "commit", "rollback", "ambiguous", or
// "" for none.
func PoolTransactionBoundary(text string) string { return poolTransactionBoundary(text) }
