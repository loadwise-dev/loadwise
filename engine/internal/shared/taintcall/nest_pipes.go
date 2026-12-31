package taintcall

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// pipeKinds are the pipes that run for a parameter. Nest's own ValidationPipe is apart because it leaves a primitive
// type alone: it only turns a query field into text, never a body field. Another pipe may check either.
type pipeKinds struct {
	validation, other bool
}

func (kinds *pipeKinds) add(pipe *ast.Node, typeChecker *checker.Checker) {
	node := securitybindings.StripExpression(tsx.Unreparse(pipe))
	if ast.IsIdentifier(node) {
		if initializer := sharedmisc.ConstInitializer(node, typeChecker); initializer != nil {
			node = securitybindings.StripExpression(initializer)
		}
	}
	if ast.IsNewExpression(node) {
		node = securitybindings.StripExpression(tsx.Unreparse(node.Expression()))
	}
	binding := securitybindings.ImportedFrom(node, typeChecker)
	if binding != nil && binding.Module == "@nestjs/common" && binding.Exported != nil && *binding.Exported == "ValidationPipe" {
		kinds.validation = true
		return
	}
	kinds.other = true
}

func (kinds *pipeKinds) addUsedBy(declaration *ast.Node, typeChecker *checker.Checker) {
	if declaration == nil || !ast.CanHaveDecorators(declaration) {
		return
	}
	for _, decorator := range declaration.Decorators() {
		if call := decoratorCall(decorator); call != nil && calleeName(call) == "UsePipes" {
			for _, pipe := range tsx.Arguments(call) {
				kinds.add(pipe, typeChecker)
			}
		}
	}
}

// addProvider: `{ provide: APP_PIPE, useClass: TextPipe }`.
func (kinds *pipeKinds) addProvider(provider *ast.Node, typeChecker *checker.Checker) {
	var pipe *ast.Node
	provides := false
	for _, property := range provider.Properties() {
		if !ast.IsPropertyAssignment(property) || !ast.IsIdentifier(property.Name()) {
			continue
		}
		switch property.Name().Text() {
		case "provide":
			provides = nodeText(property.Initializer()) == "APP_PIPE"
		case "useClass", "useValue", "useFactory", "useExisting":
			pipe = property.Initializer()
		}
	}
	if provides && pipe != nil {
		kinds.add(pipe, typeChecker)
	}
}

var globalPipeKindsKey = rule.NewKey[pipeKinds]("taintcall.globalPipeKinds")

func globalPipeKinds(program *compiler.Program, typeChecker *checker.Checker) pipeKinds {
	return globalPipeKindsKey.InProgram(rule.ProgramOf(program), func() pipeKinds {
		kinds := pipeKinds{}
		for _, sourceFile := range program.GetSourceFiles() {
			if sourceFile.IsDeclarationFile || program.IsSourceFileFromExternalLibrary(sourceFile) ||
				(!strings.Contains(sourceFile.Text(), "useGlobalPipes") && !strings.Contains(sourceFile.Text(), "APP_PIPE")) {
				continue
			}
			tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
				if ast.IsObjectLiteralExpression(node) {
					kinds.addProvider(node, typeChecker)
				}
				if !ast.IsCallExpression(node) {
					return
				}
				callee := tsx.Unreparse(node.Expression())
				if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "useGlobalPipes" {
					for _, pipe := range tsx.Arguments(node) {
						kinds.add(pipe, typeChecker)
					}
				}
			})
		}
		return kinds
	})
}

// IsUncheckedNestText: `@Body('email') email: string` where no pipe looks at the value. The annotation is erased, so the
// client can send an object in its place.
func IsUncheckedNestText(source *ast.Node, program *compiler.Program, typeChecker *checker.Checker) bool {
	if source == nil || !ast.IsParameterDeclaration(source) {
		return false
	}
	declaredType := tsx.DeclaredType(source)
	if declaredType == nil || declaredType.Kind != ast.KindStringKeyword {
		return false
	}
	for _, decorator := range source.Decorators() {
		call := decoratorCall(decorator)
		if call == nil {
			continue
		}
		binding := securitybindings.ImportedFrom(tsx.Unreparse(call.Expression()), typeChecker)
		if binding == nil || binding.Module != "@nestjs/common" || binding.Exported == nil || !slices.Contains([]string{"Body", "Query"}, *binding.Exported) {
			continue
		}
		arguments := tsx.Arguments(call)
		if len(arguments) == 0 || !ast.IsStringLiteralLike(arguments[0]) {
			return false
		}
		kinds := globalPipeKinds(program, typeChecker)
		for _, pipe := range arguments[1:] {
			kinds.add(pipe, typeChecker)
		}
		method := tsx.Parent(source)
		kinds.addUsedBy(method, typeChecker)
		kinds.addUsedBy(tsx.Parent(method), typeChecker)
		return !kinds.other && (*binding.Exported == "Body" || !kinds.validation)
	}
	return false
}
