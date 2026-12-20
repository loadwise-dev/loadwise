// Port of lib/reliability/switch-fallthrough.ts.

package corejsonworking

import (
	"math"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// CaseValueKind tells which member of the TS union `string | number | undefined` a CaseValue holds.
type CaseValueKind int

const (
	CaseValueUndefined CaseValueKind = iota
	CaseValueString
	CaseValueNumber
)

// The value of a literal `case` label; the zero value is `undefined` for `default` and anything computed. Comparable,
// so it can sit in a jskit.Set.
type CaseValue struct {
	Kind   CaseValueKind
	String string
	Number float64
}

// Whether a value takes the true side of a condition, when that can be decided (nil: undefined).
type CaseGuard func(value CaseValue) *bool

// A switched binding. Its value inside a `case` is its label only while nothing reassigns it.
type Subject struct {
	Symbol *ast.Symbol
	// Declaration is nil when undefined.
	Declaration *ast.Node
	IsStable    bool
	Checker     *checker.Checker
}

// What runs on from one `case` into the next: the values that entered, and for each fact which of them carry it.
type Fallthrough struct {
	Values  *jskit.Set[CaseValue]
	Holders *jskit.Map[any, *jskit.Set[CaseValue]]
}

// For each fact a `case` writes, the sets of values that were on the paths writing it.
type CaseWrites = *jskit.Map[any, *jskit.Set[*jskit.Set[CaseValue]]]

func LiteralValue(expression *ast.Node) CaseValue {
	node := unwrapped(expression)
	if ast.IsStringLiteralLike(node) {
		return CaseValue{Kind: CaseValueString, String: node.Text()}
	}
	if ast.IsNumericLiteral(node) {
		return CaseValue{Kind: CaseValueNumber, Number: numberOfText(node.Text())}
	}
	if ast.IsPrefixUnaryExpression(node) && node.AsPrefixUnaryExpression().Operator == ast.KindMinusToken {
		operand := LiteralValue(tsx.Unreparse(node.AsPrefixUnaryExpression().Operand))
		if operand.Kind == CaseValueNumber {
			return CaseValue{Kind: CaseValueNumber, Number: -operand.Number}
		}
	}
	return CaseValue{}
}

// numberOfText is Number(text); NaN where the text is not a number.
func numberOfText(text string) float64 {
	number, ok := jskit.ToNumber(text)
	if !ok {
		return math.NaN()
	}
	return number
}

// An imported `const` is a live view of a binding that nothing can write.
func isImportedConst(symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if symbol.Flags&ast.SymbolFlagsAlias == 0 {
		return false
	}
	aliased := typeChecker.GetAliasedSymbol(symbol)
	if aliased == nil || aliased.ValueDeclaration == nil || !ast.IsVariableDeclaration(aliased.ValueDeclaration) {
		return false
	}
	return isConstList(aliased.ValueDeclaration.Parent)
}

// SwitchSubject returns nil for undefined; caseBlock is a CaseBlock.
func SwitchSubject(caseBlock *ast.Node, typeChecker *checker.Checker) *Subject {
	expression := unwrapped(expressionOf(tsx.Parent(caseBlock)))
	if !ast.IsIdentifier(expression) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol == nil {
		return nil
	}
	isStable := isStableBinding(expression, typeChecker) || isImportedConst(symbol, typeChecker)
	return &Subject{Symbol: symbol, Declaration: firstDeclaration(symbol), Checker: typeChecker, IsStable: isStable}
}

// Whether every pass of `loop` takes the `switch` the same way: it compares one value, never written and declared outside
// the loop, with literals only. ChoosesAlikeOnEveryPass: subject may be nil.
func ChoosesAlikeOnEveryPass(caseBlock *ast.Node, subject *Subject, loop *ast.Node) bool {
	if subject == nil || !subject.IsStable || subject.Declaration == nil {
		return false
	}
	// A binding declared inside the loop is a new one on each pass.
	if coreresource.Within(subject.Declaration, loop) {
		return false
	}
	for _, clause := range caseBlock.AsCaseBlock().Clauses.Nodes {
		if !ast.IsDefaultClause(clause) && LiteralValue(tsx.Unreparse(clause.Expression())).Kind == CaseValueUndefined {
			return false
		}
	}
	return true
}

func isSubject(node *ast.Node, subject *Subject) bool {
	return ast.IsIdentifier(node) && subject.Checker.GetSymbolAtLocation(node) == subject.Symbol
}

func readsSubject(condition *ast.Node, subject *Subject) bool {
	isRead := false
	relmisc.WalkNodes(condition, func(node *ast.Node) bool {
		isRead = isRead || isSubject(node, subject)
		return false
	}, nil)
	return isRead
}

// What `condition` says for each value of the subject. Only a comparison with a literal of the same type is decided;
// anything else is unknown. The condition is read once, however many values enter it.
func decisionOf(condition *ast.Node, subject *Subject) CaseGuard {
	unknown := func(CaseValue) *bool { return nil }
	node := unwrapped(condition)
	if !subject.IsStable || !ast.IsBinaryExpression(node) {
		return unknown
	}
	operands := [2]*ast.Node{
		unwrapped(tsx.Unreparse(node.AsBinaryExpression().Left)),
		unwrapped(tsx.Unreparse(node.AsBinaryExpression().Right)),
	}
	isSubjectOperand := [2]bool{isSubject(operands[0], subject), isSubject(operands[1], subject)}
	if !isSubjectOperand[0] && !isSubjectOperand[1] {
		return unknown
	}
	literals := [2]CaseValue{LiteralValue(operands[0]), LiteralValue(operands[1])}
	operator := node.AsBinaryExpression().OperatorToken.Kind
	return func(value CaseValue) *bool {
		sides := literals
		for side := range sides {
			if isSubjectOperand[side] {
				sides[side] = value
			}
		}
		left, right := sides[0], sides[1]
		if left.Kind == CaseValueUndefined || right.Kind == CaseValueUndefined || left.Kind != right.Kind {
			return nil
		}
		return compare(operator, left, right)
	}
}

// compare orders strings by UTF-16 code unit, as JavaScript does; the caller passes two values of the same kind.
func compare(operator ast.Kind, left CaseValue, right CaseValue) *bool {
	var order int
	if left.Kind == CaseValueString {
		order = compareUTF16(left.String, right.String)
	} else if left.Number < right.Number {
		order = -1
	} else if left.Number > right.Number {
		order = 1
	}
	isUnordered := left.Kind == CaseValueNumber && (math.IsNaN(left.Number) || math.IsNaN(right.Number))
	var result bool
	switch operator {
	case ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken:
		result = !isUnordered && order == 0
	case ast.KindExclamationEqualsToken, ast.KindExclamationEqualsEqualsToken:
		result = isUnordered || order != 0
	case ast.KindLessThanToken:
		result = !isUnordered && order < 0
	case ast.KindLessThanEqualsToken:
		result = !isUnordered && order <= 0
	case ast.KindGreaterThanToken:
		result = !isUnordered && order > 0
	case ast.KindGreaterThanEqualsToken:
		result = !isUnordered && order >= 0
	default:
		// Any other operator leaves the comparison unknown.
		return nil
	}
	return &result
}

func compareUTF16(left string, right string) int {
	leftUnits := utf16.Encode([]rune(left))
	rightUnits := utf16.Encode([]rune(right))
	for index := 0; index < len(leftUnits) && index < len(rightUnits); index++ {
		if leftUnits[index] != rightUnits[index] {
			if leftUnits[index] < rightUnits[index] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(leftUnits) < len(rightUnits):
		return -1
	case len(leftUnits) > len(rightUnits):
		return 1
	}
	return 0
}

// CaseGuardOf returns nil for undefined; subject may be nil. What a condition that reads the switched binding says
// for each value; nil for any other condition.
func CaseGuardOf(condition *ast.Node, subject *Subject) CaseGuard {
	if subject != nil && readsSubject(condition, subject) {
		return decisionOf(condition, subject)
	}
	return nil
}

// The same set is returned when no value is dropped, so that unchanged paths keep sharing it.
func keepValues(values *jskit.Set[CaseValue], isKept func(value CaseValue) bool) *jskit.Set[CaseValue] {
	kept := []CaseValue{}
	for _, value := range values.Values() {
		if isKept(value) {
			kept = append(kept, value)
		}
	}
	if len(kept) == values.Len() {
		return values
	}
	return jskit.NewSet(kept...)
}

// The values that may take the `outcome` side of a condition.
func ValuesInArm(guard CaseGuard, values *jskit.Set[CaseValue], outcome bool) *jskit.Set[CaseValue] {
	return keepValues(values, func(value CaseValue) bool {
		verdict := guard(value)
		return verdict == nil || *verdict == outcome
	})
}

// The values shown to take it, which is what gets past a condition whose other side jumps away.
func ValuesProvenFor(guard CaseGuard, values *jskit.Set[CaseValue], outcome bool) *jskit.Set[CaseValue] {
	return keepValues(values, func(value CaseValue) bool {
		verdict := guard(value)
		return verdict != nil && *verdict == outcome
	})
}

func NoFallthrough() *Fallthrough {
	return &Fallthrough{Values: jskit.NewSet[CaseValue](), Holders: jskit.NewMap[any, *jskit.Set[CaseValue]]()}
}

// A value matching this label starts here, holding what had happened by the time it matched.
func EnterClause(previous *Fallthrough, label CaseValue, held *jskit.Set[any]) {
	previous.Values.Add(label)
	for _, fact := range held.Values() {
		if holding, found := previous.Holders.Get(fact); found {
			holding.Add(label)
		} else {
			previous.Holders.Set(fact, jskit.NewSet(label))
		}
	}
}

func removeStopped(holding *jskit.Set[CaseValue], surviving *jskit.Set[CaseValue]) {
	for _, value := range holding.Values() {
		if !surviving.Has(value) {
			holding.Delete(value)
		}
	}
}

// `facts` and `surviving` are what the path off the end of the clause holds. A fact its statements wrote is held only
// by the values that could reach a write, besides those that already had it.
func LeaveClause(previous *Fallthrough, facts *jskit.Set[any], surviving *jskit.Set[CaseValue], written CaseWrites) *Fallthrough {
	isNarrowed := surviving != previous.Values
	next := &Fallthrough{Values: previous.Values, Holders: jskit.NewMap[any, *jskit.Set[CaseValue]]()}
	if isNarrowed {
		next.Values = jskit.NewSet(surviving.Values()...)
	}
	for _, fact := range facts.Values() {
		writes, hasWrites := written.Get(fact)
		holding, found := previous.Holders.Get(fact)
		if !found {
			if hasWrites {
				holding = jskit.NewSet[CaseValue]()
			} else {
				holding = jskit.NewSet(previous.Values.Values()...)
			}
		}
		if hasWrites {
			for _, reaching := range writes.Values() {
				for _, value := range reaching.Values() {
					holding.Add(value)
				}
			}
		}
		if isNarrowed {
			removeStopped(holding, next.Values)
		}
		if holding.Len() > 0 {
			next.Holders.Set(fact, holding)
		}
	}
	return next
}
