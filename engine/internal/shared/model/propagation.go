// Port of lib/security/types/propagation.ts.
package model

// PropagationSource says which argument of a taint-carrying call the result copies: 'keep' and 'keep-any' also keep the
// `whole` flag.
type PropagationSource string

const (
	PropagationSourceReceiver PropagationSource = "receiver"
	PropagationSourceFirst    PropagationSource = "first"
	PropagationSourceAny      PropagationSource = "any"
	PropagationSourceKeep     PropagationSource = "keep"
	PropagationSourceKeepAny  PropagationSource = "keep-any"
)

// ArgumentSources is `'all' | number`: All, or the argument position Index.
type ArgumentSources struct {
	All   bool
	Index int
}

// Propagation is how a call carries taint from an input to its result.
type Propagation struct {
	From PropagationSource
	// Name is nil when undefined.
	Name *string
	// StringResult is nil when undefined; receiver methods only: whether the receiver may be a string.
	StringResult *bool
	// ArgumentSources is set for built-in receiver methods only: argument positions copied into the output.
	ArgumentSources *ArgumentSources
}
