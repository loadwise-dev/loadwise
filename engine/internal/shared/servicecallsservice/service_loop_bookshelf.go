// Port of lib/performance/query-loops/service-loop-bookshelf.ts.
package servicecallsservice

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormormloop"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Never mutated after initialisation.
var shrinkingMethods = jskit.NewSet("pop", "shift", "splice")

var documentedModelTag = jsre.MustCompile(`^\s*\*\s*@param\s+\{object\}\s+(\w+\.\w+)\s+(?:-\s+)?bookshelf\s+model\s*$`, "i")

// privateField returns the name of `this.#field`; false where the TS returns undefined.
func privateField(node *ast.Node) (string, bool) {
	if ast.IsPropertyAccessExpression(node) &&
		tsx.Unreparse(node.Expression()).Kind == ast.KindThisKeyword &&
		ast.IsPrivateIdentifier(node.Name()) {
		return node.Name().Text(), true
	}
	return "", false
}

// Some Bookshelf plugins expose findAll and findOne through constructor-injected model classes.
// Only accept an explicit model annotation for the actual constructor input, on both sides.
func documentedModels(constructor *ast.Node) *jskit.Set[string] {
	fields := jskit.NewSet[string]()
	file := ast.GetSourceFileOfNode(constructor)
	leading := jskit.Trim(file.Text()[constructor.Pos():tsx.Start(file, constructor)])
	start := strings.LastIndex(leading, "/**")
	if start < 0 || !strings.HasSuffix(leading, "*/") {
		return fields
	}
	comment := leading[start : len(leading)-2]
	if strings.Contains(comment, "*/") {
		return fields
	}
	for _, tag := range strings.Split(comment, "\n") {
		if match := documentedModelTag.Exec(strings.TrimSuffix(tag, "\r")); match != nil {
			field, _ := match.Group(1)
			fields.Add(field)
		}
	}
	return fields
}

func injectedModelFields(constructor *ast.Node, typeChecker *checker.Checker) *jskit.Map[string, *ast.Node] {
	fields := jskit.NewMap[string, *ast.Node]()
	var dependencies *ast.Node
	if parameters := tsx.Parameters(constructor); len(parameters) > 0 {
		dependencies = parameters[0].Name()
	}
	if constructor.Body() == nil || dependencies == nil || !ast.IsIdentifier(dependencies) {
		return fields
	}
	symbol := typeChecker.GetSymbolAtLocation(dependencies)
	if symbol == nil ||
		collections.MayChangeBefore(symbol, constructor, constructor.End(), typeChecker) ||
		collections.WrittenBindings(constructor, typeChecker).Aliases.Has(dependencies.Text()) {
		return fields
	}
	models := documentedModels(constructor)
	for _, statement := range tsx.Statements(constructor.Body()) {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		assignment := tsx.Unreparse(statement.Expression())
		if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
			continue
		}
		left := tsx.Unreparse(assignment.AsBinaryExpression().Left)
		field, isField := privateField(left)
		value := tsx.Unreparse(assignment.AsBinaryExpression().Right)
		if isField &&
			ast.IsPropertyAccessExpression(value) &&
			ast.IsIdentifier(tsx.Unreparse(value.Expression())) &&
			tsx.Unreparse(value.Expression()).Text() == dependencies.Text() &&
			models.Has(dependencies.Text()+"."+value.Name().Text()) {
			fields.Set(field, left)
		}
	}
	return fields
}

// An exposed, reassigned or monkey-patched receiver cannot establish model provenance.
func stableModels(class *ast.Node, reads []string, typeChecker *checker.Checker) bool {
	var constructor *ast.Node
	for _, member := range class.Members() {
		if ast.IsConstructorDeclaration(member) {
			constructor = member
			break
		}
	}
	if constructor == nil {
		return false
	}
	fields := injectedModelFields(constructor, typeChecker)
	for _, field := range reads {
		if !fields.Has(field) {
			return false
		}
	}
	readsField := func(name string) bool {
		for _, field := range reads {
			if field == name {
				return true
			}
		}
		return false
	}
	// invalidUse returns the TS true, or false for its undefined.
	var invalidUse func(node *ast.Node) bool
	invalidUse = func(node *ast.Node) bool {
		if ast.IsPrivateIdentifier(node) && readsField(node.Text()) {
			access := tsx.Parent(node)
			if ast.IsPropertyDeclaration(access) {
				return access.Initializer() != nil
			}
			if declared, _ := fields.Get(node.Text()); access == declared {
				return false
			}
			method := tsx.Parent(access)
			if !ast.IsPropertyAccessExpression(method) ||
				!ast.IsCallExpression(tsx.Parent(method)) ||
				tsx.Unreparse(tsx.Parent(method).Expression()) != method {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, invalidUse)
	}
	return !invalidUse(class)
}

func usesRowField(call *ast.Node, loop *ast.Node, typeChecker *checker.Checker) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	selector := tsx.Unreparse(arguments[0])
	if !ast.IsObjectLiteralExpression(selector) || len(selector.Properties()) != 1 {
		return false
	}
	property := selector.Properties()[0]
	if !ast.IsPropertyAssignment(property) ||
		ast.IsComputedPropertyName(property.Name()) ||
		property.Name().Text() == "__proto__" {
		return false
	}
	get := tsx.Unreparse(property.Initializer())
	if !ast.IsCallExpression(get) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(get.Expression())) ||
		tsx.Unreparse(get.Expression()).Name().Text() != "get" ||
		len(tsx.Arguments(get)) != 1 ||
		!ast.IsStringLiteralLike(tsx.Unreparse(tsx.Arguments(get)[0])) {
		return false
	}
	row := tsx.Unreparse(tsx.Unreparse(get.Expression()).Expression())
	initializer := loop.AsForInOrOfStatement().Initializer
	if !ast.IsIdentifier(row) ||
		!ast.IsVariableDeclarationList(initializer) ||
		initializer.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(row)
	return symbol != nil && symbol.ValueDeclaration == initializer.AsVariableDeclarationList().Declarations.Nodes[0]
}

