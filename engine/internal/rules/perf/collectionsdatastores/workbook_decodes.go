package collectionsdatastores

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// workbookInput is the WorkbookInput interface: what an ExcelJS `load` decodes: a binding, or the upload buffer of that
// binding.
type workbookInput struct {
	binding *ast.Node
	buffer  bool
}

// decoderHelper is the DecoderHelper interface: a function whose only parameter feeds a workbook decode, so calls of it
// decode that argument. owner is a FunctionDeclaration or MethodDeclaration.
type decoderHelper struct {
	owner  *ast.Node
	name   string
	buffer bool
}

type earlierDecode struct {
	buffer bool
	call   *ast.Node
}

// Restrict the comparison to ordinary sibling awaits on a binding or its upload buffer.
func inputOf(expression *ast.Node) *workbookInput {
	input := skipOuterExpressions(expression)
	if ast.IsIdentifier(input) {
		return &workbookInput{binding: input, buffer: false}
	}
	if ast.IsPropertyAccessExpression(input) && input.Name().Text() == "buffer" && ast.IsIdentifier(expressionOf(input)) {
		return &workbookInput{binding: expressionOf(input), buffer: true}
	}
	return nil
}

func awaitedCall(statement *ast.Node) *ast.Node {
	var value *ast.Node
	if ast.IsExpressionStatement(statement) {
		value = expressionOf(statement)
	} else if ast.IsVariableStatement(statement) {
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 1 {
			value = tsx.Unreparse(declarations[0].Initializer())
		}
	}
	if value != nil &&
		ast.IsAwaitExpression(value) &&
		ast.IsCallExpression(expressionOf(value)) &&
		!ast.IsOptionalChain(expressionOf(value)) {
		return expressionOf(value)
	}
	return nil
}

func afterDeclarations(statement *ast.Node) bool {
	block := tsx.Parent(statement)
	if !ast.IsBlock(block) {
		return false
	}
	statements := tsx.Statements(block)
	end := -1
	for index, candidate := range statements {
		if candidate == statement {
			end = index
			break
		}
	}
	// `slice(0, -1)` when the statement is missing keeps all but the last.
	if end < 0 {
		end = len(statements) + end
	}
	for _, earlier := range statements[:max(end, 0)] {
		if !ast.IsVariableStatement(earlier) {
			return false
		}
	}
	return true
}

func usesInputElsewhere(node *ast.Node, binding *ast.Node) bool {
	if ast.IsIdentifier(node) {
		return node != binding && node.Text() == binding.Text()
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return usesInputElsewhere(child, binding) })
}

func decoderParameter(call *ast.Node, input *workbookInput, typeChecker *checker.Checker) *decoderHelper {
	statement := tsx.Parent(tsx.Parent(call))
	if !ast.IsExpressionStatement(statement) || awaitedCall(statement) != call || !afterDeclarations(statement) {
		return nil
	}
	block := tsx.Parent(statement)
	// A common import helper catches malformed spreadsheets around the actual decoding.
	if ast.IsTryStatement(tsx.Parent(block)) && tsx.Parent(block).AsTryStatement().TryBlock == block {
		if !afterDeclarations(tsx.Parent(block)) {
			return nil
		}
		block = tsx.Parent(tsx.Parent(block))
	}
	owner := tsx.Parent(block)
	if !ast.IsFunctionDeclaration(owner) {
		if !ast.IsMethodDeclaration(owner) || !tsx.HasModifier(owner, ast.KindPrivateKeyword) {
			return nil
		}
	}
	name := owner.Name()
	if owner.Body() != block || name == nil || ast.IsComputedPropertyName(name) {
		return nil
	}
	parameters := tsx.Parameters(owner)
	if len(parameters) != 1 {
		return nil
	}
	symbol := perfanalysis.ResolvedSymbol(input.binding, typeChecker)
	if symbol == nil || symbol.ValueDeclaration != parameters[0] {
		return nil
	}
	if usesInputElsewhere(block, input.binding) {
		return nil
	}
	return &decoderHelper{owner: owner, name: name.Text(), buffer: input.buffer}
}

func forgetUsedInputs(node *ast.Node, previous map[string]earlierDecode) {
	if len(previous) == 0 {
		return
	}
	if ast.IsIdentifier(node) {
		delete(previous, node.Text())
	} else {
		tsx.ForEachChild(node, func(child *ast.Node) { forgetUsedInputs(child, previous) })
	}
}

