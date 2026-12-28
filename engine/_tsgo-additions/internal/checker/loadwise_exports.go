package checker

// Exported names for the checker internals Loadwise rules call. scripts/go-engine/pin.mjs copies this file into the
// pinned typescript-go checkout, so every wrapper is type-checked against the pinned commit; a rename upstream fails
// the build here instead of at a go:linkname at run time. Add a wrapper only when no exported method does the job.

// LoadwiseGetAwaitedType is checker.getAwaitedType(type) of the TypeScript API.
func (c *Checker) LoadwiseGetAwaitedType(t *Type) *Type {
	return c.getAwaitedType(t)
}
