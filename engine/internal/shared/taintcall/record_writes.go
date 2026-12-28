// Ordering rules for the field writes to a local record (`record.name = value`): which write a read
// can see, and how a write changes the field taint of the record.
package taintcall

import (
	"cmp"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// IsNullRecordCall reports `Object.create(null)`: a record with no fields until one is written. initializer is nil
// when undefined.
func IsNullRecordCall(initializer *ast.Node, typeChecker *checker.Checker) bool {
	if initializer == nil || !ast.IsCallExpression(initializer) || !ast.IsPropertyAccessExpression(tsx.Unreparse(initializer.Expression())) {
		return false
	}
	callee := tsx.Unreparse(initializer.Expression())
	arguments := tsx.Arguments(initializer)
	return callee.Name().Text() == "create" &&
		coresyntaxast.IsUnshadowedGlobal(callee.Expression(), "Object", typeChecker) &&
		len(arguments) == 1 &&
		securitybindings.StripExpression(arguments[0]).Kind == ast.KindNullKeyword
}

// EscapedBefore reports whether the variable escapes before use.
func EscapedBefore(declaration *ast.Node, scope *ast.Node, use *ast.Node, typeChecker *checker.Checker) bool {
	var escaped func(node *ast.Node) bool
	escaped = func(node *ast.Node) bool {
		if node.Pos() >= use.Pos() {
			return false
		}
		if ast.IsIdentifier(node) &&
			node != declaration.Name() &&
			node.Text() == use.Text() &&
			taintpath.DeclarationOf(node, typeChecker) == declaration {
			parent := tsx.Parent(node)
			if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && tsx.Unreparse(parent.Expression()) == node {
				return false
			}
			if ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == node {
				return false
			}
			return true
		}
		return tsx.ForEachChildUntil(node, escaped)
	}
	return escaped(scope)
}

// EnclosesWithoutCallback is true when block contains use with no function boundary between them: a later write in an
// enclosing block cannot reach a read in a nested block, but can reach one inside a callback.
func EnclosesWithoutCallback(block *ast.Node, use *ast.Node) bool {
	for node := tsx.Parent(use); node != nil; node = tsx.Parent(node) {
		if node == block {
			return true
		}
		if ast.IsFunctionLike(node) {
			return false
		}
	}
	return false
}

// LoopCarriedBeforeInitializer reports a hoisted `var` read before its initializer in a loop: it sees the previous
// iteration's write.
func LoopCarriedBeforeInitializer(declaration *ast.Node, assignment *ast.Node, use *ast.Node) bool {
	if declaration.Pos() < use.End() {
		return false
	}
	for node := tsx.Parent(use); node != nil && !ast.IsFunctionLike(node); node = tsx.Parent(node) {
		if ast.IsIterationStatement(node, false) && node.Pos() <= assignment.Pos() && assignment.End() <= node.End() {
			return true
		}
	}
	return false
}

// OverwrittenBeforeReadInLoop is true when an unconditional write to the same field runs earlier in the loop body than
// the read, so every iteration's read sees that write rather than the previous iteration's loop-carried one.
func OverwrittenBeforeReadInLoop(writes []taint.FieldWrite, carried taint.FieldWrite, declaration *ast.Node, use *ast.Node) bool {
	loop := tsx.FindAncestor(use, func(node *ast.Node) bool {
		return ast.IsIterationStatement(node, false) && node.Pos() <= carried.Assignment.Pos() && carried.Assignment.End() <= node.End()
	})
	for _, write := range writes {
		if write.Assignment != carried.Assignment &&
			len(write.Path) == len(carried.Path) &&
			samePath(write.Path, carried.Path) &&
			loop != nil &&
			loop.Pos() <= write.Assignment.Pos() &&
			write.Assignment.End() <= use.Pos() &&
			taint.AlwaysOverwrites(write.Assignment, declaration) &&
			EnclosesWithoutCallback(tsx.Parent(tsx.Parent(write.Assignment)), use) {
			return true
		}
	}
	return false
}

// samePath is `path.every((name, index) => name !== undefined && name === other[index])`.
func samePath(path []*string, other []*string) bool {
	for index, name := range path {
		if name == nil || other[index] == nil || *name != *other[index] {
			return false
		}
	}
	return true
}

// UpdateField writes value at path of previous. Each path entry is nil when undefined; previous and value are nil when
// undefined.
func UpdateField(previous *model.TaintResult, path []*string, value *model.TaintResult, replace bool) *model.TaintResult {
	if len(path) == 0 || path[0] == nil {
		if value != nil {
			return taintpath.PartOf(value, false)
		}
		return previous
	}
	name := *path[0]
	remaining := path[1:]
	var unknownObjectField *model.TaintResult
	if previous != nil {
		if previous.ObjectFields != nil {
			unknownObjectField = previous.UnknownObjectField
		} else {
			unknownObjectField = previous
		}
	}
	var existing *model.TaintResult
	if previous != nil && previous.ObjectFields != nil {
		existing, _ = previous.ObjectFields.Get(name)
	}
	if existing == nil && !(previous != nil && previous.CleanObjectFields != nil && previous.CleanObjectFields.Has(name)) {
		existing = unknownObjectField
	}
	updated := value
	if len(remaining) > 0 {
		updated = UpdateField(existing, remaining, value, replace)
	}
	base := previous
	if base == nil && updated != nil {
		base = taintpath.PartOf(updated, false)
	}
	if base == nil {
		return nil
	}
	fields := jskit.NewMap[string, *model.TaintResult]()
	if previous != nil && previous.ObjectFields != nil {
		previous.ObjectFields.Each(func(fieldName string, field *model.TaintResult) { fields.Set(fieldName, field) })
	}
	clean := jskit.NewSet[string]()
	if previous != nil && previous.CleanObjectFields != nil {
		for _, cleanName := range previous.CleanObjectFields.Values() {
			clean.Add(cleanName)
		}
	}
	if updated != nil {
		if replace {
			fields.Set(name, updated)
		} else {
			fields.Set(name, taintpath.EitherField(existing, updated))
		}
		clean.Delete(name)
	} else if replace {
		fields.Delete(name)
		clean.Add(name)
	}
	objectSteps := len(base.Steps)
	if previous != nil && previous.ObjectSteps != nil {
		objectSteps = *previous.ObjectSteps
	}
	result := *base
	result.ObjectFields = fields
	result.CleanObjectFields = clean
	result.UnknownObjectField = unknownObjectField
	result.ObjectSteps = &objectSteps
	return &result
}

// propertyKey is the static name of a property name, or false.
func propertyKey(name *ast.Node) (string, bool) {
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) || ast.IsNumericLiteral(name) {
		return name.Text(), true
	}
	return "", false
}

