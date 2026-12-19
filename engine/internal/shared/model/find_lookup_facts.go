// Port of lib/performance/types/find-lookup-facts.ts.
package model

// FindLookupFacts is what the site fix for array-repeated-find needs to index `receiver.find(...)` with a typed Map.
type FindLookupFacts struct {
	// KeyType is the Map key type covering every probe used with this array and key path, or `unknown`.
	KeyType string
	// InferKey: the stored key type already accepts every probe, so `new Map(entries)` can infer it.
	InferKey bool
	// NumericKey: a key can be NaN, so NaN keys must be filtered to match strict equality.
	NumericKey bool
	// Eager: every element is non-nullish and the key is a plain property, so building the index early cannot throw.
	Eager bool
}
