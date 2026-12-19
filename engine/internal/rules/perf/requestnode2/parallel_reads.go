// Port of lib/performance/query-loops/parallel-reads.ts.
package requestnode2

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontextunit"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const unitID = "R-perf-request-node-2"

// An awaited call to a configured read, with the contracts that name it.
type configuredReadInfo struct {
	contracts *jskit.Set[*model.ParallelReadGroup]
	symbol    *ast.Symbol
	arguments []*ast.Node
	exported  string
	name      string
}

var importsConfiguredReads = rule.NewKey[bool](unitID + ".importsConfiguredReads")

func isReadOwner(node *ast.Node) bool {
	return ast.IsFunctionDeclaration(node) || ast.IsMethodDeclaration(node) || ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)
}

func readContext(block *ast.Node) bool {
	if ast.IsSourceFile(block) {
		return true
	}
	owner := tsx.Parent(block)
	if !isReadOwner(owner) || owner.Body() != block || owner.BodyData().AsteriskToken != nil || !ast.HasSyntacticModifier(owner, ast.ModifierFlagsAsync) {
		return false
	}
	for _, parameter := range tsx.Parameters(owner) {
		initializer := tsx.Unreparse(parameter.Initializer())
		if !ast.IsIdentifier(parameter.Name()) || (initializer != nil && !literal(initializer)) {
			return false
		}
	}
	binding := tsx.Parent(owner)
	if ast.IsFunctionDeclaration(owner) {
		return ast.IsSourceFile(binding)
	}
	if ast.IsMethodDeclaration(owner) {
		return ast.IsClassDeclaration(binding) && ast.IsSourceFile(tsx.Parent(binding))
	}
	if !ast.IsArrowFunction(owner) && !ast.IsFunctionExpression(owner) {
		return false
	}
	if !ast.IsVariableDeclaration(binding) || tsx.Parent(binding).Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	statement := tsx.Parent(tsx.Parent(binding))
	return ast.IsVariableStatement(statement) && ast.IsSourceFile(tsx.Parent(statement))
}

func literal(node *ast.Node) bool {
	return ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node) || node.Kind == ast.KindBigIntLiteral ||
		node.Kind == ast.KindTrueKeyword || node.Kind == ast.KindFalseKeyword || node.Kind == ast.KindNullKeyword
}

func stableArgument(node, block *ast.Node, typeChecker *checker.Checker, evidence perfanalysis.ScopeEvidenceHelpers) bool {
	node = evidence.Plain(node)
	if literal(node) {
		return true
	}
	if !ast.IsIdentifier(node) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	parameter := ast.IsParameterDeclaration(declaration) && tsx.Parent(declaration) == tsx.Parent(block)
	constant := ast.IsVariableDeclaration(declaration) && tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0
	return (parameter || constant) && evidence.Scalar(typeChecker.GetTypeAtLocation(node), true)
}

func configuredRead(call, block *ast.Node, context *rule.Context, groups model.ParallelReadGroups) *configuredReadInfo {
	evidence := perfanalysis.ScopeEvidence()
	call = evidence.Plain(call)
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) {
		return nil
	}
	typeChecker := context.Checker
	target := evidence.Plain(tsx.Unreparse(call.Expression()))
	member := evidence.ImportedMember(target, typeChecker)
	if member == nil {
		return nil
	}
	exports, ok := groups.Get(member.From)
	if !ok {
		return nil
	}
	contracts, ok := exports.Get(member.Exported)
	if !ok {
		return nil
	}
	arguments := tsx.Arguments(call)
	for _, argument := range arguments {
		if !stableArgument(tsx.Unreparse(argument), block, typeChecker, evidence) {
			return nil
		}
	}
	returned := typeChecker.GetTypeAtLocation(call).Symbol()
	if returned == nil || returned.Name != "Promise" || !slices.ContainsFunc(returned.Declarations, func(declaration *ast.Node) bool {
		return reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration))
	}) {
		return nil
	}
	if ast.IsPropertyAccessExpression(target) {
		target = target.Name()
	}
	symbol := typeChecker.GetSymbolAtLocation(target)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	plainArguments := make([]*ast.Node, len(arguments))
	for index, argument := range arguments {
		plainArguments[index] = evidence.Plain(tsx.Unreparse(argument))
	}
	return &configuredReadInfo{contracts: contracts, symbol: symbol, arguments: plainArguments, exported: member.Exported}
}

// CheckParallelReads takes a ReadBlock: a Block or SourceFile node.
func CheckParallelReads(block *ast.Node, context *rule.Context, groups model.ParallelReadGroups) {
	// Files without a configured import need no per-block semantic queries.
	imported := importsConfiguredReads.InFile(context, func() bool {
		for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(block).AsNode()) {
			if ast.IsImportDeclaration(statement) && ast.IsStringLiteral(statement.ModuleSpecifier()) && groups.Has(statement.ModuleSpecifier().Text()) {
				return true
			}
		}
		return false
	})
	if !imported {
		return
	}
	statements := tsx.Statements(block)
	if len(statements) < 2 || !readContext(block) {
		return
	}
	var previous *configuredReadInfo
	for _, statement := range statements {
		if ast.IsImportDeclaration(statement) || ast.IsInterfaceDeclaration(statement) || ast.IsTypeAliasDeclaration(statement) || ast.IsFunctionDeclaration(statement) ||
			(ast.CanHaveModifiers(statement) && ast.HasSyntacticModifier(statement, ast.ModifierFlagsAmbient)) {
			previous = nil
			continue
		}
		if !ast.IsVariableStatement(statement) {
			return
		}
		list := statement.AsVariableStatement().DeclarationList
		declarations := list.AsVariableDeclarationList().Declarations.Nodes
		if list.Flags&ast.NodeFlagsConst == 0 || len(declarations) != 1 {
			return
		}
		declaration := declarations[0]
		value := tsx.Unreparse(declaration.Initializer())
		if value == nil || !ast.IsIdentifier(declaration.Name()) {
			return
		}
		if literal(value) {
			previous = nil
			continue
		}
		// An opaque earlier operation may have opened a transaction or acquired a resource.
		if !ast.IsAwaitExpression(value) {
			return
		}
		read := configuredRead(tsx.Unreparse(value.Expression()), block, context, groups)
		if read == nil {
			return
		}
		earlier := previous
		if earlier != nil && earlier.symbol != read.symbol && slices.ContainsFunc(read.contracts.Values(), earlier.contracts.Has) && !slices.ContainsFunc(read.arguments, func(argument *ast.Node) bool {
			return ast.IsIdentifier(argument) && argument.Text() == earlier.name
		}) {
			context.Report(value, "known-reads-awaited-serially", "Project policy allows "+earlier.exported+"() and "+read.exported+"() to start together, but they are awaited one after the other. Use `Promise.all([a(), b()])` for this pair.", "", nil)
			// Pairwise contracts can overlap without permitting a three-way start.
			previous = nil
			continue
		}
		read.name = declaration.Name().Text()
		previous = read
	}
}
