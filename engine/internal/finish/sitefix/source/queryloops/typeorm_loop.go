package queryloops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type repositoryNames struct {
	rowsBase string
	rowName  string
}

type typeormInImport struct {
	name  string
	edits []sitefix.Edit
}

type promiseAllRead struct {
	parameter  string
	collection *ast.Node
	awaited    *ast.Node
	statement  *ast.Node
}

const typeormCountNote = "Check the grouping column before applying this rewrite. A custom transformer may receive In(...) instead of a scalar, and raw group keys must match the input values."

var (
	repoSuffixRe = jsre.MustCompile(`(?:Repository|Repo|repository|repo)$`, "")
	typeormModes = map[string]string{
		"find":      "list",
		"findBy":    "list",
		"findOne":   "one",
		"findOneBy": "one",
		"exists":    "exists",
		"existsBy":  "exists",
		"count":     "count",
		"countBy":   "count",
	}
	typeormRowOptions  = jskit.NewSet("relations", "select", "withDeleted", "loadEagerRelations")
	typeormListOptions = jskit.NewSet("relations", "select", "withDeleted", "loadEagerRelations", "order")
)

func getRepositoryNames(sourceFile *ast.SourceFile, receiver *ast.Node) repositoryNames {
	last := fixkit.TextOf(sourceFile, receiver)
	if ast.IsPropertyAccessExpression(receiver) {
		last = receiver.Name().Text()
	}
	base := repoSuffixRe.Replace(last, func(*jsre.Match) string { return "" })
	if base == "" || base == "this" {
		return repositoryNames{rowsBase: "rows", rowName: "row"}
	}
	lowered := strings.ToLower(base[:1]) + base[1:]
	if strings.HasSuffix(lowered, "s") {
		return repositoryNames{rowsBase: lowered, rowName: "row"}
	}
	if isKeywordOrToken(lowered) {
		return repositoryNames{rowsBase: plural(lowered), rowName: "row"}
	}
	return repositoryNames{rowsBase: plural(lowered), rowName: lowered}
}

func repositoryReceiver(sourceFile *ast.SourceFile, receiver *ast.Node) (repositoryNames, bool) {
	if fixkit.IsPlainReference(receiver) {
		return getRepositoryNames(sourceFile, receiver), true
	}
	plainGetRepository := ast.IsCallExpression(receiver) &&
		ast.IsPropertyAccessExpression(receiver.Expression()) &&
		receiver.Expression().Name().Text() == "getRepository" &&
		fixkit.IsPlainReference(receiver.Expression().Expression()) &&
		len(receiver.Arguments()) == 1 &&
		ast.IsIdentifier(receiver.Arguments()[0])
	if plainGetRepository {
		return getRepositoryNames(sourceFile, receiver.Arguments()[0]), true
	}
	return repositoryNames{}, false
}

// specifierImporting is the first import specifier of the module's export name, under any local name.
func specifierImporting(elements []*ast.Node, name string) *ast.ImportSpecifier {
	for _, elem := range elements {
		spec := elem.AsImportSpecifier()
		exported := spec.Name().Text()
		if spec.PropertyName != nil {
			exported = spec.PropertyName.Text()
		}
		if exported == name {
			return spec
		}
	}
	return nil
}

func typeormIn(sourceFile *ast.SourceFile) *typeormInImport {
	var lastImport *ast.Node
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		lastImport = stmt
		imp := stmt.AsImportDeclaration()
		if imp.ImportClause == nil {
			continue
		}
		clause := imp.ImportClause.AsImportClause()
		if clause.IsTypeOnly() || !ast.IsStringLiteral(imp.ModuleSpecifier) || imp.ModuleSpecifier.Text() != "typeorm" {
			continue
		}
		bindings := clause.NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		elements := bindings.AsNamedImports().Elements.Nodes
		if spec := specifierImporting(elements, "In"); spec != nil {
			if spec.IsTypeOnly {
				return nil
			}
			return &typeormInImport{name: spec.Name().Text()}
		}
		if name, ok := fixkit.FreshName(sourceFile, "In", nil); !ok || name != "In" || len(elements) == 0 {
			return nil
		}
		last := elements[len(elements)-1]
		return &typeormInImport{name: "In", edits: []sitefix.Edit{{Start: last.End(), End: last.End(), NewText: ", In"}}}
	}
	if lastImport == nil {
		return nil
	}
	if name, ok := fixkit.FreshName(sourceFile, "In", nil); !ok || name != "In" {
		return nil
	}
	quote := fixkit.TextOf(sourceFile, lastImport.AsImportDeclaration().ModuleSpecifier)[:1]
	line := "import { In } from " + quote + "typeorm" + quote + ";"
	insertion := fixkit.NewImportInsertion(sourceFile.Text(), sourceFile, []*ast.Node{lastImport}, []string{line})
	return &typeormInImport{name: "In", edits: []sitefix.Edit{insertion}}
}

