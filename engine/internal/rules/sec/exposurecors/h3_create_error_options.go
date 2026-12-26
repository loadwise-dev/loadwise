// The effective data and status of an h3 createError options object literal: spreads are replayed
// entry by entry, and the last writable definition of each key wins.
package exposurecors

import (
	"iter"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// h3 serializes data only; cause stays on the server.
const (
	h3DataProperty       = "data"
	h3ServerOnlyProperty = "cause"
	h3StatusCode         = "statusCode"
	h3Status             = "status"
	maxPayloadDepth      = 6
)

// Reading a local const, a primitive literal, or a direct inline object/array cannot invoke other
// accessors before the copy.
func isReadableSpreadProperty(property *ast.Node, typeChecker *checker.Checker) bool {
	if property.Kind != ast.KindGetAccessor || coresyntaxast.IsPrimitiveGetter(property) {
		return true
	}
	value := unwrap(coresyntaxast.DirectGetterValue(property))
	if value == nil {
		return false
	}
	if ast.IsIdentifier(value) {
		return sharedmisc.ConstInitializer(value, typeChecker) != nil
	}
	if ast.IsObjectLiteralExpression(value) {
		for _, entry := range value.Properties() {
			if !isReadableSpreadProperty(entry, typeChecker) {
				return false
			}
		}
		return true
	}
	return ast.IsArrayLiteralExpression(value)
}

type createErrorProperty struct {
	property *ast.Node
	// Object spread copies own enumerable values through the source accessors into writable data
	// properties, so a spread getter is a data write rather than an accessor on the options object.
	fromSpread bool
}

// The spread's source object literal when every entry is safe to read, so the copy can be replayed entry by entry.
func readableSpread(property *ast.Node, context *model.SecurityRuleContext, depth int) *ast.Node {
	if !ast.IsSpreadAssignment(property) || depth >= maxPayloadDepth {
		return nil
	}
	spread := maintanalysis.StableConstValue(tsx.Unreparse(property.Expression()), context.Checker, nil)
	if spread == nil || !ast.IsObjectLiteralExpression(spread) {
		return nil
	}
	for _, entry := range spread.Properties() {
		if !isReadableSpreadProperty(entry, context.Checker) {
			return nil
		}
	}
	return spread
}

func createErrorProperties(options *ast.Node, context *model.SecurityRuleContext, depth int, visited map[*ast.Node]bool) iter.Seq[createErrorProperty] {
	return func(yield func(createErrorProperty) bool) {
		if visited[options] {
			return
		}
		visited[options] = true
		defer delete(visited, options)
		for _, property := range slices.Backward(options.Properties()) {
			spread := readableSpread(property, context, depth)
			if spread == nil {
				if !yield(createErrorProperty{property: property}) {
					return
				}
				continue
			}
			for inner := range createErrorProperties(spread, context, depth+1, visited) {
				if !yield(createErrorProperty{property: inner.property, fromSpread: true}) {
					return
				}
			}
		}
	}
}

func optionValue(property *ast.Node) *ast.Node {
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	return tsx.Unreparse(coresyntaxast.DirectGetterValue(property))
}

func h3OptionsCanOverwrite(property *ast.Node, knownKey bool) bool {
	return ast.IsSpreadAssignment(property) || (!knownKey && property.Name() != nil && ast.IsComputedPropertyName(property.Name()))
}

// A spread and a computed key write data properties, both of which stay writable, so neither can make
// a later options.data assignment a no-op. Only a direct accessor under an unresolved computed key could
// be a getter/setter that no assignment can replace. A spread copies the accessor's value into a writable
// data property whatever the source key syntax was.
func h3OptionsCanHideDataAccessor(property *ast.Node, knownKey, fromSpread bool) bool {
	if fromSpread || knownKey || property.Name() == nil || !ast.IsComputedPropertyName(property.Name()) {
		return false
	}
	return property.Kind == ast.KindGetAccessor || property.Kind == ast.KindSetAccessor
}

type inspectedDataState struct {
	data             *ast.Node
	dataWritable     *bool
	dataAccessorOnly bool
}

func inspectDataProperty(property *ast.Node, writtenKeys map[string]bool, state *inspectedDataState, fromSpread bool) {
	if fromSpread {
		// The spread copies the source value (the getter result, or undefined for a bare setter) into a
		// writable data property of the options object.
		writtenKeys[h3DataProperty] = true
		if state.dataWritable == nil {
			state.dataWritable = new(true)
		}
		if !state.dataAccessorOnly {
			state.data = optionValue(property)
		}
		return
	}
	if property.Kind == ast.KindSetAccessor {
		if state.dataWritable == nil {
			state.dataWritable = new(false)
		}
		state.dataAccessorOnly = true
		return
	}
	writtenKeys[h3DataProperty] = true
	if property.Kind == ast.KindGetAccessor {
		if state.dataWritable == nil {
			state.dataWritable = new(false)
		}
		state.data = optionValue(property)
		return
	}
	if ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property) {
		if state.dataAccessorOnly {
			return
		}
		if state.dataWritable == nil {
			state.dataWritable = new(true)
		}
		state.data = optionValue(property)
		return
	}
	if state.dataWritable == nil {
		state.dataWritable = new(false)
	}
}

