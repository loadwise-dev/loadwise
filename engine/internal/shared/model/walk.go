// Port of lib/maintainability/types/walk.ts.
package model

// WalkStep is what a controlled walk does after a visit: leave out the node's children, or end the walk. The empty
// value is undefined in TypeScript (carry on).
type WalkStep string

const (
	WalkStepContinue     WalkStep = ""
	WalkStepSkipChildren WalkStep = "skip-children"
	WalkStepStop         WalkStep = "stop"
)
