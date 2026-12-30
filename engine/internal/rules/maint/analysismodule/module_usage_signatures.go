package analysismodule

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// declaredExport is a declared export: its exported name and the node that names it.
type declaredExport struct {
	name string
	node *ast.Node
}

func declaredExports(statement *ast.Node) []declaredExport {
	if !tsx.HasModifier(statement, ast.KindExportKeyword) {
		return []declaredExport{}
	}
	if tsx.HasModifier(statement, ast.KindDefaultKeyword) {
		node := architecture.DeclaredName(statement)
		if node == nil {
			node = statement
		}
		return []declaredExport{{name: "default", node: node}}
	}
	if ast.IsVariableStatement(statement) {
		exports := []declaredExport{}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			for _, name := range architecture.BindingNames(declaration.Name()) {
				exports = append(exports, declaredExport{name: name.Text(), node: name})
			}
		}
		return exports
	}
	name := architecture.DeclaredName(statement)
	if name != nil && ast.IsIdentifier(name) {
		return []declaredExport{{name: name.Text(), node: name}}
	}
	return []declaredExport{}
}

// parametersOfSignature is `declaration.parameters` of a function-like node.
func parametersOfSignature(declaration *ast.Node) []*ast.Node {
	functionLike := declaration.FunctionLikeData()
	if functionLike == nil || functionLike.Parameters == nil {
		return nil
	}
	return tsx.Parameters(declaration)
}

func functionSignature(declaration *ast.Node) []*ast.Node {
	parts := append([]*ast.Node{}, tsx.WithoutReparsed(declaration.TypeParameters())...)
	for _, parameter := range parametersOfSignature(declaration) {
		if declared := tsx.DeclaredType(parameter); declared != nil {
			parts = append(parts, declared)
		}
	}
	if declared := tsx.DeclaredType(declaration); declared != nil {
		parts = append(parts, declared)
	}
	return parts
}

func isPrivateMember(member *ast.Node) bool {
	name := member.Name()
	return tsx.HasModifier(member, ast.KindPrivateKeyword) || (name != nil && ast.IsPrivateIdentifier(name))
}

func memberSignature(member *ast.Node) []*ast.Node {
	if isPrivateMember(member) {
		return []*ast.Node{}
	}
	if ast.IsFunctionLike(member) {
		return functionSignature(member)
	}
	if !ast.IsPropertyDeclaration(member) {
		return []*ast.Node{}
	}
	if declared := tsx.DeclaredType(member); declared != nil {
		return []*ast.Node{declared}
	}
	return []*ast.Node{}
}

// signatureParts: the parts of an exported declaration a consumer sees: its type, its parameter and return types,
// the public members and base classes of a class. A name used there is part of the export's public
// contract.
func signatureParts(statement *ast.Node) []*ast.Node {
	if ast.IsInterfaceDeclaration(statement) || ast.IsTypeAliasDeclaration(statement) {
		return []*ast.Node{statement}
	}
	if ast.IsFunctionDeclaration(statement) {
		return functionSignature(statement)
	}
	if ast.IsClassDeclaration(statement) {
		parts := append([]*ast.Node{}, tsx.WithoutReparsed(statement.TypeParameters())...)
		if heritage := statement.ClassLikeData().HeritageClauses; heritage != nil {
			parts = append(parts, heritage.Nodes...)
		}
		for _, member := range statement.Members() {
			parts = append(parts, memberSignature(member)...)
		}
		return parts
	}
	return []*ast.Node{}
}

// isContractReference: a type name, `typeof X`, or any reference inside a base-class expression such as `extends
// createZodDto(Schema)`.
func isContractReference(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	if ast.IsTypeReferenceNode(parent) || ast.IsTypeQueryNode(parent) || ast.IsExpressionWithTypeArguments(parent) {
		return true
	}
	if ast.IsQualifiedName(parent) {
		return parent.AsQualifiedName().Left == identifier
	}
	if ast.IsPropertyAccessExpression(parent) && parent.Name() == identifier {
		return false
	}
	return tsx.FindAncestor(identifier, ast.IsHeritageClause) != nil
}

type signatureOwner struct {
	owner string
	parts []*ast.Node
}

// initializerSignature is the signature of the function a variable is initialized with, if it is one.
func initializerSignature(declaration *ast.Node) []*ast.Node {
	initializer := declaration.Initializer()
	if initializer == nil {
		return nil
	}
	initializer = outerExpression(initializer)
	if !ast.IsFunctionLike(initializer) {
		return nil
	}
	return functionSignature(initializer)
}

