package integrity

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Port of performance/site-fixes/integrity-drizzle.ts.

var (
	drizzleScopeUnverifiedWrapped = fixkit.RequireReview(
		"Adds a filter to the query, so it returns or changes fewer rows.",
		drizzleScopeUnverified,
		nil,
	)
	scopeEqRe      = jsre.MustCompile(`using eq\(([^,]+), <authorized scope>\)\.$`, "")
	scopeColNameRe = jsre.MustCompile(`^[^.[]+\.([A-Za-z_$][\w$]*)$`, "")
)

type chainStep struct {
	name string
	call *ast.Node
}

type drizzleChainInfo struct {
	operation string
	rootCall  *ast.Node
	steps     []chainStep
}

type drizzleImportsInfo struct {
	local map[string]string
	edits []sitefix.Edit
}

func ensureDrizzleImports(source *ast.SourceFile, names []string) *drizzleImportsInfo {
	var imports []*ast.Node
	var importedBindings *ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		imports = append(imports, stmt)
		if importedBindings != nil {
			continue
		}
		imp := stmt.AsImportDeclaration()
		if !ast.IsStringLiteral(imp.ModuleSpecifier) || imp.ModuleSpecifier.Text() != "drizzle-orm" {
			continue
		}
		clause := imp.ImportClause
		if clause == nil || clause.IsTypeOnly() {
			continue
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings != nil && ast.IsNamedImports(bindings) {
			importedBindings = bindings
		}
	}
	var elements []*ast.Node
	if importedBindings != nil {
		elements = importedBindings.AsNamedImports().Elements.Nodes
	}
	local := make(map[string]string, len(names))
	var missing []string
	for _, name := range names {
		var matched *ast.Node
		for _, elem := range elements {
			spec := elem.AsImportSpecifier()
			orig := spec.Name().Text()
			if spec.PropertyName != nil {
				orig = spec.PropertyName.Text()
			}
			if !spec.IsTypeOnly && orig == name {
				matched = elem
				break
			}
		}
		if matched != nil {
			local[name] = matched.Name().Text()
		} else if fixkit.NameTaken(source, name) {
			return nil
		} else {
			local[name] = name
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return &drizzleImportsInfo{local: local}
	}
	if len(elements) > 0 {
		pos := elements[len(elements)-1].End()
		return &drizzleImportsInfo{
			local: local,
			edits: []sitefix.Edit{{Start: pos, End: pos, NewText: ", " + strings.Join(missing, ", ")}},
		}
	}
	if importedBindings != nil {
		return &drizzleImportsInfo{
			local: local,
			edits: []sitefix.Edit{{
				Start:   fixkit.Start(source, importedBindings),
				End:     importedBindings.End(),
				NewText: "{ " + strings.Join(missing, ", ") + " }",
			}},
		}
	}
	text := source.Text()
	quote := "'"
	if len(imports) > 0 && strings.HasPrefix(fixkit.TextOf(source, imports[0].AsImportDeclaration().ModuleSpecifier), "\"") {
		quote = "\""
	}
	line := "import { " + strings.Join(missing, ", ") + " } from " + quote + "drizzle-orm" + quote + ";"
	if len(imports) > 0 {
		last := imports[len(imports)-1]
		return &drizzleImportsInfo{
			local: local,
			edits: []sitefix.Edit{{Start: last.End(), End: last.End(), NewText: eolOf(text) + line}},
		}
	}
	return &drizzleImportsInfo{
		local: local,
		edits: []sitefix.Edit{{Start: 0, End: 0, NewText: line + eolOf(text)}},
	}
}

func drizzleChainOf(node *ast.Node) *drizzleChainInfo {
	if !ast.IsIdentifier(node) {
		return nil
	}
	rootAccess := tsx.Parent(node)
	if rootAccess == nil || !ast.IsPropertyAccessExpression(rootAccess) {
		return nil
	}
	rootCall := tsx.Parent(rootAccess)
	if rootCall == nil || !ast.IsCallExpression(rootCall) || rootCall.Expression() != rootAccess {
		return nil
	}
	var steps []chainStep
	current := rootCall
	for {
		access := tsx.Parent(current)
		if access == nil || !ast.IsPropertyAccessExpression(access) {
			break
		}
		call := tsx.Parent(access)
		if call == nil || !ast.IsCallExpression(call) || call.Expression() != access {
			break
		}
		steps = append(steps, chainStep{name: access.Name().Text(), call: call})
		current = call
	}
	return &drizzleChainInfo{operation: node.Text(), rootCall: rootCall, steps: steps}
}

func drizzleScopeUnverified(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	cm := scopeEqRe.Exec(input.Finding.Str("message"))
	if cm == nil || !cm.Matched[1] {
		return nil
	}
	fm := scopeColNameRe.Exec(cm.Groups[1])
	if fm == nil || !fm.Matched[1] || input.Finding.Str("verifiedScopeField") != fm.Groups[1] {
		return nil
	}
	field := fm.Groups[1]
	chain := drizzleChainOf(node)
	if chain == nil {
		return nil
	}
	var wheres []chainStep
	for _, step := range chain.steps {
		if strings.HasSuffix(step.name, "Join") {
			return nil
		}
		if step.name == "where" {
			wheres = append(wheres, step)
		}
	}
	if len(wheres) > 1 {
		return nil
	}
	var anchor *ast.Node
	switch chain.operation {
	case "select":
		for _, step := range chain.steps {
			if step.name == "from" {
				anchor = step.call
				break
			}
		}
	case "update":
		for _, step := range chain.steps {
			if step.name == "set" {
				anchor = step.call
				break
			}
		}
	case "delete":
		anchor = chain.rootCall
	}
	if anchor == nil {
		return nil
	}
	var table *ast.Node
	if chain.operation == "select" {
		if args := anchor.Arguments(); len(args) > 0 {
			table = args[0]
		}
	} else {
		if args := chain.rootCall.Arguments(); len(args) > 0 {
			table = args[0]
		}
	}
	if table == nil || !fixkit.IsPlainReference(table) {
		return nil
	}
	var where *chainStep
	if len(wheres) == 1 {
		where = &wheres[0]
		if len(where.call.Arguments()) != 1 {
			return nil
		}
	}
	req := []string{"eq"}
	if where != nil {
		req = []string{"eq", "and"}
	}
	imports := ensureDrizzleImports(source, req)
	if imports == nil {
		return nil
	}
	condition := imports.local["eq"] + "(" + fixkit.TextOf(source, table) + "." + field + ", " + field + ")"
	var edit sitefix.Edit
	if where == nil {
		edit = sitefix.Edit{Start: anchor.End(), End: anchor.End(), NewText: ".where(" + condition + ")"}
	} else {
		arg := where.call.Arguments()[0]
		edit = sitefix.Edit{
			Start:   fixkit.Start(source, arg),
			End:     arg.End(),
			NewText: imports.local["and"] + "(" + condition + ", " + fixkit.TextOf(source, arg) + ")",
		}
	}
	return &sitefix.Result{
		Edits: append(imports.edits, edit),
		Note:  "Filters by the `" + field + "` declared above. The checker verified its value comes from the configured authorization function.",
	}
}

func isEffectFree(node *ast.Node) bool {
	if ast.IsCallExpression(node) {
		expr := node.Expression()
		if !ast.IsIdentifier(expr) || (expr.Text() != "and" && expr.Text() != "or") {
			return false
		}
	}
	if ast.IsNewExpression(node) || ast.IsAwaitExpression(node) || ast.IsDeleteExpression(node) ||
		ast.IsPrefixUnaryExpression(node) || ast.IsPostfixUnaryExpression(node) {
		return false
	}
	if ast.IsBinaryExpression(node) {
		op := node.AsBinaryExpression().OperatorToken.Kind
		if op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment {
			return false
		}
	}
	ok := true
	tsx.ForEachChild(node, func(child *ast.Node) {
		if ok && !isEffectFree(child) {
			ok = false
		}
	})
	return ok
}

func drizzleUnfilteredWrite(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	msg := input.Finding.Str("message")
	if !strings.HasPrefix(msg, "This unfiltered UPDATE rewrites every row with the same boolean") {
		return nil
	}
	chain := drizzleChainOf(node)
	if chain == nil || chain.operation != "update" {
		return nil
	}
	var setCall *ast.Node
	var wheres []chainStep
	for _, step := range chain.steps {
		if step.name == "returning" {
			return nil
		}
		if step.name == "set" && setCall == nil {
			setCall = step.call
		}
		if step.name == "where" {
			wheres = append(wheres, step)
		}
	}
	rArgs := chain.rootCall.Arguments()
	if setCall == nil || len(rArgs) == 0 || !fixkit.IsPlainReference(rArgs[0]) {
		return nil
	}
	table := rArgs[0]
	sArgs := setCall.Arguments()
	if len(sArgs) == 0 || !ast.IsObjectLiteralExpression(sArgs[0]) {
		return nil
	}
	props := sArgs[0].AsObjectLiteralExpression().Properties.Nodes
	if len(props) == 0 {
		return nil
	}
	assignment := props[0]
	if !ast.IsPropertyAssignment(assignment) || !ast.IsIdentifier(assignment.Name()) {
		return nil
	}
	if len(wheres) > 1 {
		return nil
	}
	if len(wheres) == 1 {
		wArgs := wheres[0].call.Arguments()
		if len(wArgs) > 1 {
			return nil
		}
		if len(wArgs) == 1 && !isEffectFree(wArgs[0]) {
			return nil
		}
	}
	needsNullCheck := !strings.Contains(msg, "declared NOT NULL")
	req := []string{"ne"}
	if needsNullCheck {
		req = []string{"or", "ne", "isNull"}
	}
	imports := ensureDrizzleImports(source, req)
	if imports == nil {
		return nil
	}
	col := fixkit.TextOf(source, table) + "." + assignment.Name().Text()
	notEqual := imports.local["ne"] + "(" + col + ", " + fixkit.TextOf(source, assignment.Initializer()) + ")"
	condition := notEqual
	if needsNullCheck {
		condition = imports.local["or"] + "(" + notEqual + ", " + imports.local["isNull"] + "(" + col + "))"
	}
	var edit sitefix.Edit
	if len(wheres) == 0 {
		edit = sitefix.Edit{Start: setCall.End(), End: setCall.End(), NewText: ".where(" + condition + ")"}
	} else {
		whereCall := wheres[0].call
		wArgs := whereCall.Arguments()
		if len(wArgs) > 0 {
			edit = sitefix.Edit{Start: fixkit.Start(source, wArgs[0]), End: wArgs[0].End(), NewText: condition}
		} else {
			edit = sitefix.Edit{Start: whereCall.End() - 1, End: whereCall.End() - 1, NewText: condition}
		}
	}
	return &sitefix.Result{
		Edits:                     append(imports.edits, edit),
		RequiresReview:            true,
		RequiresExplicitSelection: true,
		Note:                      "Rows that already hold this value are no longer rewritten, so the affected-row count drops and update triggers or row locks no longer apply to them. Keep the old form if anything depends on those.",
	}
}
