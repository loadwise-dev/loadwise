// Pino redacts paths on the child bindings using the effective settings of each possible logger.
package scopedrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/loggerconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// bindingKey is one `string | undefined` element of a BindingPath; defined is false for undefined (a key that is not known).
type bindingKey struct {
	name    string
	defined bool
}

// bindingPath is `BindingPath | undefined`: the zero value is undefined, which `path && [...path, key]` keeps.
type bindingPath struct {
	keys    []bindingKey
	defined bool
}

// mysql_object_placeholder.go has its own propertyValue. This one returns nil when there is no value.
func propertyValue(property *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if ast.IsPropertyAssignment(property) {
		return loggerconfig.OptionObject(property.Initializer(), typeChecker)
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return loggerconfig.OptionObject(property.Name(), typeChecker)
	}
	if ast.IsGetAccessorDeclaration(property) {
		value := coresyntaxast.DirectGetterValue(property)
		if value == nil {
			return nil
		}
		return loggerconfig.OptionObject(value, typeChecker)
	}
	return nil
}

func isReplacementLiteral(value *ast.Node) bool {
	return ast.IsStringLiteralLike(value) ||
		ast.IsNumericLiteral(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

// redactSpreadOptions is the `spreadOptions` object literal of isSafeCensor and redactPaths.
func redactSpreadOptions(typeChecker *checker.Checker) *coresyntaxast.EffectivePropertyOptions {
	return &coresyntaxast.EffectivePropertyOptions{
		GuardSpreadGetters: true,
		ResolveSpread:      func(expression *ast.Node) *ast.Node { return loggerconfig.OptionSpread(expression, typeChecker) },
		Checker:            typeChecker,
	}
}

func isSafeCensor(redact *ast.Node, typeChecker *checker.Checker) bool {
	spreadOptions := redactSpreadOptions(typeChecker)
	remove, removeUnknown := coresyntaxast.EffectiveProperty(redact, "remove", spreadOptions, 0)
	if remove != nil && !removeUnknown {
		if removed := propertyValue(remove, typeChecker); removed != nil && removed.Kind == ast.KindTrueKeyword {
			return true
		}
	}
	censor, censorUnknown := coresyntaxast.EffectiveProperty(redact, "censor", spreadOptions, 0)
	if censor == nil && !censorUnknown {
		return true
	}
	if censorUnknown {
		return false
	}
	value := propertyValue(censor, typeChecker)
	if value == nil {
		return false
	}
	if coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return true
	}
	if isReplacementLiteral(value) {
		return true
	}
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		var returned *ast.Node
		body := value.Body()
		if !ast.IsBlock(body) {
			returned = sharedmisc.UnwrapExpression(body)
		} else if statements := body.Statements(); len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
			returned = sharedmisc.UnwrapExpression(statements[0].Expression())
		}
		return returned != nil && (isReplacementLiteral(returned) || coresyntaxast.IsUnshadowedGlobal(returned, "undefined", typeChecker))
	}
	return false
}

// The `paths` of `redact: { paths, censor }`, or the redact value itself. nil is undefined.
func redactPaths(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	redact := loggerconfig.OptionObject(value, typeChecker)
	if redact == nil || !ast.IsObjectLiteralExpression(redact) {
		return redact
	}
	property, unknown := coresyntaxast.EffectiveProperty(redact, "paths", redactSpreadOptions(typeChecker), 0)
	if property == nil || unknown {
		return nil
	}
	return propertyValue(property, typeChecker)
}

// The sticky `y` patterns of pathSegments are matched with ExecInput and must start where the scan stands; jsre ignores
// the flag.
var pathPlainSegment = jsre.MustCompile(`(?:[$\w]+|\*)`, "y")
var pathBracketSegment = jsre.MustCompile(`\[(?:"([^"\\]*)"|'([^'\\]*)'|(\d+|\*))\]`, "y")

