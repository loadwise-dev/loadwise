package typeorm

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type updateStep struct {
	statement *ast.Node
	kind      string // "set", "increment", "decrement"
	access    *ast.Node
	field     string
	value     *ast.Node
}

type nullGuard struct {
	statement *ast.Node
	throws    bool
	index     int
}

type entityLoad struct {
	statement   *ast.Node
	declaration *ast.Node
	method      string
	where       *ast.Node
}

type loadThenSaveShape struct {
	entityLoad
	repositoryText string
	name           string
	saveStatement  *ast.Node
	saveIndex      int
	loadIndex      int
	statements     []*ast.Node
	steps          []updateStep
	guards         []nullGuard
}

var (
	loadMethods = jskit.NewSet("findOne", "findOneBy", "findOneOrFail", "findOneByOrFail")
	resultNames = []string{"result", "updateResult"}
)

const (
	uniqueKey         = "id"
	notFoundErrorName = "EntityNotFoundError"
	isNullName        = "IsNull"
	affectedNote      = "`affected` is not reported by every database driver; confirm yours returns it."
	splitNote         = "save() wrote every change in one UPDATE; these are separate statements and no longer atomic, so a failure between them leaves the earlier ones applied. Run them in one transaction if that matters."
)

func compoundKindOf(kind ast.Kind) string {
	switch kind {
	case ast.KindEqualsToken:
		return "set"
	case ast.KindPlusEqualsToken:
		return "increment"
	case ast.KindMinusEqualsToken:
		return "decrement"
	}
	return ""
}

func mentions(root *ast.Node, name string) int {
	count := 0
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil {
			return
		}
		if ast.IsIdentifier(node) && node.Text() == name {
			count++
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return count
}

func singleStatement(statement *ast.Node) *ast.Node {
	if ast.IsBlock(statement) {
		stmts := tsx.Statements(statement)
		if len(stmts) == 1 {
			return stmts[0]
		}
	}
	return statement
}

func nullGuardOf(statement *ast.Node, name string) *nullGuard {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return nil
	}
	cond := ast.SkipOuterExpressions(statement.AsIfStatement().Expression, ast.OEKAll)
	if !ast.IsPrefixUnaryExpression(cond) || cond.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return nil
	}
	operand := ast.SkipOuterExpressions(cond.AsPrefixUnaryExpression().Operand, ast.OEKAll)
	if !ast.IsIdentifier(operand) || operand.Text() != name {
		return nil
	}
	body := singleStatement(statement.AsIfStatement().ThenStatement)
	if ast.IsThrowStatement(body) {
		return &nullGuard{statement: statement, throws: true}
	}
	if ast.IsReturnStatement(body) {
		return &nullGuard{statement: statement, throws: false}
	}
	return nil
}

func propertyOf(target *ast.Node, name string) *ast.Node {
	if !ast.IsPropertyAccessExpression(target) || target.QuestionDotToken() != nil || !ast.IsIdentifier(target.Name()) {
		return nil
	}
	if ast.IsIdentifier(target.Expression()) && target.Expression().Text() == name {
		return target
	}
	return nil
}

func stepOf(statement *ast.Node, name string) *updateStep {
	if !ast.IsExpressionStatement(statement) {
		return nil
	}
	expr := ast.SkipOuterExpressions(statement.AsExpressionStatement().Expression, ast.OEKAll)
	if ast.IsBinaryExpression(expr) {
		bin := expr.AsBinaryExpression()
		kind := compoundKindOf(bin.OperatorToken.Kind)
		access := propertyOf(bin.Left, name)
		if kind == "" || access == nil || mentions(bin.Right, name) > 0 {
			return nil
		}
		return &updateStep{statement: statement, kind: kind, access: access, field: access.Name().Text(), value: bin.Right}
	}
	var operand *ast.Node
	var op ast.Kind
	if ast.IsPostfixUnaryExpression(expr) {
		operand = expr.AsPostfixUnaryExpression().Operand
		op = expr.AsPostfixUnaryExpression().Operator
	} else if ast.IsPrefixUnaryExpression(expr) {
		operand = expr.AsPrefixUnaryExpression().Operand
		op = expr.AsPrefixUnaryExpression().Operator
	} else {
		return nil
	}
	access := propertyOf(operand, name)
	kind := ""
	if op == ast.KindPlusPlusToken {
		kind = "increment"
	} else if op == ast.KindMinusMinusToken {
		kind = "decrement"
	}
	if kind == "" || access == nil {
		return nil
	}
	return &updateStep{statement: statement, kind: kind, access: access, field: access.Name().Text()}
}

