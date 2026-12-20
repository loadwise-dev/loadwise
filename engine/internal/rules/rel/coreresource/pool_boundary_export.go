package coreresource

// PoolTransactionBoundary is pg-integrity.ts poolTransactionBoundary, which the pg-transaction-on-pool site fix reads:
// "begin", "commit", "rollback", "ambiguous", or "" for undefined.
func PoolTransactionBoundary(text string) string { return poolTransactionBoundary(text) }