func defaultExportExpression(statement *ast.Node) *ast.Node {
	if !ast.IsExportAssignment(statement) || statement.AsExportAssignment().IsExportEquals {
		return nil
	}
	return ast.SkipParentheses(tsx.Unreparse(statement.Expression()))
}

func declarationSignatures(statement *ast.Node, exportsByLocal map[string][]string) []signatureOwner {
	if expression := defaultExportExpression(statement); expression != nil && ast.IsFunctionLike(expression) {
		return []signatureOwner{{owner: "default", parts: functionSignature(expression)}}
	}
	if ast.IsVariableStatement(statement) {
		signatures := []signatureOwner{}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			owners := []string{}
			for _, name := range architecture.BindingNames(declaration.Name()) {
				owners = append(owners, exportsByLocal[name.Text()]...)
			}
			if len(owners) == 0 {
				continue
			}
			functionParts := initializerSignature(declaration)
			parts := []*ast.Node{}
			if declared := tsx.DeclaredType(declaration); declared != nil {
				parts = append(parts, declared)
			}
			parts = append(parts, functionParts...)
			if len(parts) == 0 {
				continue
			}
			for _, owner := range owners {
				signatures = append(signatures, signatureOwner{owner: owner, parts: parts})
			}
		}
		return signatures
	}
	local := architecture.DeclaredName(statement)
	if local != nil && ast.IsIdentifier(local) {
		signatures := []signatureOwner{}
		for _, owner := range exportsByLocal[local.Text()] {
			signatures = append(signatures, signatureOwner{owner: owner, parts: signatureParts(statement)})
		}
		return signatures
	}
	if tsx.HasModifier(statement, ast.KindDefaultKeyword) {
		return []signatureOwner{{owner: "default", parts: signatureParts(statement)}}
	}
	return []signatureOwner{}
}

// signatureExposure: for each exported declaration, the other exports whose signature names it.
func signatureExposure(statements []*ast.Node) *jskit.Map[string, *jskit.Set[string]] {
	exportsByLocal := map[string][]string{}
	indexExport := func(local *ast.Node, name string) {
		if !ast.IsIdentifier(local) {
			return
		}
		exportsByLocal[local.Text()] = append(exportsByLocal[local.Text()], name)
	}
	for _, statement := range statements {
		for _, declared := range declaredExports(statement) {
			indexExport(declared.node, declared.name)
		}
		if expression := defaultExportExpression(statement); expression != nil {
			indexExport(expression, "default")
			continue
		}
		if !ast.IsExportDeclaration(statement) || statement.AsExportDeclaration().ModuleSpecifier != nil {
			continue
		}
		clause := statement.AsExportDeclaration().ExportClause
		if clause == nil || !ast.IsNamedExports(clause) {
			continue
		}
		for _, item := range clause.AsNamedExports().Elements.Nodes {
			local := item.PropertyName()
			if local == nil {
				local = item.Name()
			}
			indexExport(local, item.Name().Text())
		}
	}
	// Forwarded types remain available from their declaring module even without a local re-export.
	for _, statement := range statements {
		if ast.IsImportDeclaration(statement) {
			for _, binding := range rootunused.ImportBindingsOf(statement) {
				delete(exportsByLocal, binding.Name)
			}
		}
		if ast.IsImportEqualsDeclaration(statement) {
			delete(exportsByLocal, statement.Name().Text())
		}
	}
	exposedBy := jskit.NewMap[string, *jskit.Set[string]]()
	if len(exportsByLocal) == 0 {
		return exposedBy
	}
	for _, statement := range statements {
		for _, signature := range declarationSignatures(statement, exportsByLocal) {
			for _, part := range signature.parts {
				maintanalysis.WalkNodes(part, func(node *ast.Node) {
					if !ast.IsIdentifier(node) {
						return
					}
					names, known := exportsByLocal[node.Text()]
					if !known || !isContractReference(node) {
						return
					}
					for _, inner := range names {
						if inner == signature.owner {
							continue
						}
						owners, exists := exposedBy.Get(inner)
						if !exists {
							owners = jskit.NewSet[string]()
						}
						owners.Add(signature.owner)
						exposedBy.Set(inner, owners)
					}
				})
			}
		}
	}
	return exposedBy
}
