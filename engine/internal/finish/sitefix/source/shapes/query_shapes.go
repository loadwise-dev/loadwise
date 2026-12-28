package shapes

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Fixes orm-cartesian-include, redis-incr-then-expire and retry-without-backoff.

const (
	typeormNote       = "`relationLoadStrategy: 'query'` loads each relation in its own query instead of one joined result; check code that relies on the order of the related rows."
	sequelizeNote     = "`separate: true` loads each listed hasMany association in its own query; it needs the parent primary key and the foreign key in the selected attributes, and `limit`/`order` on the include then apply per query."
	multiNote         = "Both commands now run in one MULTI transaction and one round trip. Check how the caller handles a failed command, which `exec()` now reports."
	assignedMultiNote = multiNote + " With ioredis the counter comes from the first `[error, value]` pair. The edit throws on a WATCH abort or either command error. Redis can still apply the expiry if the increment fails."
	loopBackoffNote   = "Waits with exponential backoff and jitter after each failed attempt, also after the last one; tune the base delay for this service."
	axiosRetryNote    = "axios-retry now waits exponentially longer between attempts (with jitter) instead of 0 ms."
	maxRetryAttempts  = 24
)

var (
	typeormFindMethods             = map[string]bool{"find": true, "findOne": true, "findOneOrFail": true, "findAndCount": true}
	sequelizeFindMethods           = map[string]int{"findAll": 0, "findOne": 0, "findAndCountAll": 0, "findByPk": 1}
	sequelizeAssociationKinds      = map[string]bool{"hasMany": true, "hasOne": true, "belongsTo": true, "belongsToMany": true}
	sequelizeAssociationDecorators = map[string]string{
		"HasMany": "hasMany", "HasOne": "hasOne", "BelongsTo": "belongsTo", "BelongsToMany": "belongsToMany",
	}
	moduleExtensions  = []string{".ts", ".tsx", ".js", ".mts", ".cts", ".mjs", ".cjs", "/index.ts", "/index.js"}
	counterCommands   = map[string]bool{"incr": true, "incrby": true}
	expireCommands    = map[string]bool{"expire": true, "pexpire": true, "expireat": true, "pexpireat": true}
	nodeRedisPackages = map[string]bool{"redis": true, "@redis/client": true}
	logCalleeRe       = jsre.MustCompile(`(^|\.)(console|logger|log)\.\w+$`, "i")
	stripJsExtRe      = jsre.MustCompile(`\.[cm]?js$`, "")
)

func propNameOf(prop *ast.Node) (string, bool) {
	name := prop.Name()
	if name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) {
		return name.Text(), true
	}
	return "", false
}

func propNamed(literal *ast.Node, name string) *ast.Node {
	for _, prop := range literal.AsObjectLiteralExpression().Properties.Nodes {
		if k, ok := propNameOf(prop); ok && k == name {
			return prop
		}
	}
	return nil
}

func stringValueOf(node *ast.Node) (string, bool) {
	if node == nil {
		return "", false
	}
	val := ast.SkipOuterExpressions(node, ast.OEKAll)
	if val != nil && ast.IsStringLiteralLike(val) {
		return val.Text(), true
	}
	return "", false
}

func hasNonAssignmentProp(literal *ast.Node) bool {
	for _, prop := range literal.AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(prop) {
			return true
		}
	}
	return false
}

func methodCallOf(node *ast.Node) *ast.Node {
	call := fixkit.CalleeCall(node)
	if call != nil && ast.IsPropertyAccessExpression(call.Expression()) {
		return call
	}
	return nil
}

func finishedShape(edits []sitefix.Edit, note string) *sitefix.Result {
	return &sitefix.Result{Edits: edits, Note: note, RequiresReview: true}
}