type inspectedCreateErrorOptions struct {
	data         *ast.Node
	dataWritable bool
	// A present key with a nil value represents an unknown status.
	statuses       *jskit.Map[string, *ast.Node]
	keyedOptions   *jskit.Map[string, *ast.Node]
	unkeyedOptions []*ast.Node
}

// discardUnwrittenStatuses settles as unknown each status alias no later property has written: a property that can
// overwrite may set either one.
func discardUnwrittenStatuses(statuses *jskit.Map[string, *ast.Node], writtenKeys map[string]bool) {
	for _, name := range []string{h3StatusCode, h3Status} {
		if !writtenKeys[name] {
			statuses.Set(name, nil)
			writtenKeys[name] = true
		}
	}
}

func inspectCreateErrorOptions(options *ast.Node, context *model.SecurityRuleContext, helpers CreateErrorHelpers) inspectedCreateErrorOptions {
	writtenKeys := make(map[string]bool)
	statuses := jskit.NewMap[string, *ast.Node]()
	keyedOptions := jskit.NewMap[string, *ast.Node]()
	var unkeyedOptions []*ast.Node
	var dataState inspectedDataState
	for entry := range createErrorProperties(options, context, 0, make(map[*ast.Node]bool)) {
		property := entry.property
		key, knownKey := coresyntaxast.StaticPropertyName(property.Name(), context.Checker)
		// An unreadable spread or computed key can override either status alias, but cannot be proven
		// to overwrite an earlier data field. Only a direct computed accessor can leave data read-only.
		if h3OptionsCanOverwrite(property, knownKey) {
			if h3OptionsCanHideDataAccessor(property, knownKey, entry.fromSpread) && dataState.dataWritable == nil {
				dataState.dataWritable = new(false)
			}
			discardUnwrittenStatuses(statuses, writtenKeys)
		}
		if key == h3DataProperty && !writtenKeys[key] {
			inspectDataProperty(property, writtenKeys, &dataState, entry.fromSpread)
			continue
		}
		if knownKey {
			if writtenKeys[key] {
				continue
			}
			writtenKeys[key] = true
		}
		value := optionValue(property)
		if key == h3StatusCode || key == h3Status {
			var status *ast.Node
			if value != nil {
				status = helpers.LocalConst(value, context)
			}
			if status == nil || !coresyntaxast.StaticFalsy(status, context.Checker) {
				statuses.Set(key, status)
			}
		} else if key != h3ServerOnlyProperty && (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property) || property.Kind == ast.KindGetAccessor) && value != nil {
			if knownKey {
				keyedOptions.Set(key, value)
			} else {
				unkeyedOptions = append(unkeyedOptions, value)
			}
		}
	}
	return inspectedCreateErrorOptions{
		data:           dataState.data,
		dataWritable:   dataState.dataWritable == nil || *dataState.dataWritable,
		statuses:       statuses,
		keyedOptions:   keyedOptions,
		unkeyedOptions: unkeyedOptions,
	}
}
