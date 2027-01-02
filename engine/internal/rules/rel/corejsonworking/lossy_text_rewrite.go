package corejsonworking

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var utf8Encoding = jsre.MustCompile(`^utf-?8$`, "i")

// origin follows `const` aliases; depth is the TS default parameter (0 for a first call).
func origin(expression *ast.Node, typeChecker *checker.Checker, depth int) *ast.Node {
	value := unwrapped(expression)
	if value == nil || !ast.IsIdentifier(value) || depth >= coreboundary.MaxDepth {
		return value
	}
	initializer := sharedmisc.ConstInitializer(value, typeChecker)
	if initializer != nil {
		return origin(initializer, typeChecker, depth+1)
	}
	return value
}

func hasSpreadArgument(call *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		if ast.IsSpreadElement(argument) {
			return true
		}
	}
	return false
}

func fsCall(expression *ast.Node, name string, typeChecker *checker.Checker) *ast.Node {
	if expression == nil || !ast.IsCallExpression(expression) || hasSpreadArgument(expression) {
		return nil
	}
	target := coreboundary.ExportOf(expressionOf(expression), typeChecker)
	if target != nil && target.Module == "fs" && target.Name == name {
		return expression
	}
	return nil
}

func utf8(expression *ast.Node) bool {
	value := unwrapped(expression)
	return value != nil && ast.IsStringLiteralLike(value) && utf8Encoding.Test(value.Text())
}

// Only filesystem calls accept an options object. A flag can change an
// overwrite to an append, and spreads can replace the encoding or flags.
func utf8FileOptions(expression *ast.Node) bool {
	options := unwrapped(expression)
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return utf8(options)
	}
	properties := options.Properties()
	if len(properties) != 1 || !ast.IsPropertyAssignment(properties[0]) {
		return false
	}
	name, _ := coresyntaxast.StaticPropertyName(properties[0].Name(), nil)
	return name == "encoding" && utf8(tsx.Unreparse(properties[0].Initializer()))
}

func readUtf8(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := origin(expression, typeChecker, 0)
	direct := fsCall(value, "readFileSync", typeChecker)
	if direct != nil && len(tsx.Arguments(direct)) == 2 && utf8FileOptions(tsx.Arguments(direct)[1]) {
		return direct
	}
	if value == nil || !ast.IsCallExpression(value) ||
		len(tsx.Arguments(value)) > 1 ||
		(len(tsx.Arguments(value)) > 0 && !utf8(tsx.Arguments(value)[0])) {
		return nil
	}
	method := unwrapped(value.Expression())
	if !coreresource.IsAccess(method) {
		return nil
	}
	if name, ok := coresyntaxast.StaticMemberName(method); !ok || name != "toString" {
		return nil
	}
	read := fsCall(origin(expressionOf(method), typeChecker, 0), "readFileSync", typeChecker)
	if read != nil && len(tsx.Arguments(read)) == 1 {
		return read
	}
	return nil
}

func overwritesEditedText(
	call *ast.Node,
	scan *model.Scan,
	stableDirectory func(read *ast.Node, write *ast.Node) bool,
) bool {
	typeChecker := scan.Checker
	arguments := tsx.Arguments(call)
	if fsCall(call, "writeFileSync", typeChecker) == nil ||
		len(arguments) < 2 ||
		len(arguments) > 3 ||
		(len(arguments) == 3 && !utf8FileOptions(arguments[2])) {
		return false
	}
	edit := origin(arguments[1], typeChecker, 0)
	if edit == nil || !ast.IsCallExpression(edit) || len(tsx.Arguments(edit)) != 2 || hasSpreadArgument(edit) {
		return false
	}
	method := unwrapped(edit.Expression())
	if !coreresource.IsAccess(method) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(method); name != "replace" && name != "replaceAll" {
		return false
	}
	read := readUtf8(expressionOf(method), typeChecker)
	if read == nil {
		return false
	}
	source := origin(tsx.Arguments(read)[0], typeChecker, 0)
	destination := origin(arguments[0], typeChecker, 0)
	if source == nil || destination == nil || !ast.IsIdentifier(source) || !ast.IsIdentifier(destination) {
		return false
	}
	sourceSymbol := typeChecker.GetSymbolAtLocation(source)
	var parameter *ast.Node
	if sourceSymbol != nil {
		parameter = sourceSymbol.ValueDeclaration
	}
	if parameter == nil || !ast.IsParameterDeclaration(parameter) {
		return false
	}
	destinationSymbol := typeChecker.GetSymbolAtLocation(destination)
	return destinationSymbol != nil && destinationSymbol.ValueDeclaration == parameter &&
		typeChecker.GetTypeAtLocation(source).Flags()&checker.TypeFlagsString != 0 &&
		coreboundary.IsFunctionNode(parameter.Parent) &&
		coreboundary.IsPublic(parameter.Parent, scan) &&
		coreboundary.StableParameter(parameter, scan) &&
		stableDirectory(read, call)
}

func CheckLossyTextRewrite(context *rule.Context, file string) []*rule.Finding {
	sourceFile := context.File
	text := sourceFile.Text()
	if !strings.Contains(text, "readFileSync") ||
		!strings.Contains(text, "writeFileSync") ||
		coreresource.IsIgnoredSource(context.FS(), sourceFile, file) {
		return []*rule.Finding{}
	}
	scan := &model.Scan{
		SourceFile: sourceFile,
		Checker:    context.Checker,
		Ids:        jskit.NewMap[*ast.Node, int](),
		References: jskit.NewMap[*ast.Node, []*ast.Node](),
		CallSites:  jskit.NewMap[*ast.Node, []*ast.Node](),
		Wrappers:   jskit.NewMap[*ast.Node, []int](),
	}
	var directoryChanges []*ast.Node
	directoryChangesKnown := false
	stableDirectory := func(read *ast.Node, write *ast.Node) bool {
		if !directoryChangesKnown {
			directoryChanges = directoryChangeSites(scan)
			directoryChangesKnown = true
		}
		return stableDirectoryBetween(read, write, directoryChanges, nil)
	}
	findings := []*rule.Finding{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) || !overwritesEditedText(node, scan, stableDirectory) {
			return false
		}
		finding := coreresource.FindingAt(
			sourceFile,
			file,
			node,
			"lossy-same-file-text-rewrite",
			"This in-place text edit decodes bytes as UTF-8 with replacement. Invalid UTF-8 outside the edit can change when the file is overwritten.",
		)
		finding.Set("contextualReason", "Check whether callers guarantee valid UTF-8 or validate the input before writing.")
		findings = append(findings, finding)
		return false
	}, nil)
	return findings
}