func lineBreakOf(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// --- orm-cartesian-include ---

type association struct {
	parent string
	model  string
	kind   string
	as     string
}

type includeEntry struct {
	model    string
	alias    string
	literal  *ast.Node
	separate bool
}

func typeormCartesianFix(source *ast.SourceFile, call *ast.Node) *sitefix.Result {
	if !typeormFindMethods[call.Expression().Name().Text()] {
		return nil
	}
	var options *ast.Node
	for _, arg := range call.Arguments() {
		unwrapped := ast.SkipOuterExpressions(arg, ast.OEKAll)
		if unwrapped != nil && ast.IsObjectLiteralExpression(unwrapped) && propNamed(unwrapped, "relations") != nil {
			options = unwrapped
			break
		}
	}
	if options == nil || hasNonAssignmentProp(options) || propNamed(options, "relationLoadStrategy") != nil {
		return nil
	}
	return finishedShape([]sitefix.Edit{fixkit.AddProperty(source, options, "relationLoadStrategy: 'query'")}, typeormNote)
}

func associationFiles(source *ast.SourceFile, absFileName string, load sitefix.Loader) []*ast.SourceFile {
	files := []*ast.SourceFile{source}
	if load == nil {
		return files
	}
	dir := filepath.Dir(absFileName)
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		imp := stmt.AsImportDeclaration()
		if !ast.IsStringLiteral(imp.ModuleSpecifier) {
			continue
		}
		spec := imp.ModuleSpecifier.Text()
		if !strings.HasPrefix(spec, ".") {
			continue
		}
		base := filepath.Join(dir, stripJsExtRe.Replace(spec, func(*jsre.Match) string { return "" }))
		for _, ext := range moduleExtensions {
			if entry := load.Load(base + ext); entry != nil && entry.Source != nil {
				files = append(files, entry.Source)
				break
			}
		}
	}
	return files
}

func decoratedAssociation(prop *ast.Node) (association, bool) {
	for _, dec := range decoratorsOf(prop) {
		if !ast.IsCallExpression(dec.Expression()) {
			continue
		}
		call := dec.Expression()
		if !ast.IsIdentifier(call.Expression()) {
			continue
		}
		kind, ok := sequelizeAssociationDecorators[call.Expression().Text()]
		if !ok {
			continue
		}
		var target *ast.Node
		args := call.Arguments()
		if len(args) > 0 && ast.IsArrowFunction(args[0]) && !ast.IsBlock(args[0].Body()) {
			target = args[0].Body()
		}
		model := ""
		if target != nil && ast.IsIdentifier(target) {
			model = target.Text()
		}
		as, _ := propNameOf(prop)
		return association{model: model, kind: kind, as: as}, true
	}
	return association{}, false
}

// associationAlias is the `as` option of an association call, or "".
func associationAlias(args []*ast.Node) string {
	if len(args) <= 1 {
		return ""
	}
	lit := ast.SkipOuterExpressions(args[1], ast.OEKAll)
	if lit == nil || !ast.IsObjectLiteralExpression(lit) {
		return ""
	}
	alias := propNamed(lit, "as")
	if alias == nil || !ast.IsPropertyAssignment(alias) {
		return ""
	}
	as, _ := stringValueOf(alias.Initializer())
	return as
}

