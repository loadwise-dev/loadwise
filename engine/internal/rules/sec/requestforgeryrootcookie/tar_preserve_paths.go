// Port of lib/security/request-forgery/tar-preserve-paths.ts.
//
// zip-slip-extraction for node-tar: it strips `..` and absolute paths from entry names unless the
// extraction turns that off with `preservePaths: true` (alias `P`), so the option is the hole.
package requestforgeryrootcookie

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// ruleId of tar-preserve-paths.ts.
const tarRuleId = "zip-slip-extraction"

// message of tar-preserve-paths.ts.
const tarMessage = "This tar extraction sets `preservePaths: true`, so entry names keep `..` and absolute paths and a crafted archive can write outside the destination. Remove the option unless the archive is trusted."
const literalArchiveReason = "The archive is a fixed path in the project, which is usually a trusted archive built on purpose; this matters only if that file can be replaced."

var extractFunctions = map[string]bool{"x": true, "extract": true, "extractSync": true}
var unpackClasses = map[string]bool{"Unpack": true, "UnpackSync": true}
var fileKeys = map[string]bool{"file": true, "f": true}

// staticKey is the key text of a property name; ok is false where the TypeScript returns undefined.
func staticKey(name *ast.Node) (key string, ok bool) {
	if ast.IsIdentifier(name) || name.Kind == ast.KindStringLiteral {
		return name.Text(), true
	}
	if !ast.IsComputedPropertyName(name) {
		return "", false
	}
	computed := strip(name.Expression())
	if ast.IsStringLiteralLike(computed) {
		return computed.Text(), true
	}
	return "", false
}

// setsUnknownKeys: a spread or a computed key that is not a literal may set any option.
func setsUnknownKeys(property *ast.Node) bool {
	if ast.IsSpreadAssignment(property) {
		return true
	}
	name := property.Name()
	return name != nil &&
		ast.IsComputedPropertyName(name) &&
		!ast.IsStringLiteralLike(strip(name.Expression())) &&
		strip(name.Expression()).Kind != ast.KindNumericLiteral
}

// propertySetting is the value JavaScript keeps for a key (its last assignment, unknown after a later spread or
// non-literal key) and the position where the key is first defined, -1 when it is not. The value is nil when
// undefined.
func propertySetting(options *ast.Node, keys map[string]bool) (value *ast.Node, first int) {
	first = -1
	for index, property := range options.Properties() {
		if setsUnknownKeys(property) {
			value = nil
			continue
		}
		name := property.Name()
		if name == nil {
			continue
		}
		key, _ := staticKey(name)
		if !keys[key] {
			continue
		}
		if first < 0 {
			first = index
		}
		switch {
		case ast.IsPropertyAssignment(property):
			value = strip(property.Initializer())
		case ast.IsShorthandPropertyAssignment(property):
			value = property.Name()
		default:
			value = nil
		}
	}
	return value, first
}

func propertyValue(options *ast.Node, keys map[string]bool) *ast.Node {
	value, _ := propertySetting(options, keys)
	return value
}

func isTrue(value *ast.Node, typeChecker *checker.Checker) bool {
	seen := map[*ast.Node]bool{}
	for value != nil && ast.IsIdentifier(value) {
		if seen[value] {
			return false
		}
		seen[value] = true
		value = sharedmisc.ConstInitializer(value, typeChecker)
	}
	return value != nil && value.Kind == ast.KindTrueKeyword
}

var preservePathsKey = map[string]bool{"preservePaths": true}
var shortPreservePathsKey = map[string]bool{"P": true}

// preservesPaths: the Unpack classes read `preservePaths` only; the command functions (`aliased`) also take `P`.
// With both keys set, tar 7 copies the options in key order, so the key defined later wins, and tar
// 8.1 uses `preservePaths`. Report only when both versions keep paths: `preservePaths: true`, and
// `P: true` too unless `preservePaths` is provably defined after it.
func preservesPaths(options *ast.Node, aliased bool, typeChecker *checker.Checker) bool {
	longValue, longFirst := propertySetting(options, preservePathsKey)
	if !aliased {
		return isTrue(longValue, typeChecker)
	}
	shortValue, shortFirst := propertySetting(options, shortPreservePathsKey)
	if longFirst < 0 || shortFirst < 0 {
		if longFirst < 0 {
			return isTrue(shortValue, typeChecker)
		}
		return isTrue(longValue, typeChecker)
	}
	if !isTrue(longValue, typeChecker) {
		return false
	}
	known := true
	for _, property := range options.Properties()[:min(longFirst, shortFirst)] {
		if setsUnknownKeys(property) {
			known = false
			break
		}
	}
	return isTrue(shortValue, typeChecker) || (known && longFirst > shortFirst)
}

func checkTarOptions(node *ast.Node, names map[string]bool, aliased bool, context *model.SecurityRuleContext) {
	var options *ast.Node
	if first := argumentAt(node, 0); first != nil {
		options = sharedmisc.SingleUseConstValue(first, context.Checker, jskit.NewSet[*ast.Node]())
	}
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return
	}
	if !preservesPaths(options, aliased, context.Checker) {
		return
	}
	library := context.LibraryCall(node)
	name, hasName := libraryMember(library)
	if !libraryModuleIs(library, "tar") || !hasName || !names[name] {
		return
	}
	archive := propertyValue(options, fileKeys)
	isLiteralArchive := archive != nil && ast.IsStringLiteralLike(archive)
	reason := ""
	if isLiteralArchive {
		reason = literalArchiveReason
	}
	context.Report(node, tarRuleId, tarMessage, reason, nil)
}

// CheckTarExtract is checkTarExtract of tar-preserve-paths.ts.
func CheckTarExtract(call *ast.Node, context *model.SecurityRuleContext) {
	checkTarOptions(call, extractFunctions, true, context)
}

// CheckTarUnpack is checkTarUnpack of tar-preserve-paths.ts.
func CheckTarUnpack(expression *ast.Node, context *model.SecurityRuleContext) {
	checkTarOptions(expression, unpackClasses, false, context)
}