// The bytes an ExcelJS `workbook.xlsx.load(bytes)` call decodes, or nil for any other node.
func directDecodeInput(node *ast.Node, context *rule.Context) *workbookInput {
	if !ast.IsCallExpression(node) || len(astkit.Arguments(node)) != 1 {
		return nil
	}
	if name, ok := perfanalysis.CalleeName(node); !ok || name != "load" {
		return nil
	}
	callee := expressionOf(node)
	var xlsx *ast.Node
	if ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee) {
		xlsx = expressionOf(callee)
	}
	if xlsx == nil ||
		!ast.IsPropertyAccessExpression(xlsx) ||
		xlsx.Name().Text() != "xlsx" ||
		!isPackageType(context, expressionOf(xlsx), []string{"exceljs"}, []string{"Workbook"}) {
		return nil
	}
	return inputOf(astkit.Arguments(node)[0])
}

func CheckWorkbookDecodes(sourceFile *ast.SourceFile, context *rule.Context) {
	if !strings.Contains(sourceFile.Text(), "xlsx") || !strings.Contains(sourceFile.Text(), "load") {
		return
	}
	direct := map[*ast.Node]*workbookInput{}
	// A nil value stands for the TS `undefined` entry: more than one decode in the helper.
	helpers := map[*ast.Node]*decoderHelper{}
	helperNames := map[string]bool{}
	var blocks []*ast.Node

	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsBlock(node) && len(tsx.Statements(node)) >= 2 {
			blocks = append(blocks, node)
		}
		if input := directDecodeInput(node, context); input != nil {
			direct[node] = input
			parameter := decoderParameter(node, input, context.Checker)
			recordDecoderParameter(parameter, helperNames, helpers)
		}
		tsx.ForEachChild(node, visit)
	}

	comparisonInput := func(call *ast.Node) *workbookInput {
		if known := direct[call]; known != nil {
			return known
		}
		name, ok := perfanalysis.CalleeName(call)
		if len(astkit.Arguments(call)) != 1 || !ok || !helperNames[name] {
			return nil
		}
		var declaration *ast.Node
		if symbol := perfanalysis.ResolvedSymbol(expressionOf(call), context.Checker); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		var helper *decoderHelper
		if declaration != nil {
			helper = helpers[declaration]
		}
		if helper == nil {
			return nil
		}
		input := inputOf(astkit.Arguments(call)[0])
		if input != nil && !(input.buffer && helper.buffer) {
			return &workbookInput{binding: input.binding, buffer: input.buffer || helper.buffer}
		}
		return nil
	}

	visit(sourceFile.AsNode())
	if len(direct) == 0 {
		return
	}
	for _, block := range blocks {
		previous := map[string]earlierDecode{}
		for _, statement := range tsx.Statements(block) {
			call := awaitedCall(statement)
			var input *workbookInput
			if call != nil {
				input = comparisonInput(call)
			}
			if input == nil && len(previous) == 0 {
				continue
			}
			var earlier earlierDecode
			decodedBefore := false
			if input != nil {
				earlier, decodedBefore = previous[input.binding.Text()]
			}
			if decodedBefore && earlier.buffer == input.buffer {
				reportRepeatedDecode(call, earlier.call, input, sourceFile, context)
			}
			// An intervening use may reassign the input, modify its bytes or pass them to another
			// operation.
			forgetUsedInputs(statement, previous)
			if call != nil && input != nil {
				previous[input.binding.Text()] = earlierDecode{buffer: input.buffer, call: call}
			}
		}
	}
}

func reportRepeatedDecode(call, earlierCall *ast.Node, input *workbookInput, sourceFile *ast.SourceFile, context *rule.Context) {
	key := input.binding.Text()
	if input.buffer {
		key += ".buffer"
	}
	line, character := tsx.ECMALineAndCharacter(sourceFile, context.Start(earlierCall))
	context.Report(
		call,
		"repeated-workbook-decode",
		"This workflow passes `"+key+"` to ExcelJS workbook decoding more than once. Reuse a decoded workbook for read-only sheet processing when the input bytes stay unchanged and the readers can share workbook state.",
		"",
		rule.NewObject().Set("related", []any{
			rule.NewObject().
				Set("file", context.Scan.RelativeToWorkingDirectory(sourceFile.FileName())).
				Set("line", line+1).
				Set("column", character+1).
				Set("message", "Earlier decode of the same input."),
		}),
	)
}

func recordDecoderParameter(parameter *decoderHelper, helperNames map[string]bool, helpers map[*ast.Node]*decoderHelper) {
	if parameter != nil {
		helperNames[parameter.name] = true
		// Different or multiple loads in the same helper do not identify a unique forwarded input.
		if _, known := helpers[parameter.owner]; known {
			helpers[parameter.owner] = nil
		} else {
			helpers[parameter.owner] = parameter
		}
	}
}
