// Port of lib/reliability/same-file-io.ts.
package coresignal

import (
	"math"
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreboundary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func samePath(left, right *ast.Node, scan *model.Scan) bool {
	names := map[string]bool{}
	for _, key := range coreboundary.PathKeys(left, scan, false, 0) {
		names[key] = true
	}
	if len(names) == 0 {
		return false
	}
	for _, key := range coreboundary.PathKeys(right, scan, false, 0) {
		if names[key] {
			return true
		}
	}
	return false
}

func nodeFsCall(expression *ast.Node, name string, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	call := value
	if value != nil && ast.IsIdentifier(value) {
		call = sharedmisc.ConstInitializer(value, typeChecker)
	}
	if call == nil || !ast.IsCallExpression(call) || slices.ContainsFunc(tsx.Arguments(call), ast.IsSpreadElement) {
		return nil
	}
	if value != nil && call != value && (call.End() > value.Pos() || coreboundary.ExecutedOwner(call) != coreboundary.ExecutedOwner(value)) {
		return nil
	}
	target := coreboundary.ExportOf(tsx.Unreparse(call.Expression()), typeChecker)
	if target != nil && target.Module == "fs" && target.Name == name {
		return call
	}
	return nil
}

func isLiteralWriteOption(property *ast.Node) bool {
	if !ast.IsPropertyAssignment(property) {
		return false
	}
	name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil)
	switch name {
	case "flags", "fd", "encoding", "mode", "autoClose", "emitClose", "start", "highWaterMark", "flush":
	default:
		return false
	}
	value := sharedmisc.UnwrapExpression(property.Initializer())
	return ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindNullKeyword
}

func validWriteStart(options *ast.Node) bool {
	start, unknown := coresyntaxast.EffectiveProperty(options, "start", nil, 0)
	if unknown {
		return false
	}
	if start == nil {
		return true
	}
	if !ast.IsPropertyAssignment(start) {
		return false
	}
	offset := sharedmisc.UnwrapExpression(start.Initializer())
	// Node validates the effective start as a nonnegative safe integer before opening the file.
	if !ast.IsNumericLiteral(offset) {
		return false
	}
	const maxSafeInteger = 1<<53 - 1
	number, ok := jskit.ToNumber(offset.Text())
	return ok && math.Abs(number) <= maxSafeInteger && math.Trunc(number) == number
}

func truncatingStream(options *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(options)
	if value == nil {
		return true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if !isLiteralWriteOption(property) {
			return false
		}
	}
	if !validWriteStart(value) {
		return false
	}
	descriptor, unknown := coresyntaxast.EffectiveProperty(value, "fd", nil, 0)
	if unknown || descriptor != nil && (!ast.IsPropertyAssignment(descriptor) || sharedmisc.UnwrapExpression(descriptor.Initializer()).Kind != ast.KindNullKeyword) {
		return false
	}
	flags, unknown := coresyntaxast.EffectiveProperty(value, "flags", nil, 0)
	if unknown {
		return false
	}
	if flags == nil {
		return true
	}
	if !ast.IsPropertyAssignment(flags) {
		return false
	}
	literal := sharedmisc.UnwrapExpression(flags.Initializer())
	return ast.IsStringLiteralLike(literal) && (literal.Text() == "w" || literal.Text() == "w+")
}

func literalEncoding(value *ast.Node) bool {
	if !ast.IsStringLiteralLike(value) {
		return false
	}
	// Buffer.isEncoding accepts these case-insensitive Node encoding aliases.
	switch jskit.ToLowerCase(value.Text()) {
	case "utf8", "utf-8", "ucs2", "ucs-2", "utf16le", "utf-16le", "hex", "ascii", "base64", "base64url", "latin1", "binary":
		return true
	}
	return false
}

func usesDefaultReadPath(options *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(options)
	if value == nil || literalEncoding(value) {
		return true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		if name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil); name != "encoding" {
			return false
		}
		encoding := sharedmisc.UnwrapExpression(property.Initializer())
		if encoding.Kind != ast.KindNullKeyword && !literalEncoding(encoding) {
			return false
		}
	}
	return true
}