func whereOf(call *ast.Node) *ast.Node {
	args := call.Arguments()
	if len(args) != 1 || args[0] == nil {
		return nil
	}
	first := args[0]
	if strings.HasPrefix(call.Expression().Name().Text(), "findOneBy") {
		return first
	}
	if !ast.IsObjectLiteralExpression(first) {
		return nil
	}
	props := first.AsObjectLiteralExpression().Properties.Nodes
	if len(props) != 1 {
		return nil
	}
	prop := props[0]
	if !ast.IsPropertyAssignment(prop) && !ast.IsShorthandPropertyAssignment(prop) {
		return nil
	}
	name := prop.Name()
	if name == nil || !ast.IsIdentifier(name) || name.Text() != "where" {
		return nil
	}
	if ast.IsPropertyAssignment(prop) {
		return prop.Initializer()
	}
	return name
}

func loadOf(source *ast.SourceFile, statement *ast.Node, name, repositoryText string) *entityLoad {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	declList := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList()
	if declList.Flags&ast.NodeFlagsConst == 0 || len(declList.Declarations.Nodes) != 1 {
		return nil
	}
	decl := declList.Declarations.Nodes[0]
	if decl.Type() != nil || !ast.IsIdentifier(decl.Name()) || decl.Name().Text() != name || decl.Initializer() == nil {
		return nil
	}
	awaited := ast.SkipOuterExpressions(decl.Initializer(), ast.OEKAll)
	if !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := ast.SkipOuterExpressions(awaited.AsAwaitExpression().Expression, ast.OEKAll)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil
	}
	method := call.Expression().Name().Text()
	if !loadMethods.Has(method) || fixkit.TextOf(source, call.Expression().Expression()) != repositoryText {
		return nil
	}
	where := whereOf(call)
	if where == nil {
		return nil
	}
	return &entityLoad{statement: statement, declaration: decl, method: method, where: where}
}

func containerOf(node *ast.Node) *ast.Node {
	current := tsx.Parent(node)
	for current != nil && tsx.Parent(current) != nil && !ast.IsFunctionLike(current) {
		current = tsx.Parent(current)
	}
	return current
}

func findLoadThenSaveShape(source *ast.SourceFile, call *ast.Node) *loadThenSaveShape {
	callee := call.Expression()
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "save" || len(call.Arguments()) != 1 {
		return nil
	}
	entity := call.Arguments()[0]
	if !ast.IsIdentifier(entity) || !fixkit.IsPlainReference(callee.Expression()) {
		return nil
	}
	awaited := tsx.Parent(call)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	saveStatement := tsx.Parent(awaited)
	if saveStatement == nil || !ast.IsExpressionStatement(saveStatement) {
		return nil
	}
	block := tsx.Parent(saveStatement)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	statements := tsx.Statements(block)
	saveIndex := slices.Index(statements, saveStatement)
	name := entity.Text()
	repositoryText := fixkit.TextOf(source, callee.Expression())
	var steps []updateStep
	var guards []nullGuard
	for index := saveIndex - 1; index >= 0; index-- {
		statement := statements[index]
		if load := loadOf(source, statement, name, repositoryText); load != nil {
			used := len(steps) + len(guards) + 2
			if mentions(containerOf(statement), name) != used {
				return nil
			}
			slices.Reverse(steps)
			slices.Reverse(guards)
			return &loadThenSaveShape{
				entityLoad:     *load,
				repositoryText: repositoryText,
				name:           name,
				saveStatement:  saveStatement,
				saveIndex:      saveIndex,
				loadIndex:      index,
				statements:     statements,
				steps:          steps,
				guards:         guards,
			}
		}
		step := stepOf(statement, name)
		var guard *nullGuard
		if step == nil {
			guard = nullGuardOf(statement, name)
		}
		if mentions(statement, name) != 1 || (step == nil && guard == nil) {
			return nil
		}
		if step != nil {
			steps = append(steps, *step)
		} else {
			guard.index = index
			guards = append(guards, *guard)
		}
	}
	return nil
}