func typeormSelectsKey(selectProp *ast.Node, field string) bool {
	if !ast.IsPropertyAssignment(selectProp) {
		return false
	}
	value := selectProp.Initializer()
	if ast.IsArrayLiteralExpression(value) {
		for _, elem := range value.AsArrayLiteralExpression().Elements.Nodes {
			if ast.IsStringLiteral(elem) && elem.Text() == field {
				return true
			}
		}
		return false
	}
	props := plainProperties(value)
	current := props.get(field)
	return current != nil && ast.IsPropertyAssignment(current) && current.Initializer().Kind == ast.KindTrueKeyword
}

func lookupFilter(call *ast.Node, byFilter bool) (options *orderedProps, filter *ast.Node, ok bool) {
	if byFilter {
		return &orderedProps{byKey: make(map[string]*ast.Node)}, call.Arguments()[0], true
	}
	options = plainProperties(call.Arguments()[0])
	if options == nil {
		return nil, nil, false
	}
	where := options.get("where")
	if where == nil || !ast.IsPropertyAssignment(where) {
		return nil, nil, false
	}
	return options, where.Initializer(), true
}

func typeormLookup(call *ast.Node, sourceFile *ast.SourceFile) *sitefix.Result {
	method := call.Expression().Name().Text()
	mode, okMode := typeormModes[method]
	receiver := call.Expression().Expression()
	if !okMode || len(call.Arguments()) != 1 {
		return nil
	}
	names, okNames := repositoryReceiver(sourceFile, receiver)
	if !okNames {
		return nil
	}
	site := loopLookup(sourceFile, call)
	if site == nil || someNode(receiver, func(node *ast.Node) bool { return ast.IsIdentifier(node) && site.locals.Has(node.Text()) }) {
		return nil
	}
	byFilter := strings.HasSuffix(method, "By")
	options, filter, okFilter := lookupFilter(call, byFilter)
	if !okFilter {
		return nil
	}
	key := itemKeyFilter(sourceFile, filter, site.keySite())
	if key == nil {
		return nil
	}
	allowed := jskit.NewSet[string]()
	if mode == "one" {
		allowed = typeormRowOptions
	} else if mode == "list" {
		allowed = typeormListOptions
	}
	others := invariantOptions(sourceFile, options, site.keySite(), allowed)
	if others == nil {
		return nil
	}
	keys, okKeys := itemKeys(sourceFile, site, key.perItem)
	if !okKeys {
		return nil
	}
	operator := typeormIn(sourceFile)
	if operator == nil {
		return nil
	}
	repository := fixkit.TextOf(sourceFile, receiver)
	workNotes, okNotes := loopWorkNote(sourceFile, site, repository, "", key.perItem)
	if !okNotes {
		return nil
	}
	if selectProp := options.get("select"); selectProp != nil && !typeormSelectsKey(selectProp, key.field) {
		return nil
	}
	condition := whereWith(sourceFile, key, operator.name+"("+keys+")")
	keyText := fixkit.TextOf(sourceFile, key.value)
	base := names.rowName
	if base == "row" {
		base = trailingSRe.Replace(names.rowsBase, func(*jsre.Match) string { return "" })
	}
	notes := append([]string{mapKeyNote}, workNotes...)
	fetchLine := repository + ".findBy(" + condition + ")"
	if !byFilter {
		fetchLine = repository + ".find({ " + strings.Join(append([]string{"where: " + condition}, others.values()...), ", ") + " })"
	}
	var fix *sitefix.Result
	switch mode {
	case "list":
		notes[0] = groupedKeyNote
		if !ownIdKey(key.value) {
			notes = append([]string{notes[0], nullKeyNote}, notes[1:]...)
		}
		fix = groupedLookup(lookupRewrite{
			site:       site,
			sourceFile: sourceFile,
			rowsBase:   names.rowsBase,
			rowName:    names.rowName,
			field:      key.field,
			keyValue:   key.value,
			fetchLine:  fetchLine,
		})
	case "one":
		if key.field != "id" {
			notes = append([]string{notes[0], duplicateKeyNote}, notes[1:]...)
		}
		fix = keyedLookup(lookupRewrite{
			site:       site,
			sourceFile: sourceFile,
			rowsBase:   names.rowsBase,
			rowName:    names.rowName,
			field:      key.field,
			keyValue:   key.value,
			fetchLine:  fetchLine,
		}, "null", isPrimaryKeyField(key.field))
	case "exists":
		notes[0] = setKeyNote
		rows := usableName(sourceFile, names.rowsBase)
		keySet := ""
		if rows != "" {
			keySet = usableName(sourceFile, base+capitalized(plural(key.field)))
		}
		if keySet == "" {
			return nil
		}
		fix = &sitefix.Result{
			Edits: []sitefix.Edit{
				fixkit.InsertLinesBefore(sourceFile, site.loop, []string{
					"const " + rows + " = await " + repository + ".find({ where: " + condition + ", select: { " + key.field + ": true } });",
					"const " + keySet + " = new Set(" + rows + ".map((row) => row." + key.field + "));",
				}),
				fixkit.ReplaceNode(sourceFile, site.awaited, inSlot(site.awaited, keySet+".has("+keyText+")")),
			},
		}
	default:
		notes = append(notes, typeormCountNote)
		counts := usableName(sourceFile, base+"Counts")
		byKey := ""
		if counts != "" {
			byKey = usableName(sourceFile, base+"CountBy"+capitalized(key.field))
		}
		if byKey == "" {
			return nil
		}
		fix = &sitefix.Result{
			Edits: []sitefix.Edit{
				fixkit.InsertLinesBefore(sourceFile, site.loop, []string{
					"const " + counts + " = await " + repository,
					"  .createQueryBuilder('row')",
					"  .select('row." + key.field + "', 'groupKey')",
					"  .addSelect('COUNT(*)', 'total')",
					"  .where(" + condition + ")",
					"  .groupBy('row." + key.field + "')",
					"  .getRawMany();",
					"const " + byKey + " = new Map(" + counts + ".map((row) => [row.groupKey, Number(row.total)]" + asConst(sourceFile) + "));",
				}),
				fixkit.ReplaceNode(sourceFile, site.awaited, inSlot(site.awaited, byKey+".get("+keyText+") ?? 0")),
			},
		}
	}
	if fix == nil {
		return nil
	}
	fix.Edits = append(fix.Edits, operator.edits...)
	fix.Note = joinNotes(notes)
	return fix
}