func associationsIn(source *ast.SourceFile) []association {
	var found []association
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) {
			kind := node.Expression().Name().Text()
			args := node.Arguments()
			if sequelizeAssociationKinds[kind] && ast.IsIdentifier(node.Expression().Expression()) && len(args) > 0 {
				model := ""
				if ast.IsIdentifier(args[0]) {
					model = args[0].Text()
				}
				as := associationAlias(args)
				found = append(found, association{
					parent: node.Expression().Expression().Text(),
					model:  model,
					kind:   kind,
					as:     as,
				})
			}
		}
		if ast.IsPropertyDeclaration(node) && tsx.Parent(node) != nil && ast.IsClassDeclaration(tsx.Parent(node)) && tsx.Parent(node).Name() != nil {
			if assoc, ok := decoratedAssociation(node); ok {
				assoc.parent = tsx.Parent(node).Name().Text()
				found = append(found, assoc)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	return found
}

func parseIncludeEntry(element *ast.Node) (includeEntry, bool) {
	val := ast.SkipOuterExpressions(element, ast.OEKAll)
	if ast.IsIdentifier(val) {
		return includeEntry{model: val.Text()}, true
	}
	if !ast.IsObjectLiteralExpression(val) || hasNonAssignmentProp(val) || propNamed(val, "include") != nil {
		return includeEntry{}, false
	}
	modelProp := propNamed(val, "model")
	aliasProp := propNamed(val, "as")
	if aliasProp == nil {
		aliasProp = propNamed(val, "association")
	}
	modelName := ""
	if modelProp != nil {
		if !ast.IsPropertyAssignment(modelProp) || !ast.IsIdentifier(modelProp.Initializer()) {
			return includeEntry{}, false
		}
		modelName = modelProp.Initializer().Text()
	}
	alias := ""
	if aliasProp != nil && ast.IsPropertyAssignment(aliasProp) {
		alias, _ = stringValueOf(aliasProp.Initializer())
	}
	separate := false
	if sep := propNamed(val, "separate"); sep != nil && ast.IsPropertyAssignment(sep) && sep.Initializer().Kind == ast.KindTrueKeyword {
		separate = true
	}
	return includeEntry{model: modelName, alias: alias, literal: val, separate: separate}, true
}

func isHasMany(entry includeEntry, parent string, associations []association) bool {
	if entry.model == "" && entry.alias == "" {
		return false
	}
	matched := 0
	for _, a := range associations {
		if a.parent != parent {
			continue
		}
		nameMatch := false
		if entry.alias != "" {
			nameMatch = a.as == entry.alias
		} else {
			nameMatch = a.model == entry.model
		}
		if !nameMatch {
			continue
		}
		if entry.model != "" && a.model != "" && a.model != entry.model {
			continue
		}
		if a.kind != "hasMany" {
			return false
		}
		matched++
	}
	return matched > 0
}

func sequelizeCartesianFix(call *ast.Node, input sitefix.Input) *sitefix.Result {
	source := input.File.Source
	optIdx, ok := sequelizeFindMethods[call.Expression().Name().Text()]
	if !ok {
		return nil
	}
	args := call.Arguments()
	if optIdx >= len(args) {
		return nil
	}
	options := ast.SkipOuterExpressions(args[optIdx], ast.OEKAll)
	parent := ast.SkipOuterExpressions(call.Expression().Expression(), ast.OEKAll)
	if options == nil || !ast.IsObjectLiteralExpression(options) || parent == nil || !ast.IsIdentifier(parent) {
		return nil
	}
	if hasNonAssignmentProp(options) || propNamed(options, "attributes") != nil {
		return nil
	}
	inc := propNamed(options, "include")
	if inc == nil || !ast.IsPropertyAssignment(inc) {
		return nil
	}
	list := ast.SkipOuterExpressions(inc.Initializer(), ast.OEKAll)
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	type pair struct {
		elem  *ast.Node
		entry includeEntry
	}
	var entries []pair
	for _, elem := range list.AsArrayLiteralExpression().Elements.Nodes {
		e, ok := parseIncludeEntry(elem)
		if !ok {
			return nil
		}
		entries = append(entries, pair{elem: elem, entry: e})
	}
	var associations []association
	for _, f := range associationFiles(source, input.File.Absolute, input.Load) {
		associations = append(associations, associationsIn(f)...)
	}
	var hasMany []pair
	for _, p := range entries {
		if !p.entry.separate && isHasMany(p.entry, parent.Text(), associations) {
			hasMany = append(hasMany, p)
		}
	}
	if len(hasMany) < 2 {
		return nil
	}
	edits := make([]sitefix.Edit, 0, len(hasMany)-1)
	for _, p := range hasMany[1:] {
		if p.entry.literal != nil {
			edits = append(edits, fixkit.AddProperty(source, p.entry.literal, "separate: true"))
		} else {
			edits = append(edits, fixkit.ReplaceNode(source, p.elem, "{ model: "+p.entry.model+", separate: true }"))
		}
	}
	return finishedShape(edits, sequelizeNote)
}

func cartesianIncludeFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	call := methodCallOf(input.Node)
	if call == nil {
		return nil
	}
	if strings.Contains(input.Finding.Str("message"), "separate: true") {
		if _, ok := sequelizeFindMethods[call.Expression().Name().Text()]; ok {
			return sequelizeCartesianFix(call, input)
		}
		return nil
	}
	return typeormCartesianFix(input.File.Source, call)
}

// --- redis-incr-then-expire ---

func importsPackage(source *ast.SourceFile, packages map[string]bool) bool {
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if ast.IsImportDeclaration(stmt) {
			spec := stmt.AsImportDeclaration().ModuleSpecifier
			if ast.IsStringLiteral(spec) && packages[spec.Text()] {
				return true
			}
		}
	}
	return false
}

