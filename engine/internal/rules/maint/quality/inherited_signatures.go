package quality

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ContextualizeInheritedSignatures keeps an implementation visible unless a direct contract
// already fixes its positional parameters. Never add imported facts to a cached finding.
func ContextualizeInheritedSignatures(source *ast.SourceFile, findings []*rule.Finding, isolatedChecker func() *checker.Checker, load func(*ast.Node) *ast.SourceFile) {
	positions := make(map[[2]int]int)
	for index, finding := range findings {
		if finding.RuleID() == "long-parameter-list" {
			positions[[2]int{finding.Line(), finding.Column()}] = index
		}
	}
	if len(positions) == 0 {
		return
	}
	for _, declaration := range tsx.Statements(source.AsNode()) {
		if !ast.IsClassDeclaration(declaration) || declaration.ClassLikeData().HeritageClauses == nil {
			continue
		}
		var signatures map[string][]*ast.Node
		for _, method := range declaration.Members() {
			if !ast.IsMethodDeclaration(method) || method.Body() == nil || !instanceMethod(method) {
				continue
			}
			line, column := tsx.ECMALineAndCharacter(source, tsx.Start(source, method.Name()))
			index, pending := positions[[2]int{line + 1, column + 1}]
			if !pending {
				continue
			}
			if signatures == nil {
				signatures = requiredSignatures(declaration, isolatedChecker(), load)
			}
			if matchesRequiredSignature(method, signatures[method.Name().Text()]) {
				finding := *findings[index]
				finding.Object = *finding.Object.Clone()
				findings[index] = finding.Set("contextualReason", "An abstract method or interface specifies these positional parameters. Review the shared signature and its callers together.")
			}
		}
	}
}

func matchesRequiredSignature(method *ast.Node, signatures []*ast.Node) bool {
	for _, signature := range signatures {
		if samePositionalParameters(method, signature) {
			return true
		}
	}
	return false
}

func instanceMethod(method *ast.Node) bool {
	return ast.IsIdentifier(method.Name()) && !tsx.HasModifier(method, ast.KindStaticKeyword) &&
		!tsx.HasModifier(method, ast.KindPrivateKeyword) && tsx.QuestionToken(method) == nil
}

func requiredSignatures(declaration *ast.Node, typeChecker *checker.Checker, load func(*ast.Node) *ast.SourceFile) map[string][]*ast.Node {
	signatures := make(map[string][]*ast.Node)
	if typeChecker == nil {
		return signatures
	}
	for _, clause := range declaration.ClassLikeData().HeritageClauses.Nodes {
		heritage := clause.AsHeritageClause()
		for _, base := range heritage.Types.Nodes {
			if !ast.IsExpressionWithTypeArguments(base) {
				continue
			}
			extends := heritage.Token == ast.KindExtendsKeyword
			contract := directContract(base.Expression(), extends, typeChecker, load)
			if contract == nil || (extends && ast.IsInterfaceDeclaration(contract)) {
				continue
			}
			collectContractMethods(contract, signatures)
		}
	}
	return signatures
}

func collectContractMethods(contract *ast.Node, signatures map[string][]*ast.Node) {
	for _, member := range contract.Members() {
		abstract := ast.IsMethodDeclaration(member) && tsx.HasModifier(member, ast.KindAbstractKeyword)
		if (abstract || ast.IsMethodSignatureDeclaration(member)) && instanceMethod(member) {
			name := member.Name().Text()
			signatures[name] = append(signatures[name], member)
		}
	}
}

// The isolated checker binds local names and import aliases. Follow only named imports
// to a declaration exported directly by the resolved file, never an inferred name or barrel.
func directContract(name *ast.Node, extends bool, typeChecker *checker.Checker, load func(*ast.Node) *ast.SourceFile) *ast.Node {
	if !ast.IsIdentifier(name) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if ast.IsClassDeclaration(declaration) || ast.IsInterfaceDeclaration(declaration) {
		return declaration
	}
	if !ast.IsImportSpecifier(declaration) {
		return nil
	}
	importClause := declaration.Parent.Parent
	if extends && (declaration.IsTypeOnly() || importClause.IsTypeOnly()) {
		return nil
	}
	specifier := importClause.Parent.ModuleSpecifier()
	if !ast.IsStringLiteral(specifier) {
		return nil
	}
	source := load(specifier)
	if source == nil || len(source.Diagnostics()) > 0 {
		return nil
	}
	exported := declaration.PropertyNameOrName().Text()
	for _, statement := range tsx.Statements(source.AsNode()) {
		if (ast.IsClassDeclaration(statement) || ast.IsInterfaceDeclaration(statement)) &&
			statement.Name() != nil && statement.Name().Text() == exported &&
			tsx.HasModifier(statement, ast.KindExportKeyword) && !tsx.HasModifier(statement, ast.KindDefaultKeyword) {
			return statement
		}
	}
	return nil
}

func samePositionalParameters(method, signature *ast.Node) bool {
	actual, required := tsx.Parameters(method), tsx.Parameters(signature)
	if len(actual) != len(required) {
		return false
	}
	implementation, contract := ast.GetSourceFileOfNode(method), ast.GetSourceFileOfNode(signature)
	for index, parameter := range actual {
		expected := required[index]
		if parameter.Type() == nil || expected.Type() == nil ||
			!ast.IsIdentifier(parameter.Name()) || !ast.IsIdentifier(expected.Name()) ||
			parameter.Name().Text() == "this" || expected.Name().Text() == "this" ||
			len(parameter.Decorators()) != 0 ||
			parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil ||
			expected.AsParameterDeclaration().DotDotDotToken != nil ||
			(tsx.QuestionToken(parameter) == nil) != (tsx.QuestionToken(expected) == nil) ||
			tsx.Text(implementation, parameter.Type()) != tsx.Text(contract, expected.Type()) {
			return false
		}
	}
	return true
}