func findPromiseAllRead(sourceFile *ast.SourceFile, call *ast.Node) *promiseAllRead {
	body := outerParentheses(call)
	if parent := tsx.Parent(body); parent != nil && ast.IsAwaitExpression(parent) {
		body = outerParentheses(parent)
	}
	callback := tsx.Parent(body)
	if callback == nil || !ast.IsArrowFunction(callback) || callback.Body() != body || len(tsx.Parameters(callback)) != 1 {
		return nil
	}
	param := tsx.Parameters(callback)[0]
	if !ast.IsIdentifier(param.Name()) || param.Initializer() != nil || param.AsParameterDeclaration().DotDotDotToken != nil {
		return nil
	}
	mapCall := tsx.Parent(callback)
	if mapCall == nil || !ast.IsCallExpression(mapCall) || len(mapCall.Arguments()) != 1 || mapCall.Arguments()[0] != callback ||
		!ast.IsPropertyAccessExpression(mapCall.Expression()) || mapCall.Expression().Name().Text() != "map" ||
		mapCall.Expression().QuestionDotToken() != nil {
		return nil
	}
	collection := mapCall.Expression().Expression()
	if !fixkit.IsPlainReference(collection) || CollectionKind(sourceFile, collection) != "array" {
		return nil
	}
	all := tsx.Parent(mapCall)
	if all == nil || !ast.IsCallExpression(all) || len(all.Arguments()) != 1 || fixkit.TextOf(sourceFile, all.Expression()) != "Promise.all" {
		return nil
	}
	awaited := tsx.Parent(all)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	holder := tsx.Parent(awaited)
	statement := holder
	if holder != nil && ast.IsVariableDeclaration(holder) {
		statement = tsx.Parent(tsx.Parent(holder))
	}
	plainStatement := (holder != nil && ast.IsVariableDeclaration(holder) && tsx.Unreparse(holder.Initializer()) == awaited && statement != nil && ast.IsVariableStatement(statement)) ||
		(holder != nil && ast.IsReturnStatement(holder) && tsx.Unreparse(holder.Expression()) == awaited) ||
		(holder != nil && ast.IsExpressionStatement(holder) && holder.AsExpressionStatement().Expression == awaited)
	if !plainStatement || statement == nil || tsx.Parent(statement) == nil ||
		(!ast.IsBlock(tsx.Parent(statement)) && !ast.IsSourceFile(tsx.Parent(statement))) ||
		!startsLine(sourceFile, statement) {
		return nil
	}
	return &promiseAllRead{parameter: param.Name().Text(), collection: collection, awaited: awaited, statement: statement}
}