// ObjectLiteralResult taints the object as a whole (for sinks that take it), and each named field keeps its own
// taint, so
// `{ filename: tainted, sourcePath }` read back as `.sourcePath` is clean. A tainted spread or
// computed key taints every field.
func ObjectLiteralResult(expression *ast.Node, next func(node *ast.Node) *model.TaintResult) *model.TaintResult {
	fields := jskit.NewMap[string, *model.TaintResult]()
	var whole *model.TaintResult
	var unknownField *model.TaintResult
	clean := jskit.NewSet[string]()
	for _, property := range expression.Properties() {
		if ast.IsSpreadAssignment(property) {
			spread := taintpath.PartOf(next(property.Expression()), true)
			if spread == nil {
				continue
			}
			if spread.ObjectFields == nil || spread.UnknownObjectField != nil {
				fields = jskit.NewMap[string, *model.TaintResult]()
				clean = jskit.NewSet[string]()
				unknownField = cmp.Or(spread.UnknownObjectField, spread)
			}
			if whole == nil {
				unspread := *spread
				unspread.ObjectFields = nil
				whole = &unspread
			}
			if spread.CleanObjectFields != nil {
				markClean(fields, clean, spread.CleanObjectFields.Values())
			}
			if spread.ObjectFields != nil {
				spread.ObjectFields.Each(func(name string, field *model.TaintResult) {
					fields.Set(name, field)
					clean.Delete(name)
				})
			}
			continue
		}
		var value *ast.Node
		if ast.IsPropertyAssignment(property) {
			value = property.Initializer()
		} else if ast.IsShorthandPropertyAssignment(property) {
			value = property.Name()
		}
		var result *model.TaintResult
		if value != nil {
			result = taintpath.PartOf(next(value), true)
		}
		name, hasName := propertyKey(property.Name())
		if result == nil {
			// A clean later property overrides the same field of an earlier spread. A getter or method
			// is not modelled, so the spread's taint for that field stays.
			if value != nil && hasName {
				fields.Delete(name)
				clean.Add(name)
			}
			continue
		}
		if whole == nil {
			whole = taintpath.PartOf(result, false)
		}
		if !hasName {
			return whole
		}
		fields.Set(name, result)
		clean.Delete(name)
	}
	if whole == nil {
		return nil
	}
	objectSteps := len(whole.Steps)
	literal := *whole
	literal.ObjectFields = fields
	literal.UnknownObjectField = unknownField
	literal.CleanObjectFields = clean
	literal.ObjectSteps = &objectSteps
	return &literal
}

// markClean drops the taint of the fields a later spread leaves clean.
func markClean(fields *jskit.Map[string, *model.TaintResult], clean *jskit.Set[string], names []string) {
	for _, name := range names {
		fields.Delete(name)
		clean.Add(name)
	}
}
