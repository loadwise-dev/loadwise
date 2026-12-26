// Nest `forwardRef` module cycles: finds the module specifiers a cycle reaches only through
// forwardRef.
package architecture

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The import a Nest forwardRef callback names: its first named binding and where it comes from.
type forwardRefTarget struct {
	firstName       *ast.Node
	moduleSpecifier *ast.Node
}

type nestBindings struct {
	framework map[string]string
	targets   map[string]forwardRefTarget
}

type forwardRefRecords struct {
	allowed map[*ast.Node]bool
	// imports keeps insertion order like the TS Map; order never reaches output, so the keys alone are enough.
	imports map[string]*ast.Node
}

func recordForwardRefImports(array *ast.Node, forwardRefName *string, targets map[string]forwardRefTarget, records forwardRefRecords) {
	for _, entry := range array.Elements() {
		if !ast.IsCallExpression(entry) {
			continue
		}
		callee := tsx.Unreparse(entry.Expression())
		arguments := tsx.Arguments(entry)
		if !ast.IsIdentifier(callee) || forwardRefName == nil || callee.Text() != *forwardRefName || len(arguments) != 1 {
			continue
		}
		callback := arguments[0]
		if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 0 || !ast.IsIdentifier(callback.Body()) {
			continue
		}
		binding, found := targets[callback.Body().Text()]
		if found {
			records.allowed[binding.firstName] = true
			records.allowed[callback.Body()] = true
			records.imports[callback.Body().Text()] = binding.moduleSpecifier
		}
	}
}

func isImportsArray(field *ast.Node) bool {
	if !ast.IsPropertyAssignment(field) {
		return false
	}
	name := field.Name()
	return (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) &&
		name.Text() == "imports" &&
		ast.IsArrayLiteralExpression(tsx.Unreparse(field.Initializer()))
}

func nestModuleOptions(decorator *ast.Node, moduleName *string) *ast.Node {
	call := decorator.Expression()
	if !ast.IsCallExpression(call) {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	arguments := tsx.Arguments(call)
	if !ast.IsIdentifier(callee) || moduleName == nil || callee.Text() != *moduleName || len(arguments) != 1 {
		return nil
	}
	options := tsx.Unreparse(arguments[0])
	if ast.IsObjectLiteralExpression(options) {
		return options
	}
	return nil
}

func nestModuleBindings(source *ast.SourceFile, resolve model.SpecifierResolver) *nestBindings {
	framework := map[string]string{}
	targets := map[string]forwardRefTarget{}
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteralLike(statement.ModuleSpecifier()) {
			continue
		}
		clause := statement.ImportClause()
		if clause == nil || clause.IsTypeOnly() || clause.Name() != nil ||
			clause.AsImportClause().NamedBindings == nil || !ast.IsNamedImports(clause.AsImportClause().NamedBindings) {
			continue
		}
		items := clause.AsImportClause().NamedBindings.Elements()
		if statement.ModuleSpecifier().Text() == "@nestjs/common" {
			if _, resolved := resolve("@nestjs/common", source.FileName(), statement.ModuleSpecifier(), nil); resolved {
				return nil
			}
			addValueImports(framework, items)
		} else if len(items) == 1 && !items[0].IsTypeOnly() {
			targets[items[0].Name().Text()] = forwardRefTarget{firstName: items[0].Name(), moduleSpecifier: statement.ModuleSpecifier()}
		}
	}
	_, hasModule := framework["Module"]
	_, hasForwardRef := framework["forwardRef"]
	if !hasModule || !hasForwardRef {
		return nil
	}
	return &nestBindings{framework: framework, targets: targets}
}

// addValueImports maps each imported export name to its local name, leaving out type-only imports.
func addValueImports(localNames map[string]string, items []*ast.Node) {
	for _, item := range items {
		if !item.IsTypeOnly() {
			localNames[item.PropertyNameOrName().Text()] = item.Name().Text()
		}
	}
}

func recordImportsArrays(options *ast.Node, forwardRefName *string, targets map[string]forwardRefTarget, records forwardRefRecords) {
	for _, field := range options.Properties() {
		if isImportsArray(field) {
			recordForwardRefImports(tsx.Unreparse(field.Initializer()), forwardRefName, targets, records)
		}
	}
}

// A Nest module cycle still loads its modules. Only tag references whose sole use
// is the exact deferred callback registered in a top-level @Module imports array.
// nestForwardReferences returns nil when the TS returns undefined.
func nestForwardReferences(source *ast.SourceFile, resolve model.SpecifierResolver) map[*ast.Node]bool {
	text := source.Text()
	if !strings.Contains(text, "@nestjs/common") || !strings.Contains(text, "forwardRef") {
		return nil
	}
	bindings := nestModuleBindings(source, resolve)
	if bindings == nil {
		return nil
	}
	framework, targets := bindings.framework, bindings.targets
	moduleName, hasModuleName := framework["Module"]
	forwardRefName, hasForwardRefName := framework["forwardRef"]
	var moduleNamePointer, forwardRefPointer *string
	if hasModuleName {
		moduleNamePointer = &moduleName
	}
	if hasForwardRefName {
		forwardRefPointer = &forwardRefName
	}
	records := forwardRefRecords{allowed: map[*ast.Node]bool{}, imports: map[string]*ast.Node{}}
	for _, declaration := range tsx.Statements(source.AsNode()) {
		if !ast.IsClassDeclaration(declaration) {
			continue
		}
		for _, decorator := range declaration.Decorators() {
			options := nestModuleOptions(decorator, moduleNamePointer)
			if options == nil {
				continue
			}
			recordImportsArrays(options, forwardRefPointer, targets, records)
		}
	}
	if len(records.imports) == 0 {
		return nil
	}
	excludeImportsUsedOutsideForwardRefs([]*ast.Node{source.AsNode()}, records.imports, records.allowed)
	specifiers := map[*ast.Node]bool{}
	for _, specifier := range records.imports {
		specifiers[specifier] = true
	}
	return specifiers
}

func excludeImportsUsedOutsideForwardRefs(pending []*ast.Node, imports map[string]*ast.Node, allowed map[*ast.Node]bool) {
	// An explicit stack keeps long operator chains off the call stack.
	var childBuffer []*ast.Node
	for len(pending) > 0 && len(imports) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsIdentifier(node) {
			if _, imported := imports[node.Text()]; imported && !allowed[node] {
				delete(imports, node.Text())
			}
		}
		childBuffer = maintanalysis.BufferChildren(childBuffer, node)
		for index := len(childBuffer) - 1; index >= 0; index-- {
			pending = append(pending, childBuffer[index])
		}
	}
}
