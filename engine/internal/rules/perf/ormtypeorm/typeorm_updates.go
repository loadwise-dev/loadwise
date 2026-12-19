// Port of lib/performance/orm/typeorm-updates.ts.
package ormtypeorm

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Syntax-only predicates used by the analyzer from site-fixes/helpers.ts.
func isPlainReference(node *ast.Node) bool {
	if ast.IsIdentifier(node) || node.Kind == ast.KindThisKeyword {
		return true
	}
	return ast.IsPropertyAccessExpression(node) && node.QuestionDotToken() == nil && isPlainReference(tsx.Unreparse(node.Expression()))
}

// The nearest loop statement or array-iteration callback around node, inside the same function.
func enclosingIteration(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if coresyntaxast.IsLoopStatement(current) {
			return true
		}
		if !ast.IsFunctionLike(current) {
			continue
		}
		call := tsx.Parent(current)
		if call == nil || !ast.IsCallExpression(call) {
			return false
		}
		args := tsx.Arguments(call)
		callee := tsx.Unreparse(call.Expression())
		if len(args) == 0 || tsx.Unreparse(args[0]) != current || !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		iteratingMethods := []string{"map", "forEach", "filter", "some", "every", "find", "findIndex", "flatMap", "reduce"}
		return slices.Contains(iteratingMethods, callee.Name().Text())
	}
	return false
}

// scalarFlags of typeorm-updates.ts.
const typeormUpdatesScalarFlags = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike |
	checker.TypeFlagsBooleanLike | checker.TypeFlagsBigIntLike | checker.TypeFlagsNull | checker.TypeFlagsUndefined

func compoundKindOf(kind ast.Kind) model.UpdateStepKind {
	switch kind {
	case ast.KindEqualsToken:
		return model.UpdateStepKindSet
	case ast.KindPlusEqualsToken:
		return model.UpdateStepKindIncrement
	case ast.KindMinusEqualsToken:
		return model.UpdateStepKindDecrement
	}
	return ""
}

const maxWhereLength = 40

// Mentions is mentions: how many times `name` is referenced inside `root`.
func Mentions(root *ast.Node, name string) int {
	count := 0
	tsx.ForEachDescendant(root, func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == name {
			count++
		}
	})
	return count
}

func singleStatement(statement *ast.Node) *ast.Node {
	if ast.IsBlock(statement) {
		if statements := tsx.Statements(statement); len(statements) == 1 {
			return statements[0]
		}
	}
	return statement
}

// NullGuardOf accepts `if (!x) throw ...` / `if (!x) return ...` with nothing else.
func NullGuardOf(statement *ast.Node, name string) *model.NullGuard {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return nil
	}
	condition := skipOuterExpressions(tsx.Unreparse(statement.Expression()))
	if !ast.IsPrefixUnaryExpression(condition) || condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return nil
	}
	operand := skipOuterExpressions(tsx.Unreparse(condition.AsPrefixUnaryExpression().Operand))
	if !ast.IsIdentifier(operand) || operand.Text() != name {
		return nil
	}
	body := singleStatement(statement.AsIfStatement().ThenStatement)
	if ast.IsThrowStatement(body) || ast.IsReturnStatement(body) {
		return &model.NullGuard{Statement: statement, Throws: ast.IsThrowStatement(body)}
	}
	return nil
}

func propertyOf(target *ast.Node, name string) *ast.Node {
	if !ast.IsPropertyAccessExpression(target) || target.QuestionDotToken() != nil || !ast.IsIdentifier(target.Name()) {
		return nil
	}
	receiver := tsx.Unreparse(target.Expression())
	if ast.IsIdentifier(receiver) && receiver.Text() == name {
		return target
	}
	return nil
}