func isSimpleWhere(source *ast.SourceFile, where *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(where) || strings.Contains(fixkit.TextOf(source, where), "\n") {
		return false
	}
	props := where.AsObjectLiteralExpression().Properties.Nodes
	hasID := false
	for _, prop := range props {
		if prop.Name() != nil && fixkit.TextOf(source, prop.Name()) == uniqueKey {
			hasID = true
		}
		if ast.IsShorthandPropertyAssignment(prop) {
			continue
		}
		if !ast.IsPropertyAssignment(prop) || !ast.IsIdentifier(prop.Name()) ||
			ast.IsObjectLiteralExpression(prop.Initializer()) || ast.IsArrayLiteralExpression(prop.Initializer()) {
			return false
		}
	}
	return hasID
}

func plannedStatements(source *ast.SourceFile, shape *loadThenSaveShape, whereText string) []string {
	receiver := "await " + shape.repositoryText
	var calls []string
	for _, step := range shape.steps {
		if step.kind == "set" {
			continue
		}
		valText := "1"
		if step.value != nil {
			valText = fixkit.TextOf(source, step.value)
		}
		calls = append(calls, receiver+"."+step.kind+"("+whereText+", '"+step.field+"', "+valText+")")
	}
	var assignments []string
	for _, step := range shape.steps {
		if step.kind != "set" {
			continue
		}
		valText := ""
		if step.value != nil {
			valText = fixkit.TextOf(source, step.value)
		}
		if valText == step.field {
			assignments = append(assignments, valText)
		} else {
			assignments = append(assignments, step.field+": "+valText)
		}
	}
	if len(assignments) > 0 {
		calls = append(calls, receiver+".update("+whereText+", { "+strings.Join(assignments, ", ")+" })")
	}
	return calls
}

func hasNewlineOrDuplicate(source *ast.SourceFile, shape *loadThenSaveShape) bool {
	seen := jskit.NewSet[string]()
	for _, step := range shape.steps {
		if seen.Has(step.field) {
			return true
		}
		seen.Add(step.field)
		if step.value != nil && strings.Contains(fixkit.TextOf(source, step.value), "\n") {
			return true
		}
	}
	return false
}

func freeResultName(shape *loadThenSaveShape) string {
	container := tsx.Parent(shape.saveStatement)
	for container != nil && tsx.Parent(container) != nil && !ast.IsFunctionLike(container) {
		container = tsx.Parent(container)
	}
	for _, candidate := range resultNames {
		if mentions(container, candidate) == 0 {
			return candidate
		}
	}
	return ""
}

func declaredEntity(source *ast.SourceFile, declaration *ast.Node) string {
	typ := declaration.Type()
	if typ != nil && ast.IsTypeReferenceNode(typ) && fixkit.TextOf(source, typ.AsTypeReferenceNode().TypeName) == "Repository" {
		if typeArgs := typ.AsTypeReferenceNode().TypeArguments; typeArgs != nil && len(typeArgs.Nodes) > 0 {
			arg := typeArgs.Nodes[0]
			if ast.IsTypeReferenceNode(arg) && ast.IsIdentifier(arg.AsTypeReferenceNode().TypeName) {
				return fixkit.TextOf(source, arg)
			}
		}
	}
	for _, dec := range declaration.ModifierNodes() {
		if !ast.IsDecorator(dec) {
			continue
		}
		expr := dec.AsDecorator().Expression
		if ast.IsCallExpression(expr) && fixkit.TextOf(source, expr.Expression()) == "InjectRepository" {
			args := expr.Arguments()
			if len(args) > 0 && ast.IsIdentifier(args[0]) {
				return args[0].Text()
			}
		}
	}
	init := declaration.Initializer()
	if init != nil && ast.IsAwaitExpression(init) {
		init = init.AsAwaitExpression().Expression
	}
	if init != nil && ast.IsCallExpression(init) && ast.IsPropertyAccessExpression(init.Expression()) {
		args := init.Arguments()
		if init.Expression().Name().Text() == "getRepository" && len(args) > 0 && ast.IsIdentifier(args[0]) {
			return args[0].Text()
		}
	}
	return ""
}

