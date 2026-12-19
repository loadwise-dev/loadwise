// Port of lib/reliability/react-state-paths.ts.

// The paths running code can take: what each one holds, and where a jump carries it.
package corejsonworking

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// What a path has changed so far, and which values of the running `switch` can be on it. Facts are symbols or
// marker objects (any).
type Path struct {
	Facts   *jskit.Set[any]
	Entries *jskit.Set[CaseValue]
	// Carry is nil when undefined.
	Carry []*ContinueCarry
}

// The original state values still bound at a `continue` and the stable guards that led to it.
type ContinueCarry struct {
	Facts  *jskit.Set[any]
	Guards *jskit.Map[any, bool]
}

type JumpKind string

const (
	JumpBreak    JumpKind = "break"
	JumpContinue JumpKind = "continue"
	JumpReturn   JumpKind = "return"
	JumpThrow    JumpKind = "throw"
)

// A `continue` of `Loop` taken for values that never get past `SwitchStatement`, which chooses alike on every pass.
type ConfinedContinue struct {
	Loop            *ast.Node
	SwitchStatement *ast.Node
	Values          *jskit.Set[CaseValue]
}

// ExitTarget is a *ast.Node, a *ConfinedContinue or nil: `return` and `throw` have no target statement. Used as a map key.
type ExitTarget = any

type Jump struct {
	Kind   JumpKind
	Target ExitTarget
}

// A `switch` being left: the values from outside it, and for each target the sets of its values that paths left with.
type SwitchBoundary struct {
	Statement          *ast.Node
	OuterEntries       *jskit.Set[CaseValue]
	ValuesLeaving      *jskit.Map[ExitTarget, *jskit.Set[*jskit.Set[CaseValue]]]
	LostPossibleValues bool
}

// The paths that have jumped and not yet arrived, joined for each place they are going.
type Exits struct {
	Break    *jskit.Map[ExitTarget, *Path]
	Continue *jskit.Map[ExitTarget, *Path]
	Return   *jskit.Map[ExitTarget, *Path]
	Throw    *jskit.Map[ExitTarget, *Path]
	// Boundary is nil when undefined.
	Boundary *SwitchBoundary
}

// jumpKinds lists the kinds in the order exitPaths and forwardExits visit them.
func jumpKinds() [4]JumpKind {
	return [4]JumpKind{JumpBreak, JumpContinue, JumpReturn, JumpThrow}
}

// exitsOfKind is `exits[kind]`.
func exitsOfKind(exits *Exits, kind JumpKind) *jskit.Map[ExitTarget, *Path] {
	switch kind {
	case JumpBreak:
		return exits.Break
	case JumpContinue:
		return exits.Continue
	case JumpReturn:
		return exits.Return
	}
	return exits.Throw
}

// exitTargetOf is a statement as an ExitTarget; a nil statement is the untyped nil, the key `return` and `throw` use.
func exitTargetOf(statement *ast.Node) ExitTarget {
	if statement == nil {
		return nil
	}
	return statement
}

// NoExits: boundary is optional in TS (nil).
func NoExits(boundary *SwitchBoundary) *Exits {
	return &Exits{
		Break:    jskit.NewMap[ExitTarget, *Path](),
		Continue: jskit.NewMap[ExitTarget, *Path](),
		Return:   jskit.NewMap[ExitTarget, *Path](),
		Throw:    jskit.NewMap[ExitTarget, *Path](),
		Boundary: boundary,
	}
}

// Sets of entry values are shared rather than copied while they agree, as a `switch` can accumulate many.
func JoinPaths(paths []*Path) *Path {
	facts := jskit.NewSet[any]()
	for _, path := range paths {
		for _, fact := range path.Facts.Values() {
			facts.Add(fact)
		}
	}
	distinctEntries := jskit.NewSet[*jskit.Set[CaseValue]]()
	for _, path := range paths {
		distinctEntries.Add(path.Entries)
	}
	if distinctEntries.Len() == 1 {
		return &Path{Facts: facts, Entries: distinctEntries.Values()[0]}
	}
	entries := jskit.NewSet[CaseValue]()
	for _, path := range paths {
		for _, value := range path.Entries.Values() {
			entries.Add(value)
		}
	}
	return &Path{Facts: facts, Entries: entries}
}