func firstPipeSource(expression *ast.Node) *ast.Node {
	source := sharedmisc.UnwrapExpression(expression)
	for ast.IsCallExpression(source) {
		arguments := tsx.Arguments(source)
		if len(arguments) != 1 || ast.IsSpreadElement(arguments[0]) {
			break
		}
		access := sharedmisc.UnwrapExpression(source.Expression())
		if !coreresource.IsAccess(access) {
			break
		}
		if name, _ := coresyntaxast.StaticMemberName(access); name != "pipe" {
			break
		}
		source = sharedmisc.UnwrapExpression(access.Expression())
	}
	return source
}

func streamPair(call *ast.Node, typeChecker *checker.Checker) (*ast.Node, *ast.Node) {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	arguments := tsx.Arguments(call)
	if slices.ContainsFunc(arguments, ast.IsSpreadElement) {
		return nil, nil
	}
	if coreresource.IsAccess(callee) {
		if name, _ := coresyntaxast.StaticMemberName(callee); name == "pipe" && len(arguments) == 1 {
			return tsx.Unreparse(callee.Expression()), tsx.Unreparse(arguments[0])
		}
	}
	target := coreboundary.ExportOf(callee, typeChecker)
	if target == nil || target.Name != "pipeline" {
		return nil, nil
	}
	if target.Module != "stream/promises" && target.Module != "stream" {
		return nil, nil
	}
	if len(arguments) == 0 {
		return nil, nil
	}
	first := sharedmisc.UnwrapExpression(arguments[0])
	if ast.IsArrayLiteralExpression(first) {
		streams := first.Elements()
		if len(streams) < 2 || slices.ContainsFunc(streams, ast.IsSpreadElement) || len(arguments) > 2 {
			return nil, nil
		}
		return tsx.Unreparse(streams[0]), tsx.Unreparse(streams[len(streams)-1])
	}
	last := len(arguments) - 1
	if last < 1 {
		return nil, nil
	}
	// Callback pipeline ends in a callback. Promise pipeline can end in a literal options object.
	tail := sharedmisc.UnwrapExpression(arguments[last])
	options := tail
	if ast.IsIdentifier(tail) {
		options = sharedmisc.ConstInitializer(tail, typeChecker)
	}
	destination := last
	if target.Module == "stream" || options != nil && ast.IsObjectLiteralExpression(options) {
		destination--
	}
	if destination > 0 {
		return tsx.Unreparse(arguments[0]), tsx.Unreparse(arguments[destination])
	}
	return nil, nil
}

func streamArgument(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

func sameFileStreams(call *ast.Node, scan *model.Scan) bool {
	source, destination := streamPair(call, scan.Checker)
	if source == nil {
		return false
	}
	writer := nodeFsCall(destination, "createWriteStream", scan.Checker)
	if writer == nil || len(tsx.Arguments(writer)) > 2 || !truncatingStream(streamArgument(writer, 1)) {
		return false
	}
	reader := nodeFsCall(firstPipeSource(source), "createReadStream", scan.Checker)
	return reader != nil && len(tsx.Arguments(reader)) <= 2 && usesDefaultReadPath(streamArgument(reader, 1)) && samePath(streamArgument(reader, 0), streamArgument(writer, 0), scan)
}

func CheckSameFileStreams(context *rule.Context, file string) []*rule.Finding {
	sourceFile := context.File
	text := sourceFile.Text()
	findings := []*rule.Finding{}
	if !strings.Contains(text, "createReadStream") || !strings.Contains(text, "createWriteStream") || coreresource.IsIgnoredSource(context.FS(), sourceFile, file) {
		return findings
	}
	scan := &model.Scan{
		SourceFile: sourceFile,
		Checker:    context.Checker,
		Ids:        jskit.NewMap[*ast.Node, int](),
		References: jskit.NewMap[*ast.Node, []*ast.Node](),
		CallSites:  jskit.NewMap[*ast.Node, []*ast.Node](),
		Wrappers:   jskit.NewMap[*ast.Node, []int](),
	}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && sameFileStreams(node, scan) {
			findings = append(findings, coreresource.FindingAt(sourceFile, file, node, "same-file-stream-truncation",
				"The write stream can truncate the same file before its read stream finishes. Write to a different temporary file and replace the original only after success."))
		}
		return false
	}, nil)
	return findings
}