func awaitedMethodCall(expr *ast.Node) *ast.Node {
	if expr == nil {
		return nil
	}
	awaited := ast.SkipOuterExpressions(expr, ast.OEKAll)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := ast.SkipOuterExpressions(awaited.Expression(), ast.OEKAll)
	if call != nil && ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) {
		return call
	}
	return nil
}

func nextStatementOf(stmt *ast.Node) *ast.Node {
	parent := tsx.Parent(stmt)
	if parent == nil || !fixkit.IsStatementList(parent) {
		return nil
	}
	stmts := tsx.Statements(parent)
	idx := slices.Index(stmts, stmt)
	if idx < 0 || idx+1 >= len(stmts) {
		return nil
	}
	return stmts[idx+1]
}

func adjacentExpire(source *ast.SourceFile, stmt *ast.Node, counter *ast.Node) (*ast.Node, *ast.Node) {
	next := nextStatementOf(stmt)
	if next == nil || !ast.IsExpressionStatement(next) {
		return nil, nil
	}
	expire := awaitedMethodCall(next.Expression())
	if expire == nil || !expireCommands[strings.ToLower(expire.Expression().Name().Text())] {
		return nil, nil
	}
	if fixkit.TextOf(source, expire.Expression().Expression()) != fixkit.TextOf(source, counter.Expression().Expression()) {
		return nil, nil
	}
	cArgs := counter.Arguments()
	eArgs := expire.Arguments()
	if len(cArgs) == 0 || len(eArgs) == 0 || fixkit.TextOf(source, eArgs[0]) != fixkit.TextOf(source, cArgs[0]) {
		return nil, nil
	}
	return next, expire
}

func multiText(source *ast.SourceFile, counter *ast.Node, expire *ast.Node) string {
	cmd := func(call *ast.Node) string {
		args := call.Arguments()
		texts := make([]string, len(args))
		for i, a := range args {
			texts[i] = fixkit.TextOf(source, a)
		}
		return call.Expression().Name().Text() + "(" + strings.Join(texts, ", ") + ")"
	}
	return "await " + fixkit.TextOf(source, counter.Expression().Expression()) + ".multi()." + cmd(counter) + "." + cmd(expire) + ".exec();"
}

func incrThenExpireFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	counter := methodCallOf(input.Node)
	if counter == nil || !counterCommands[strings.ToLower(counter.Expression().Name().Text())] || len(counter.Arguments()) == 0 {
		return nil
	}
	stmt := fixkit.EnclosingStatement(counter)
	if stmt == nil {
		return nil
	}
	if ast.IsExpressionStatement(stmt) {
		if awaitedMethodCall(stmt.Expression()) != counter {
			return nil
		}
		expStmt, expCall := adjacentExpire(source, stmt, counter)
		if expStmt == nil || fixkit.HasCommentBetween(source.Text(), fixkit.Start(source, stmt), expStmt.End()) {
			return nil
		}
		return finishedShape([]sitefix.Edit{{
			Start:   fixkit.Start(source, stmt),
			End:     expStmt.End(),
			NewText: multiText(source, counter, expCall),
		}}, multiNote)
	}
	// Assigned counter (ioredis only)
	if !ast.IsVariableStatement(stmt) {
		return nil
	}
	list := stmt.AsVariableStatement().DeclarationList
	decls := list.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 || (stmt.Modifiers() != nil && len(stmt.Modifiers().Nodes) > 0) {
		return nil
	}
	if !importsPackage(source, map[string]bool{"ioredis": true}) || importsPackage(source, nodeRedisPackages) {
		return nil
	}
	decl := decls[0]
	if !ast.IsIdentifier(decl.Name()) || tsx.DeclaredType(decl) != nil || awaitedMethodCall(decl.Initializer()) != counter {
		return nil
	}
	expStmt, expCall := adjacentExpire(source, stmt, counter)
	if expStmt == nil || fixkit.MentionsIdentifier(expCall, decl.Name().Text()) ||
		fixkit.HasCommentBetween(source.Text(), fixkit.Start(source, stmt), expStmt.End()) {
		return nil
	}
	replies, ok1 := fixkit.FreshName(source, "counterReplies", nil)
	failure, ok2 := fixkit.FreshName(source, "counterError", nil)
	if !ok1 || !ok2 {
		return nil
	}
	kw := "let"
	if list.Flags&ast.NodeFlagsConst != 0 {
		kw = "const"
	}
	text := source.Text()
	start := fixkit.Start(source, stmt)
	lines := []string{
		"const " + replies + " = " + multiText(source, counter, expCall),
		"if (!" + replies + ") throw new Error('Redis counter transaction aborted');",
		"const " + failure + " = " + replies + "[0]?.[0] ?? " + replies + "[1]?.[0];",
		"if (" + failure + ") throw " + failure + ";",
		kw + " " + decl.Name().Text() + " = Number(" + replies + "[0]?.[1]);",
	}
	return finishedShape([]sitefix.Edit{{
		Start:   start,
		End:     expStmt.End(),
		NewText: strings.Join(lines, lineBreakOf(text)+fixkit.IndentationAt(text, start)),
	}}, assignedMultiNote)
}

