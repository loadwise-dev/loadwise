package quality

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

const prismaNamespace = "Prisma"

var prismaJsonInputTypes = jskit.SetOf("InputJsonValue", "InputJsonObject", "InputJsonArray")

// writesPrismaJson accepts `payload as unknown as Prisma.InputJsonValue`. Prisma's JSON input types carry an index
// signature that no interface has, so a value typed by an interface needs this cast to be stored at all. A `Date` is no
// JSON value, so it stays reported where the file alone shows the type.
func writesPrismaJson(typeChecker func() *checker.Checker, sourceFile *ast.SourceFile, assertion *ast.Node) bool {
	return isPrismaJsonInput(assertion.Type(), sourceFile) && !isDateValue(typeChecker(), doubleAssertedValue(assertion))
}

func isPrismaJsonInput(target *ast.Node, sourceFile *ast.SourceFile) bool {
	if !ast.IsTypeReferenceNode(target) {
		return false
	}
	name := target.AsTypeReferenceNode().TypeName
	if !ast.IsQualifiedName(name) {
		return false
	}
	namespace := name.AsQualifiedName().Left
	return ast.IsIdentifier(namespace) && namespace.Text() == prismaNamespace &&
		prismaJsonInputTypes[name.AsQualifiedName().Right.Text()] && importsPrisma(sourceFile)
}

// importsPrisma does not ask which module: projects re-export the generated client from a package of their own.
func importsPrisma(sourceFile *ast.SourceFile) bool {
	return maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if node.Parent == sourceFile.AsNode() && !ast.IsImportDeclaration(node) && !ast.IsModuleDeclaration(node) {
			return model.WalkStepSkipChildren
		}
		if ast.IsImportSpecifier(node) && node.Name().Text() == prismaNamespace {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

func isDateValue(typeChecker *checker.Checker, value *ast.Node) bool {
	if typeChecker == nil {
		return false
	}
	valueType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(value))
	symbol := valueType.Symbol()
	return symbol != nil && symbol.Name == "Date"
}