// StepOf accepts `x.a = value`, `x.n += value`, `x.n -= value`, `x.n++`, `x.n--`.
func StepOf(statement *ast.Node, name string) *model.UpdateStep {
	if !ast.IsExpressionStatement(statement) {
		return nil
	}
	expression := skipOuterExpressions(tsx.Unreparse(statement.Expression()))
	if ast.IsBinaryExpression(expression) {
		binary := expression.AsBinaryExpression()
		kind := compoundKindOf(binary.OperatorToken.Kind)
		access := propertyOf(tsx.Unreparse(binary.Left), name)
		value := tsx.Unreparse(binary.Right)
		if kind == "" || access == nil || Mentions(value, name) != 0 {
			return nil
		}
		return &model.UpdateStep{Statement: statement, Kind: kind, Access: access, Field: access.Name().Text(), Value: value}
	}
	var operand *ast.Node
	var operator ast.Kind
	switch expression.Kind {
	case ast.KindPostfixUnaryExpression:
		update := expression.AsPostfixUnaryExpression()
		operand, operator = update.Operand, update.Operator
	case ast.KindPrefixUnaryExpression:
		update := expression.AsPrefixUnaryExpression()
		operand, operator = update.Operand, update.Operator
	default:
		return nil
	}
	access := propertyOf(tsx.Unreparse(operand), name)
	if access == nil {
		return nil
	}
	var kind model.UpdateStepKind
	switch operator {
	case ast.KindPlusPlusToken:
		kind = model.UpdateStepKindIncrement
	case ast.KindMinusMinusToken:
		kind = model.UpdateStepKindDecrement
	default:
		return nil
	}
	return &model.UpdateStep{Statement: statement, Kind: kind, Access: access, Field: access.Name().Text()}
}

func whereOf(call *ast.Node) *ast.Node {
	args := tsx.Arguments(call)
	if len(args) != 1 {
		return nil
	}
	first := tsx.Unreparse(args[0])
	if strings.HasPrefix(tsx.Unreparse(call.Expression()).Name().Text(), "findOneBy") {
		return first
	}
	if !ast.IsObjectLiteralExpression(first) || len(first.Properties()) != 1 {
		return nil
	}
	property := first.Properties()[0]
	if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
		return nil
	}
	if !ast.IsIdentifier(property.Name()) || property.Name().Text() != "where" {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	return property.Name()
}