// --- retry-without-backoff ---

func loopCounterOf(source *ast.SourceFile, loop *ast.Node) string {
	init := loop.AsForStatement().Initializer
	if init == nil || !ast.IsVariableDeclarationList(init) {
		return ""
	}
	decls := init.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 {
		return ""
	}
	decl := decls[0]
	if !ast.IsIdentifier(decl.Name()) || decl.Initializer() == nil || !ast.IsNumericLiteral(decl.Initializer()) || decl.Initializer().Text() != "0" {
		return ""
	}
	name := decl.Name().Text()
	cond := loop.AsForStatement().Condition
	if cond == nil || !ast.IsBinaryExpression(cond) {
		return ""
	}
	bin := cond.AsBinaryExpression()
	if bin.OperatorToken.Kind != ast.KindLessThanToken || !ast.IsNumericLiteral(bin.Right) {
		return ""
	}
	limit, err := strconv.ParseFloat(bin.Right.Text(), 64)
	if err != nil || limit > maxRetryAttempts || fixkit.TextOf(source, bin.Left) != name {
		return ""
	}
	inc := loop.AsForStatement().Incrementor
	if inc == nil {
		return ""
	}
	var op ast.Kind
	var operand *ast.Node
	if ast.IsPrefixUnaryExpression(inc) {
		op = inc.AsPrefixUnaryExpression().Operator
		operand = inc.AsPrefixUnaryExpression().Operand
	} else if ast.IsPostfixUnaryExpression(inc) {
		op = inc.AsPostfixUnaryExpression().Operator
		operand = inc.AsPostfixUnaryExpression().Operand
	} else {
		return ""
	}
	if op != ast.KindPlusPlusToken || fixkit.TextOf(source, operand) != name {
		return ""
	}
	return name
}

func isLogStmt(source *ast.SourceFile, stmt *ast.Node) bool {
	if !ast.IsExpressionStatement(stmt) {
		return false
	}
	call := ast.SkipOuterExpressions(stmt.Expression(), ast.OEKAll)
	return call != nil && ast.IsCallExpression(call) && logCalleeRe.Test(fixkit.TextOf(source, call.Expression()))
}

func isAxiosRetryDefaultImport(id *ast.Node, source *ast.SourceFile) bool {
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		imp := stmt.AsImportDeclaration()
		if ast.IsStringLiteral(imp.ModuleSpecifier) && imp.ModuleSpecifier.Text() == "axios-retry" &&
			imp.ImportClause != nil && imp.ImportClause.Name() != nil && imp.ImportClause.Name().Text() == id.Text() {
			return true
		}
	}
	return false
}

// appendedBackoff puts the wait after the last statement of the catch block, keeping the block's layout.
func appendedBackoff(source *ast.SourceFile, text string, block *ast.Node, line string) sitefix.Edit {
	closing := block.End() - 1
	allStmts := tsx.Statements(block)
	var last *ast.Node
	if len(allStmts) > 0 {
		last = allStmts[len(allStmts)-1]
	}
	if last != nil && strings.Contains(text[last.End():closing], "\n") {
		return sitefix.Edit{Start: last.End(), End: last.End(), NewText: "\n" + fixkit.IndentationAt(text, fixkit.Start(source, last)) + line}
	}
	start := fixkit.Start(source, block) + 1
	if last != nil {
		start = last.End()
	}
	trailing := text[start:closing]
	if last == nil && strings.Contains(trailing, "\n") {
		return sitefix.Edit{Start: closing, End: closing, NewText: "  " + line + "\n" + fixkit.IndentationAt(text, closing)}
	}
	sep := " "
	if last != nil && text[start-1] != ';' {
		sep = "; "
	}
	suffix := ""
	if trailing == "" {
		suffix = " "
	}
	return sitefix.Edit{Start: start, End: start, NewText: sep + line + suffix}
}

