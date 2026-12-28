package quality

import (
	"sort"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const stubResultReason = "This stub method only returns null or throws a fixed error. Its result annotation appears to follow the inherited contract."

// A class can have unrelated methods alongside the ones implementing its contract.
// Without an explicit override, require adjacent stubs with matching behavior.
func isStubResult(candidate *escape) bool {
	method := candidate.owner
	if len(candidate.typeNodes) != 1 || !ast.IsMethodDeclaration(method) {
		return false
	}
	class := tsx.Parent(method)
	if !ast.IsClassDeclaration(class) || class.AsClassDeclaration().HeritageClauses == nil {
		return false
	}
	kind := stubKind(method)
	if kind == ast.KindUnknown {
		return false
	}
	if tsx.HasModifier(method, ast.KindOverrideKeyword) {
		return true
	}
	members := class.Members()
	index := sort.Search(len(members), func(i int) bool { return members[i].Pos() >= method.Pos() })
	paired := index > 0 && stubKind(members[index-1]) == kind ||
		index+1 < len(members) && stubKind(members[index+1]) == kind
	return paired && matchesStubContract(class, method)
}

// Adjacent stubs are only a fallback for external contracts. When a contract
// is declared alongside the class, check each method against its members.
func matchesStubContract(class, method *ast.Node) bool {
	scope := tsx.Parent(class)
	if scope == nil || !(ast.IsSourceFile(scope) || ast.IsModuleBlock(scope) || ast.IsBlock(scope)) {
		return false
	}
	contracts := map[string]bool{}
	for _, clause := range class.AsClassDeclaration().HeritageClauses.Nodes {
		for _, reference := range clause.AsHeritageClause().Types.Nodes {
			if name := reference.Expression(); ast.IsIdentifier(name) {
				contracts[name.Text()] = true
			}
		}
	}
	methodName, named := nameOf(method)
	if !named {
		return false
	}
	local := false
	for _, declaration := range tsx.Statements(scope) {
		if !ast.IsInterfaceDeclaration(declaration) && !ast.IsClassDeclaration(declaration) && !ast.IsTypeAliasDeclaration(declaration) {
			continue
		}
		name, ok := nameOf(declaration)
		if !ok || !contracts[name] {
			continue
		}
		local = true
		if ast.IsTypeAliasDeclaration(declaration) {
			declaration = declaration.Type()
			if !ast.IsTypeLiteralNode(declaration) {
				continue
			}
		}
		for _, member := range declaration.Members() {
			if (ast.IsMethodSignatureDeclaration(member) || ast.IsMethodDeclaration(member)) &&
				ast.IsIdentifier(member.Name()) && member.Name().Text() == methodName &&
				!tsx.HasModifier(member, ast.KindStaticKeyword) && !isHiddenMember(member) {
				return true
			}
		}
	}
	return !local
}

func stubKind(method *ast.Node) ast.Kind {
	if !ast.IsMethodDeclaration(method) || method.Body() == nil || isHiddenMember(method) ||
		tsx.HasModifier(method, ast.KindStaticKeyword) || !hasAnyResult(method.Type()) {
		return ast.KindUnknown
	}
	statements := tsx.Statements(method.Body())
	if len(statements) != 1 {
		return ast.KindUnknown
	}
	statement := statements[0]
	if ast.IsReturnStatement(statement) && statement.Expression() != nil && statement.Expression().Kind == ast.KindNullKeyword {
		return ast.KindReturnStatement
	}
	if !ast.IsThrowStatement(statement) || statement.Expression() == nil || !ast.IsNewExpression(statement.Expression()) {
		return ast.KindUnknown
	}
	constructor := statement.Expression().Expression()
	arguments := statement.Expression().Arguments()
	if ast.IsIdentifier(constructor) && constructor.Text() == "Error" && len(arguments) == 1 && ast.IsStringLiteral(arguments[0]) {
		return ast.KindThrowStatement
	}
	return ast.KindUnknown
}

func hasAnyResult(result *ast.Node) bool {
	if result == nil {
		return false
	}
	if result.Kind == ast.KindAnyKeyword {
		return true
	}
	if !ast.IsTypeReferenceNode(result) {
		return false
	}
	name := result.AsTypeReferenceNode().TypeName
	return ast.IsIdentifier(name) && name.Text() == "Promise" &&
		len(result.TypeArguments()) == 1 && result.TypeArguments()[0].Kind == ast.KindAnyKeyword
}