func repositoryEntity(repositoryText string, sourceFile *ast.SourceFile) string {
	parts := strings.Split(repositoryText, ".")
	name := parts[len(parts)-1]
	entity := ""
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil {
			return
		}
		if (ast.IsPropertyDeclaration(node) || ast.IsParameterDeclaration(node) || ast.IsVariableDeclaration(node)) &&
			node.Name() != nil && fixkit.TextOf(sourceFile, node.Name()) == name && entity == "" {
			entity = declaredEntity(sourceFile, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	return entity
}

func typeormImport(sourceFile *ast.SourceFile, name string) ([]sitefix.Edit, bool) {
	var decl *ast.Node
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		imp := stmt.AsImportDeclaration()
		if !ast.IsStringLiteral(imp.ModuleSpecifier) || imp.ModuleSpecifier.Text() != "typeorm" || imp.ImportClause == nil {
			continue
		}
		clause := imp.ImportClause.AsImportClause()
		if clause.IsTypeOnly() || clause.NamedBindings == nil || !ast.IsNamedImports(clause.NamedBindings) {
			continue
		}
		decl = stmt
		break
	}
	if decl == nil {
		return nil, false
	}
	elements := decl.AsImportDeclaration().ImportClause.AsImportClause().NamedBindings.AsNamedImports().Elements.Nodes
	for _, elem := range elements {
		spec := elem.AsImportSpecifier()
		if spec.Name().Text() == name && spec.PropertyName == nil {
			return nil, true
		}
	}
	if fixkit.NameTaken(sourceFile, name) || len(elements) == 0 {
		return nil, false
	}
	last := elements[len(elements)-1]
	return []sitefix.Edit{{Start: last.End(), End: last.End(), NewText: ", " + name}}, true
}

func decoratorCalled(member *ast.Node, name string) bool {
	for _, mod := range member.ModifierNodes() {
		if !ast.IsDecorator(mod) {
			continue
		}
		expr := mod.AsDecorator().Expression
		if ast.IsCallExpression(expr) {
			expr = expr.Expression()
		}
		if ast.IsIdentifier(expr) && expr.Text() == name {
			return true
		}
	}
	return false
}

// softDeleteColumn checks only classes declared in the same source file (cross-file entity
// resolution via tsconfig requires TS's module resolver). Returns (col, true) when known,
// ("", false) when unknown or unresolved.
func localSoftDeleteColumn(sourceFile *ast.SourceFile, className string) (string, bool) {
	var klass *ast.Node
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsClassDeclaration(stmt) && stmt.Name() != nil && stmt.Name().Text() == className {
			klass = stmt
			break
		}
	}
	if klass == nil {
		return "", false
	}
	visited := jskit.NewSet[string]()
	current := klass
	for hops := 6; current != nil && hops > 0; hops-- {
		if current.Name() != nil {
			if visited.Has(current.Name().Text()) {
				return "", false
			}
			visited.Add(current.Name().Text())
		}
		for _, member := range current.Members() {
			if ast.IsPropertyDeclaration(member) && ast.IsIdentifier(member.Name()) && decoratorCalled(member, "DeleteDateColumn") {
				return member.Name().Text(), true
			}
		}
		var baseName string
		hasExtends := false
		for _, clause := range current.AsClassDeclaration().HeritageClauses.Nodes {
			if clause.AsHeritageClause().Token == ast.KindExtendsKeyword {
				hasExtends = true
				types := clause.AsHeritageClause().Types.Nodes
				if len(types) == 0 || !ast.IsIdentifier(types[0].Expression()) {
					return "", false
				}
				baseName = types[0].Expression().Text()
				break
			}
		}
		if !hasExtends {
			return "", true
		}
		var next *ast.Node
		for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
			if ast.IsClassDeclaration(stmt) && stmt.Name() != nil && stmt.Name().Text() == baseName {
				next = stmt
				break
			}
		}
		current = next
	}
	return "", false
}

type liveRowsWhere struct {
	text   string
	edits  []sitefix.Edit
	column string
}

func computeLiveRowsWhere(shape *loadThenSaveShape, where *ast.Node, sourceFile *ast.SourceFile) *liveRowsWhere {
	entity := repositoryEntity(shape.repositoryText, sourceFile)
	if entity == "" {
		return nil
	}
	column, known := localSoftDeleteColumn(sourceFile, entity)
	if !known {
		return nil
	}
	whereText := fixkit.TextOf(sourceFile, where)
	if column == "" {
		return &liveRowsWhere{text: whereText}
	}
	for _, prop := range where.AsObjectLiteralExpression().Properties.Nodes {
		if prop.Name() != nil && fixkit.TextOf(sourceFile, prop.Name()) == column {
			return nil
		}
	}
	edits, ok := typeormImport(sourceFile, isNullName)
	if !ok {
		return nil
	}
	inner := whereText
	if len(inner) >= 2 {
		inner = strings.TrimSpace(inner[1 : len(inner)-1])
	}
	comma := ","
	if where.AsObjectLiteralExpression().Properties.HasTrailingComma() {
		comma = ""
	}
	return &liveRowsWhere{
		text:   "{ " + inner + comma + " " + column + ": " + isNullName + "() }",
		edits:  edits,
		column: column,
	}
}