// The values of a `switch` mean nothing to a path that has left it, so it takes the ones from outside and its own set is
// only noted. Joining the paths of many cases then copies none of their values. A jump that stays inside keeps them.
func leaveBoundary(boundary *SwitchBoundary, target ExitTarget, path *Path) *Path {
	statement, outerEntries, valuesLeaving := boundary.Statement, boundary.OuterEntries, boundary.ValuesLeaving
	var destination *ast.Node
	switch typed := target.(type) {
	case *ConfinedContinue:
		destination = typed.Loop
	case *ast.Node:
		destination = typed
	}
	if destination != nil && !(destination.Pos() <= statement.Pos() && statement.End() <= destination.End()) {
		return path
	}
	if noted, found := valuesLeaving.Get(target); found {
		noted.Add(path.Entries)
	} else {
		valuesLeaving.Set(target, jskit.NewSet(path.Entries))
	}
	leaving := *path
	leaving.Entries = outerEntries
	return &leaving
}

func AddExit(exits *Exits, jump Jump, path *Path) {
	arriving := path
	if exits.Boundary != nil {
		arriving = leaveBoundary(exits.Boundary, jump.Target, path)
	}
	kindExits := exitsOfKind(exits, jump.Kind)
	waiting, found := kindExits.Get(jump.Target)
	if !found {
		kindExits.Set(jump.Target, arriving)
		return
	}
	joined := JoinPaths([]*Path{waiting, arriving})
	// Each explicit continue contributes one set of facts and guards, even when the exit facts can be joined.
	joined.Carry = waiting.Carry
	if joined.Carry == nil {
		joined.Carry = arriving.Carry
	}
	if waiting.Carry != nil && arriving.Carry != nil {
		waiting.Carry = append(waiting.Carry, arriving.Carry...)
		joined.Carry = waiting.Carry
	}
	kindExits.Set(jump.Target, joined)
}

// TakeExit returns nil for undefined.
func TakeExit(exits *Exits, jump Jump) *Path {
	kindExits := exitsOfKind(exits, jump.Kind)
	path, _ := kindExits.Get(jump.Target)
	kindExits.Delete(jump.Target)
	return path
}

func ExitPaths(exits *Exits) []*Path {
	paths := []*Path{}
	for _, kind := range jumpKinds() {
		paths = append(paths, exitsOfKind(exits, kind).Values()...)
	}
	return paths
}

func ForwardExits(from *Exits, to *Exits, carried func(path *Path) *Path) {
	for _, kind := range jumpKinds() {
		exitsOfKind(from, kind).Each(func(target ExitTarget, path *Path) {
			AddExit(to, Jump{Kind: kind, Target: target}, carried(path))
		})
	}
}

// JumpOf returns nil for undefined.
func JumpOf(node *ast.Node) *Jump {
	if ast.IsReturnStatement(node) {
		return &Jump{Kind: JumpReturn, Target: nil}
	}
	if ast.IsThrowStatement(node) {
		return &Jump{Kind: JumpThrow, Target: nil}
	}
	isBreak := ast.IsBreakStatement(node)
	if !isBreak && !ast.IsContinueStatement(node) {
		return nil
	}
	label, hasLabel := "", false
	if labelNode := node.Label(); labelNode != nil {
		label, hasLabel = labelNode.Text(), true
	}
	target := tsx.FindAncestor(tsx.Parent(node), func(ancestor *ast.Node) bool {
		if hasLabel {
			return ast.IsLabeledStatement(ancestor) && ancestor.Label().Text() == label
		}
		return coresyntaxast.IsLoopStatement(ancestor) || (isBreak && ast.IsSwitchStatement(ancestor))
	})
	// `continue label` starts the next pass of the loop that the label names.
	for !isBreak && target != nil && ast.IsLabeledStatement(target) {
		target = tsx.Unreparse(target.AsLabeledStatement().Statement)
	}
	kind := JumpContinue
	if isBreak {
		kind = JumpBreak
	}
	return &Jump{Kind: kind, Target: exitTargetOf(target)}
}

// MayRepeat: loop is an IterationStatement.
func MayRepeat(loop *ast.Node) bool {
	if ast.IsDoStatement(loop) {
		return unwrapped(loop.Expression()).Kind != ast.KindFalseKeyword
	}
	// A literal list with at most one element has no later pass.
	if !ast.IsForOfStatement(loop) {
		return true
	}
	list := unwrapped(loop.Expression())
	if !ast.IsArrayLiteralExpression(list) || len(list.Elements()) > 1 {
		return true
	}
	for _, element := range list.Elements() {
		if ast.IsSpreadElement(element) {
			return true
		}
	}
	return false
}

func ReplaceFacts(target *jskit.Set[any], next *jskit.Set[any]) {
	for _, member := range target.Values() {
		target.Delete(member)
	}
	for _, member := range next.Values() {
		target.Add(member)
	}
}