// bracketedSegment is the text of a `[...]` segment, from whichever way it was written.
func bracketedSegment(match *jsre.Match) string {
	for group := 1; group <= 3; group++ {
		if value, matched := match.Group(group); matched {
			return value
		}
	}
	return ""
}

// pathSegments: ok is false for undefined. Offsets are bytes; every character it tests is ASCII.
func pathSegments(text string) (segments []string, ok bool) {
	offset := 0
	// One prepared text for every segment: ExecFrom copies the whole path each time.
	input := jsre.NewInput(text)
	for offset < len(text) {
		if text[offset] == '[' {
			match := pathBracketSegment.ExecInput(input, offset)
			if match == nil || match.Index != offset {
				return nil, false
			}
			segments = append(segments, bracketedSegment(match))
			offset = match.End()
		} else {
			if offset != 0 && text[offset] != '.' {
				return nil, false
			}
			if offset != 0 {
				offset++
			}
			match := pathPlainSegment.ExecInput(input, offset)
			if match == nil || match.Index != offset {
				return nil, false
			}
			segments = append(segments, match.Groups[0])
			offset = match.End()
		}
	}
	if len(segments) == 0 {
		return nil, false
	}
	return segments, true
}

const maxPathResolutionDepth = 6

// A redacted property also hides its descendants. Wildcards match a segment at their own depth.
func pathMatches(text string, binding bindingPath) bool {
	segments, ok := pathSegments(text)
	if !ok {
		return false
	}
	if !binding.defined || len(binding.keys) == 0 {
		return len(segments) == 1 && segments[0] == "*"
	}
	return len(segments) <= len(binding.keys) &&
		everyIndexed(segments, func(segment string, index int) bool {
			return segment == "*" || (binding.keys[index].defined && segment == binding.keys[index].name)
		})
}

// everyIndexed is `items.every((item, index) => ...)`.
func everyIndexed[Item any](items []Item, test func(item Item, index int) bool) bool {
	for index, item := range items {
		if !test(item, index) {
			return false
		}
	}
	return true
}

func redactionPathValue(element *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(element)
	for depth := 0; depth < maxPathResolutionDepth && ast.IsIdentifier(value); depth++ {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		if initializer == nil {
			break
		}
		value = initializer
	}
	return value
}

func arrayCoversPath(paths *ast.Node, binding bindingPath, typeChecker *checker.Checker, depth int) bool {
	return someOf(paths.Elements(), func(element *ast.Node) bool {
		if ast.IsSpreadElement(element) {
			spread := loggerconfig.OptionObject(element.Expression(), typeChecker)
			if spread == nil || !ast.IsArrayLiteralExpression(spread) || depth >= maxPathResolutionDepth {
				return true
			}
			return arrayCoversPath(spread, binding, typeChecker, depth+1)
		}
		path := redactionPathValue(element, typeChecker)
		return !ast.IsStringLiteralLike(path) || pathMatches(path.Text(), binding)
	})
}

func coversPath(value *ast.Node, binding bindingPath, typeChecker *checker.Checker) bool {
	redact := loggerconfig.OptionObject(value, typeChecker)
	if redact != nil && ast.IsObjectLiteralExpression(redact) && !isSafeCensor(redact, typeChecker) {
		return false
	}
	paths := redactPaths(value, typeChecker)
	return paths == nil || !ast.IsArrayLiteralExpression(paths) || arrayCoversPath(paths, binding, typeChecker, 0)
}

// redactionCovers is the `export { redactionCovers }` of the file.
func redactionCovers(call *ast.Node, path bindingPath, typeChecker *checker.Checker) bool {
	values := loggerconfig.LoggerOptionValues(call, "redact", typeChecker)
	// A known unredacted branch is enough to retain the finding, even if another branch is opaque.
	return len(values) > 0 &&
		everyOf(values, func(value loggerconfig.OptionValue) bool {
			return value.Unknown || (value.Expression != nil && coversPath(value.Expression, path, typeChecker))
		})
}