type affectedGuardInfo struct {
	result      string
	failure     string
	importEdits []sitefix.Edit
}

func computeAffectedGuard(shape *loadThenSaveShape, sourceFile *ast.SourceFile, orFail bool) *affectedGuardInfo {
	if !orFail {
		if len(shape.guards) != 1 || !shape.guards[0].throws || shape.guards[0].index != shape.loadIndex+1 {
			return nil
		}
	}
	result := freeResultName(shape)
	if result == "" {
		return nil
	}
	if !orFail {
		return &affectedGuardInfo{
			result:  result,
			failure: fixkit.TextOf(sourceFile, shape.guards[0].statement.AsIfStatement().ThenStatement),
		}
	}
	entity := repositoryEntity(shape.repositoryText, sourceFile)
	importEdits, ok := typeormImport(sourceFile, notFoundErrorName)
	if entity == "" || !ok {
		return nil
	}
	failure := "throw new " + notFoundErrorName + "(" + entity + ", " + fixkit.TextOf(sourceFile, shape.where) + ");"
	return &affectedGuardInfo{result: result, failure: failure, importEdits: importEdits}
}

func loadThenSaveFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	text := sourceFile.Text()
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	shape := findLoadThenSaveShape(sourceFile, call)
	if shape == nil || len(shape.steps) == 0 {
		return nil
	}
	if !isSimpleWhere(sourceFile, shape.where) {
		return nil
	}
	orFail := strings.HasSuffix(shape.method, "OrFail")
	if (orFail && len(shape.guards) > 0) || hasNewlineOrDuplicate(sourceFile, shape) {
		return nil
	}
	whereText := fixkit.TextOf(sourceFile, shape.where)
	firstStep := shape.steps[0].statement
	firstStepIdx := slices.Index(shape.statements, firstStep)
	for _, g := range shape.guards {
		if g.index >= firstStepIdx {
			return nil
		}
	}
	guard := computeAffectedGuard(shape, sourceFile, orFail)
	if orFail && guard == nil {
		return nil
	}
	rewriteFrom := shape.statement
	if len(shape.guards) > 0 && guard == nil {
		rewriteFrom = firstStep
	}
	var updateWhere *liveRowsWhere
	if rewriteFrom == shape.statement {
		updateWhere = computeLiveRowsWhere(shape, shape.where, sourceFile)
	} else {
		updateWhere = &liveRowsWhere{text: whereText}
	}
	if updateWhere == nil {
		return nil
	}
	start := fixkit.Start(sourceFile, rewriteFrom)
	end := shape.saveStatement.End()
	replaced := text[start:end]
	if strings.Contains(replaced, "//") || strings.Contains(replaced, "/*") {
		return nil
	}
	planned := plannedStatements(sourceFile, shape, updateWhere.text)
	lines := make([]string, len(planned))
	for i, stmt := range planned {
		lines[i] = stmt + ";"
	}
	split := len(lines) > 1
	if guard != nil {
		lines[0] = "const " + guard.result + " = " + lines[0]
		updated := make([]string, 0, len(lines)+1)
		updated = append(updated, lines[0], "if (!"+guard.result+".affected) "+guard.failure)
		updated = append(updated, lines[1:]...)
		lines = updated
	}
	indentation := fixkit.IndentationAt(text, start)
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	edits := []sitefix.Edit{{Start: start, End: end, NewText: strings.Join(lines, eol+indentation)}}
	var addedImports []sitefix.Edit
	if guard != nil {
		addedImports = append(addedImports, guard.importEdits...)
	}
	addedImports = append(addedImports, updateWhere.edits...)
	if len(addedImports) > 0 {
		var merged strings.Builder
		for _, e := range addedImports {
			merged.WriteString(e.NewText)
		}
		edits = append(edits, sitefix.Edit{Start: addedImports[0].Start, End: addedImports[0].End, NewText: merged.String()})
	}
	fix := &sitefix.Result{Edits: edits}
	var notes []string
	if split {
		fix.RequiresReview = true
		notes = append(notes, splitNote)
	}
	if guard != nil {
		notes = append(notes, affectedNote)
	}
	if updateWhere.column != "" {
		notes = append(notes, "`"+updateWhere.column+": "+isNullName+"()` keeps soft-deleted rows out, as the lookup did.")
	}
	if len(notes) > 0 {
		fix.Note = strings.Join(notes, " ")
	}
	return fix
}