// The load statement `const x = await repo.findOne({ where: W })` that matches the saving
// repository.
func loadOf(statement *ast.Node, name, repositoryText string) *model.EntityLoad {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	list := statement.AsVariableStatement().DeclarationList
	if list.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || tsx.DeclaredType(declarations[0]) != nil {
		return nil
	}
	declaration := declarations[0]
	if !ast.IsIdentifier(declaration.Name()) || declaration.Name().Text() != name || declaration.Initializer() == nil {
		return nil
	}
	awaited := skipOuterExpressions(tsx.Unreparse(declaration.Initializer()))
	if !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := skipOuterExpressions(tsx.Unreparse(awaited.Expression()))
	if !coresyntaxast.IsMemberCall(call) {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	method := callee.Name().Text()
	loadMethods := []string{"findOne", "findOneBy", "findOneOrFail", "findOneByOrFail"}
	if !slices.Contains(loadMethods, method) || tsx.Text(ast.GetSourceFileOfNode(call), tsx.Unreparse(callee.Expression())) != repositoryText {
		return nil
	}
	if where := whereOf(call); where != nil {
		return &model.EntityLoad{Statement: statement, Declaration: declaration, Method: method, Where: where}
	}
	return nil
}

// ContainerOf is containerOf.
func ContainerOf(node *ast.Node) *ast.Node {
	current := tsx.Parent(node)
	for tsx.Parent(current) != nil && !ast.IsFunctionLike(current) {
		current = tsx.Parent(current)
	}
	return current
}

// The purely syntactic shape of `const x = await repo.findOne(..); x.a = ..; await repo.save(x);`
// around a save call.
func loadThenSaveShape(call *ast.Node) *model.LoadThenSaveShape {
	callee := tsx.Unreparse(call.Expression())
	args := tsx.Arguments(call)
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "save" || len(args) != 1 {
		return nil
	}
	entity := tsx.Unreparse(args[0])
	repository := tsx.Unreparse(callee.Expression())
	if !ast.IsIdentifier(entity) || !isPlainReference(repository) {
		return nil
	}
	awaited := tsx.Parent(call)
	saveStatement := tsx.Parent(awaited)
	if !ast.IsAwaitExpression(awaited) || !ast.IsExpressionStatement(saveStatement) {
		return nil
	}
	block := tsx.Parent(saveStatement)
	if !ast.IsBlock(block) {
		return nil
	}
	statements := tsx.Statements(block)
	name := entity.Text()
	repositoryText := tsx.Text(ast.GetSourceFileOfNode(call), repository)
	steps := []model.UpdateStep{}
	guards := []model.IndexedNullGuard{}
	saveIndex := slices.Index(statements, saveStatement)
	for index := saveIndex - 1; index >= 0; index-- {
		statement := statements[index]
		if load := loadOf(statement, name, repositoryText); load != nil {
			used := len(steps) + len(guards) + 2
			if Mentions(ContainerOf(statement), name) != used {
				return nil
			}
			slices.Reverse(steps)
			slices.Reverse(guards)
			return &model.LoadThenSaveShape{
				EntityLoad: *load, RepositoryText: repositoryText, Name: name, SaveStatement: saveStatement,
				SaveIndex: saveIndex, LoadIndex: index, Statements: statements, Steps: steps, Guards: guards,
			}
		}
		step := StepOf(statement, name)
		var guard *model.NullGuard
		if step == nil {
			guard = NullGuardOf(statement, name)
		}
		if Mentions(statement, name) != 1 || (step == nil && guard == nil) {
			return nil
		}
		if step != nil {
			steps = append(steps, *step)
		} else {
			guards = append(guards, model.IndexedNullGuard{NullGuard: *guard, Index: index})
		}
	}
	return nil
}

func decoratorNames(member *ast.Node) []string {
	if !ast.CanHaveModifiers(member) || member.Modifiers() == nil {
		return nil
	}
	var names []string
	for _, modifier := range member.Modifiers().Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		expression := tsx.Unreparse(modifier.Expression())
		if ast.IsCallExpression(expression) {
			expression = tsx.Unreparse(expression.Expression())
		}
		name := expression
		if ast.IsPropertyAccessExpression(expression) {
			name = expression.Name()
		}
		if ast.IsIdentifier(name) {
			names = append(names, name.Text())
		}
	}
	return names
}

// The native checker adapter has no getNonNullableType, so `Entity | null` is narrowed by hand.
func withoutNullish(typ *checker.Type) *checker.Type {
	if !typ.IsUnion() {
		return typ
	}
	var nonNullish *checker.Type
	for _, member := range typ.Types() {
		if member.Flags()&(checker.TypeFlagsNull|checker.TypeFlagsUndefined) != 0 {
			continue
		}
		if nonNullish != nil {
			return typ
		}
		nonNullish = member
	}
	if nonNullish != nil {
		return nonNullish
	}
	return typ
}

// False when an update listener, version column or unresolvable ancestry means save() may do more
// than the assignments.
func plainEntityClass(entityType *checker.Type, typeChecker *checker.Checker) bool {
	visited := make(map[*ast.Node]bool)
	// Decorators that make save() do more than write the assigned columns.
	updateHookDecorators := []string{"BeforeUpdate", "AfterUpdate", "VersionColumn"}
	for symbol := entityType.Symbol(); symbol != nil; {
		current := symbol.ValueDeclaration
		if current == nil || visited[current] || !ast.IsClassDeclaration(current) {
			return false
		}
		visited[current] = true
		for _, member := range current.Members() {
			for _, decorator := range decoratorNames(member) {
				if slices.Contains(updateHookDecorators, decorator) {
					return false
				}
			}
		}
		inherited := ast.GetHeritageClause(current, ast.KindExtendsKeyword)
		if inherited == nil {
			return true
		}
		symbol = typeChecker.GetTypeAtLocation(inherited.AsHeritageClause().Types.Nodes[0]).Symbol()
	}
	return false
}

func isColumnProperty(access *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(access.Name())
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	return ast.IsPropertyDeclaration(declaration) && slices.Contains(decoratorNames(declaration), "Column")
}

func typeVariants(typ *checker.Type) []*checker.Type {
	if typ.IsUnion() {
		return typ.Types()
	}
	return []*checker.Type{typ}
}