func bookshelfRowRead(fileSystem vfs.FS, call *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if !ast.IsForOfStatement(owner) ||
		!ast.IsAwaitExpression(tsx.Parent(call)) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return false
	}
	target, hasTarget := privateField(tsx.Unreparse(tsx.Unreparse(call.Expression()).Expression()))
	rows := tsx.Unreparse(owner.Expression())
	if !hasTarget ||
		!ast.IsPropertyAccessExpression(rows) ||
		rows.Name().Text() != "models" ||
		!ast.IsIdentifier(tsx.Unreparse(rows.Expression())) {
		return false
	}
	rowsReceiver := tsx.Unreparse(rows.Expression())
	collection := collections.UnchangedConstant(rowsReceiver, typeChecker)
	var query *ast.Node
	if collection != nil {
		query = tsx.Unreparse(collection.Binding.Initializer())
	}
	if query == nil || !ast.IsAwaitExpression(query) || !ast.IsCallExpression(tsx.Unreparse(query.Expression())) {
		return false
	}
	access := tsx.Unreparse(tsx.Unreparse(query.Expression()).Expression())
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "findAll" {
		return false
	}
	source, hasSource := privateField(tsx.Unreparse(access.Expression()))
	method := tsx.FindAncestor(call, ast.IsFunctionLike)
	if !hasSource ||
		method == nil ||
		method != collection.Scope ||
		!ast.IsMethodDeclaration(method) ||
		!ast.IsClassLike(tsx.Parent(method)) {
		return false
	}
	if !usesRowField(call, owner, typeChecker) || !stableModels(tsx.Parent(method), []string{source, target}, typeChecker) {
		return false
	}
	// A constant collection can still expose its models for mutation before iteration.
	for _, reference := range coresyntaxast.ReferencesOf(rowsReceiver, method, typeChecker) {
		if reference.Pos() >= owner.Pos() {
			continue
		}
		member := tsx.Parent(sharedmisc.OutermostExpression(reference))
		if memberName, ok := coresyntaxast.StaticMemberName(member); !ok || memberName != "models" {
			continue
		}
		use := tsx.Parent(sharedmisc.OutermostExpression(member))
		name, hasName := coresyntaxast.StaticMemberName(use)
		if !hasName || name == "" || shrinkingMethods.Has(name) || ast.IsAssignmentTarget(use) {
			return false
		}
	}
	manifest := ormormloop.SourceManifest(fileSystem, ast.GetSourceFileOfNode(call))
	dependencies := manifest["dependencies"]
	if !system.IsRecord(dependencies) {
		return false
	}
	bookshelf, isString := dependencyVersion(dependencies, "bookshelf")
	return isString && len(jskit.Trim(bookshelf)) > 0
}

// dependencyVersion is `typeof dependencies[name] === 'string'` and its value, for a decoded JSON object.
func dependencyVersion(dependencies any, name string) (string, bool) {
	var value any
	switch record := dependencies.(type) {
	case map[string]any:
		value = record[name]
	case *jskit.Map[string, any]:
		value, _ = record.Get(name)
	}
	text, isString := value.(string)
	return text, isString
}

// BookshelfReadLoop ports bookshelfReadLoop. It reads the project manifest, hence the leading fileSystem parameter.
// A nil result is the TS undefined.
func BookshelfReadLoop(fileSystem vfs.FS, call *ast.Node, checker *checker.Checker) model.RepeatOwner {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "findOne" {
		return nil
	}
	if _, isField := privateField(tsx.Unreparse(access.Expression())); !isField {
		return nil
	}
	owner := collections.FindRepeatOwner(call, checker)
	if owner != nil && !ormormloop.InsideCatch(call, owner) && bookshelfRowRead(fileSystem, call, owner, checker) {
		return owner
	}
	return nil
}