func promiseAllLookup(call *ast.Node, sourceFile *ast.SourceFile) *sitefix.Result {
	method := call.Expression().Name().Text()
	receiver := call.Expression().Expression()
	if typeormModes[method] != "one" || len(call.Arguments()) != 1 {
		return nil
	}
	names, okNames := repositoryReceiver(sourceFile, receiver)
	if !okNames {
		return nil
	}
	read := findPromiseAllRead(sourceFile, call)
	if read == nil || mentions(fixkit.TextOf(sourceFile, receiver), read.parameter) {
		return nil
	}
	site := loopKeySite{names: jskit.NewSet(read.parameter), locals: jskit.NewSet[string]()}
	byFilter := strings.HasSuffix(method, "By")
	options, filter, okFilter := lookupFilter(call, byFilter)
	if !okFilter {
		return nil
	}
	key := itemKeyFilter(sourceFile, filter, site)
	if key == nil || key.perItem != key.value || !fixkit.IsPlainReference(key.value) {
		return nil
	}
	others := invariantOptions(sourceFile, options, site, typeormRowOptions)
	if others == nil {
		return nil
	}
	operator := typeormIn(sourceFile)
	if operator == nil {
		return nil
	}
	if selectProp := options.get("select"); selectProp != nil && !typeormSelectsKey(selectProp, key.field) {
		return nil
	}
	items := fixkit.TextOf(sourceFile, read.collection)
	keyText := fixkit.TextOf(sourceFile, key.value)
	keys := items + ".map((" + read.parameter + ") => " + keyText + ")"
	if keyText == read.parameter {
		keys = items
	}
	condition := whereWith(sourceFile, key, operator.name+"("+keys+")")
	repository := fixkit.TextOf(sourceFile, receiver)
	fetchLine := repository + ".findBy(" + condition + ")"
	if !byFilter {
		fetchLine = repository + ".find({ " + strings.Join(append([]string{"where: " + condition}, others.values()...), ", ") + " })"
	}
	rows := rowsName(sourceFile, names.rowsBase)
	byKey := ""
	if rows != "" {
		byKey = usableName(sourceFile, rows+"By"+capitalized(key.field))
	}
	if byKey == "" {
		return nil
	}
	entry := "[" + names.rowName + "." + key.field + ", " + names.rowName + "]" + asConst(sourceFile)
	lookup := items + ".map((" + read.parameter + ") => " + byKey + ".get(" + keyText + ") ?? null)"
	dupNote := ""
	if key.field != "id" {
		dupNote = duplicateKeyNote
	}
	edits := []sitefix.Edit{
		fixkit.InsertLinesBefore(sourceFile, read.statement, []string{
			"const " + rows + " = await " + fetchLine + ";",
			"const " + byKey + " = new Map(" + rowEntries(rows, names.rowName, entry, isPrimaryKeyField(key.field)) + ");",
		}),
		fixkit.ReplaceNode(sourceFile, read.awaited, lookup),
	}
	edits = append(edits, operator.edits...)
	return &sitefix.Result{Edits: edits, Note: joinNotes([]string{mapKeyNote, dupNote})}
}

func typeormQueryInLoop(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	if !strings.HasPrefix(findingString(input.Finding, "message"), "TypeORM.") {
		return nil
	}
	call := fixkit.CalleeCall(input.Node)
	if !isMethodCall(call) {
		return nil
	}
	sourceFile := input.File.Source
	if res := typeormLookup(call, sourceFile); res != nil {
		return res
	}
	return promiseAllLookup(call, sourceFile)
}