func IsScalarValue(typ *checker.Type) bool {
	for _, variant := range typeVariants(typ) {
		if variant.Flags()&typeormUpdatesScalarFlags == 0 && (variant.Symbol() == nil || variant.Symbol().Name != "Date") {
			return false
		}
	}
	return true
}

func IsNumeric(typ *checker.Type) bool {
	for _, variant := range typeVariants(typ) {
		if variant.Flags()&checker.TypeFlagsNumberLike == 0 {
			return false
		}
	}
	return true
}

func stepAllowed(step model.UpdateStep, typeChecker *checker.Checker) bool {
	if !isColumnProperty(step.Access, typeChecker) {
		return false
	}
	if step.Kind == model.UpdateStepKindSet {
		return step.Value != nil && IsScalarValue(typeChecker.GetTypeAtLocation(step.Value))
	}
	return IsNumeric(typeChecker.GetTypeAtLocation(step.Access)) &&
		(step.Value == nil || IsNumeric(typeChecker.GetTypeAtLocation(step.Value)))
}

func listOf(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func replacementOf(shape *model.LoadThenSaveShape, whereText string) string {
	sets := jskit.NewSet[string]()
	var counters []model.UpdateStep
	for _, step := range shape.Steps {
		if step.Kind == model.UpdateStepKindSet {
			sets.Add(step.Field)
		} else {
			counters = append(counters, step)
		}
	}
	update := func(parts []string) string {
		return "`" + shape.RepositoryText + ".update(" + whereText + ", { " + strings.Join(parts, ", ") + " })`"
	}
	if len(counters) == 0 {
		return update(sets.Values()) + " is one UPDATE"
	}
	if sets.Len() == 0 && len(counters) == 1 {
		counter := counters[0]
		return "`" + shape.RepositoryText + "." + string(counter.Kind) + "(" + whereText + ", '" + counter.Field + "', ...)` is one atomic UPDATE"
	}
	// Multiple changes need one update, but the naming strategy and identifier quoting depend
	// on the database driver. Even a lowercase property like `order` may need quoting.
	return "one `" + shape.RepositoryText + ".update(" + whereText + ", { ... })` that sets every changed column, with SQL expressions for the counters, is one atomic UPDATE"
}

var whereWhitespace = jsre.MustCompile(`\s+`, "g")

// TypeormUpdatesCheck is check of typeorm-updates.ts. node is a CallExpression.
func TypeormUpdatesCheck(node *ast.Node, context *rule.Context) {
	callee := tsx.Unreparse(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "save" {
		return
	}
	shape := loadThenSaveShape(node)
	if shape == nil || len(shape.Steps) == 0 || enclosingIteration(node) {
		return
	}
	if !isPackageType(context, tsx.Unreparse(callee.Expression()), []string{"typeorm"}, []string{"Repository"}) {
		return
	}
	typeChecker := context.Checker
	if !plainEntityClass(withoutNullish(typeChecker.GetTypeAtLocation(shape.Declaration.Name())), typeChecker) {
		return
	}
	fields := jskit.NewSet[string]()
	raceNote := ""
	for _, step := range shape.Steps {
		if !stepAllowed(step, typeChecker) {
			return
		}
		fields.Add(step.Field)
		if step.Kind != model.UpdateStepKindSet {
			raceNote = " The `+=` on a loaded value can also lose concurrent updates; `increment()` is atomic."
		}
	}
	whereText := context.NodeText(shape.Where)
	printable := jskit.Length(whereText) <= maxWhereLength && !strings.Contains(whereText, "\n")
	if printable {
		whereText = whereWhitespace.Replace(whereText, func(*jsre.Match) string { return " " })
	} else {
		whereText = "where"
	}
	context.Report(callee.Name(), "typeorm-load-then-save",
		"`save("+shape.Name+")` after loading it only to change "+listOf(fields.Values())+" costs a SELECT, an UPDATE and a transaction; "+replacementOf(shape, whereText)+". Entity listeners and subscribers for update will not run, and @UpdateDateColumn is still set by update()."+raceNote, "", nil)
}