func retryBackoffFix(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	if jsv.Truthy(input.Finding.Get("queueRetryConfig")) {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	call := fixkit.Ancestor(node, ast.IsCallExpression)
	if call == nil {
		return nil
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsPropertyAccessExpression(callee) && callee.Name() == node {
		return nil
	}
	if ast.IsIdentifier(callee) && isAxiosRetryDefaultImport(callee, source) {
		prop := "retryDelay: " + callee.Text() + ".exponentialDelay"
		args := call.Arguments()
		var options *ast.Node
		if len(args) > 1 {
			options = ast.SkipOuterExpressions(args[1], ast.OEKAll)
		}
		if options == nil {
			if len(args) == 1 {
				return finishedShape([]sitefix.Edit{fixkit.AddOptionsArgument(source, call, prop)}, axiosRetryNote)
			}
			return nil
		}
		if !ast.IsObjectLiteralExpression(options) || hasNonAssignmentProp(options) || propNamed(options, "retryDelay") != nil {
			return nil
		}
		return finishedShape([]sitefix.Edit{fixkit.AddProperty(source, options, prop)}, axiosRetryNote)
	}
	// Loop backoff
	var tryStmt *ast.Node
	var catchClause *ast.Node
	counter := ""
	child := call
	for parent := tsx.Parent(call); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			return nil
		}
		if tryStmt == nil && ast.IsTryStatement(parent) && parent.AsTryStatement().TryBlock == child {
			tryStmt = parent
		}
		if tryStmt == nil || (!ast.IsForStatement(parent) && !ast.IsWhileStatement(parent) && !ast.IsDoStatement(parent)) {
			continue
		}
		if ast.IsForStatement(parent) {
			counter = loopCounterOf(source, parent)
		}
		owner := fixkit.Ancestor(parent, func(n *ast.Node) bool {
			return ast.IsFunctionLike(n) || ast.IsClassStaticBlockDeclaration(n)
		})
		if counter == "" || tryStmt.AsTryStatement().CatchClause == nil || owner == nil || ast.GetCombinedModifierFlags(owner)&ast.ModifierFlagsAsync == 0 {
			return nil
		}
		catchClause = tryStmt.AsTryStatement().CatchClause
		break
	}
	if catchClause == nil {
		return nil
	}
	if vd := catchClause.AsCatchClause().VariableDeclaration; vd != nil && fixkit.TextOf(source, vd.Name()) == counter {
		return nil
	}
	block := catchClause.AsCatchClause().Block
	stmts := slices.Clone(tsx.Statements(block))
	var before *ast.Node
	if len(stmts) > 0 {
		last := stmts[len(stmts)-1]
		if ast.IsContinueStatement(last) && last.AsContinueStatement().Label == nil {
			before = last
			stmts = stmts[:len(stmts)-1]
		}
	}
	for _, st := range stmts {
		if !isLogStmt(source, st) {
			return nil
		}
	}
	line := "await new Promise((resolve) => setTimeout(resolve, 2 ** " + counter + " * 100 + Math.random() * 100));"
	var edit sitefix.Edit
	if before != nil {
		bStart := fixkit.Start(source, before)
		indent := fixkit.IndentationAt(text, bStart)
		multiline := strings.Trim(text[fixkit.LineStart(text, bStart):bStart], " \t\r\n") == ""
		inserted := line + " "
		if multiline {
			inserted = line + "\n" + indent
		}
		edit = sitefix.Edit{Start: bStart, End: bStart, NewText: inserted}
	} else {
		edit = appendedBackoff(source, text, block, line)
	}
	return finishedShape([]sitefix.Edit{edit}, loopBackoffNote)
}
