package writes

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The Prisma aggregate fixes and their helpers.

var (
	prismaDistinctFix = fixkit.RequireReview(
		"groupBy orders and nulls rows differently from findMany distinct, so the returned order and rows can change.",
		distinctFix,
		nil,
	)

	fixableDistinctOptions = map[string]bool{
		"where": true, "select": true, "distinct": true, "orderBy": true, "take": true, "skip": true,
	}
	pagingOptions         = []string{"take", "skip"}
	primitiveRelationKeys = map[string]bool{
		"String": true, "Int": true, "BigInt": true, "Float": true, "Boolean": true,
	}
	sortDirections = map[string]bool{"asc": true, "desc": true}
	schemaFiles    = []string{filepath.Join("prisma", "schema.prisma"), "schema.prisma"}
	schemaFolder   = filepath.Join("prisma", "schema")

	prismaFieldRe     = jsre.MustCompile(`^\s*(\w+)\s+(\w+)(\[\])?\??`, "")
	citextAttributeRe = jsre.MustCompile(`"(?:[^"\\]|\\.)*"|//.*|(@\w+\.Citext\b)`, "g")
	relationAttrRe    = jsre.MustCompile(`@relation\(([^)]*)\)`, "")
	fieldsListRe      = jsre.MustCompile(`fields\s*:\s*\[([^\]]*)\]`, "")
	referencesListRe  = jsre.MustCompile(`references\s*:\s*\[([^\]]*)\]`, "")
	relationPosNameRe = jsre.MustCompile(`^\s*"([^"]*)"`, "")
	relationKeyNameRe = jsre.MustCompile(`name\s*:\s*"([^"]*)"`, "")
	modelCloseRe      = jsre.MustCompile(`^[^\S\r\n\u2028\u2029]*\}`, "m")
	modelHeaderRe     = jsre.MustCompile(`^[^\S\r\n\u2028\u2029]*model\s+(\w+)\s*\{`, "m")
	leadingCommaRe    = jsre.MustCompile(`^\s*,`, "")
	trailingCommaRe   = jsre.MustCompile(`,\s*$`, "")
	pagedModelRe      = jsre.MustCompile(`Paged (\w+)\.findMany`, "")
)

func optionProperty(options *ast.Node, key string) *ast.Node {
	for _, prop := range options.AsObjectLiteralExpression().Properties.Nodes {
		if k, ok := astkit.PropertyKey(prop); ok && k == key {
			return prop
		}
	}
	return nil
}

func propertyValue(property *ast.Node) *ast.Node {
	if ast.IsPropertyAssignment(property) {
		return ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)
	}
	return nil
}

func distinctFields(property *ast.Node) []string {
	value := propertyValue(property)
	if value == nil {
		return nil
	}
	var elements []*ast.Node
	if ast.IsArrayLiteralExpression(value) {
		elements = value.AsArrayLiteralExpression().Elements.Nodes
	} else {
		elements = []*ast.Node{value}
	}
	if len(elements) == 0 {
		return nil
	}
	fields := make([]string, len(elements))
	for i, elem := range elements {
		if !ast.IsStringLiteralLike(elem) {
			return nil
		}
		fields[i] = elem.Text()
	}
	return fields
}

func selectsExactly(selectProperty *ast.Node, fields []string) bool {
	value := propertyValue(selectProperty)
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return false
	}
	missing := make(map[string]bool, len(fields))
	for _, f := range fields {
		missing[f] = true
	}
	for _, prop := range value.AsObjectLiteralExpression().Properties.Nodes {
		name, ok := astkit.PropertyKey(prop)
		if !ast.IsPropertyAssignment(prop) || prop.Initializer().Kind != ast.KindTrueKeyword || !ok || !missing[name] {
			return false
		}
		delete(missing, name)
	}
	return len(missing) == 0
}

func ordersOnly(orderByProperty *ast.Node, fields []string) bool {
	value := propertyValue(orderByProperty)
	if value == nil {
		return false
	}
	var entries []*ast.Node
	if ast.IsArrayLiteralExpression(value) {
		entries = value.AsArrayLiteralExpression().Elements.Nodes
	} else {
		entries = []*ast.Node{value}
	}
	for _, entry := range entries {
		if !ast.IsObjectLiteralExpression(entry) {
			return false
		}
		for _, prop := range entry.AsObjectLiteralExpression().Properties.Nodes {
			if !ast.IsPropertyAssignment(prop) {
				return false
			}
			k, ok := astkit.PropertyKey(prop)
			if !ok || !slices.Contains(fields, k) {
				return false
			}
			if !ast.IsStringLiteralLike(prop.Initializer()) || !sortDirections[prop.Initializer().Text()] {
				return false
			}
		}
	}
	return true
}

func quotedField(source *ast.SourceFile, distinctValue *ast.Node, field string) string {
	quote := "'"
	if strings.Contains(fixkit.TextOf(source, distinctValue), "\"") {
		quote = "\""
	}
	return quote + field + quote
}

func insideAny(source *ast.SourceFile, nodes []*ast.Node, position int) bool {
	for _, node := range nodes {
		if fixkit.Start(source, node) <= position && position < node.End() {
			return true
		}
	}
	return false
}

func dropsComment(source *ast.SourceFile, options *ast.Node, keptProperties []*ast.Node) bool {
	start := fixkit.Start(source, options)
	scan := scanner.NewScanner()
	scan.SetSkipTrivia(false)
	scan.SetScriptTarget(core.ScriptTargetLatest)
	scan.SetLanguageVariant(source.LanguageVariant)
	scan.SetText(source.Text()[start:options.End()])
	for {
		token := scan.Scan()
		if token == ast.KindEndOfFile {
			return false
		}
		comment := token == ast.KindSingleLineCommentTrivia || token == ast.KindMultiLineCommentTrivia
		if comment && !insideAny(source, keptProperties, start+scan.TokenStart()) {
			return true
		}
	}
}

func distinctFix(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(node)
	if call == nil || !ast.IsPropertyAccessExpression(call.Expression()) || len(call.Arguments()) != 1 {
		return nil
	}
	options := call.Arguments()[0]
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	for _, prop := range options.AsObjectLiteralExpression().Properties.Nodes {
		key, ok := astkit.PropertyKey(prop)
		if !ok || !fixableDistinctOptions[key] {
			return nil
		}
	}
	distinctProperty := optionProperty(options, "distinct")
	selectProperty := optionProperty(options, "select")
	if distinctProperty == nil || selectProperty == nil {
		return nil
	}
	fields := distinctFields(distinctProperty)
	distinctValue := propertyValue(distinctProperty)
	if len(fields) == 0 || distinctValue == nil || !selectsExactly(selectProperty, fields) {
		return nil
	}
	orderByProperty := optionProperty(options, "orderBy")
	if orderByProperty != nil && !ordersOnly(orderByProperty, fields) {
		return nil
	}
	paged := false
	for _, key := range pagingOptions {
		if optionProperty(options, key) != nil {
			paged = true
			break
		}
	}
	addedOrder := paged && orderByProperty == nil
	orderEntries := make([]string, len(fields))
	for i, field := range fields {
		orderEntries[i] = "{ " + field + ": " + quotedField(source, distinctValue, "asc") + " }"
	}
	orderBy := "orderBy: " + orderEntries[0]
	if len(orderEntries) > 1 {
		orderBy = "orderBy: [" + strings.Join(orderEntries, ", ") + "]"
	}
	var keptProperties []*ast.Node
	for _, key := range []string{"where", "orderBy", "take", "skip"} {
		if prop := optionProperty(options, key); prop != nil {
			keptProperties = append(keptProperties, prop)
		}
	}
	if dropsComment(source, options, keptProperties) {
		return nil
	}
	var kept []string
	for _, key := range []string{"where", "orderBy", "take", "skip"} {
		if prop := optionProperty(options, key); prop != nil {
			kept = append(kept, fixkit.TextOf(source, prop))
		} else if key == "orderBy" && addedOrder {
			kept = append(kept, orderBy)
		}
	}
	quotedFields := make([]string, len(fields))
	for i, field := range fields {
		quotedFields[i] = quotedField(source, distinctValue, field)
	}
	by := "by: [" + strings.Join(quotedFields, ", ") + "]"
	parts := append([]string{by}, kept...)
	note := "groupBy returns one row per distinct combination; rows come back in unspecified order unless orderBy is set."
	if addedOrder {
		note = "groupBy needs an orderBy to page, so this pages through " + strings.Join(fields, ", ") + " in ascending order; the original page had no order, so check that callers do not rely on which distinct values the page held."
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			fixkit.ReplaceNode(source, call.Expression().Name(), "groupBy"),
			fixkit.ReplaceNode(source, options, "{ "+strings.Join(parts, ", ")+" }"),
		},
		Note: note,
	}
}

// --- prisma-relation-count-in-list ---

type relationAttribute struct {
	name       string
	fields     []string
	references []string
}

type modelField struct {
	name     string
	typ      string
	list     bool
	nullable bool
	citext   bool
	relation *relationAttribute
}

type foreignKeyInfo struct {
	model      string
	foreignKey string
	reference  string
}

type relationCount struct {
	foreignKeyInfo
	name  string
	where string
}

type batchElement struct {
	expression *ast.Node
	array      *ast.Node
	outer      *ast.Node
}

type batchRows struct {
	name      *ast.Node
	statement *ast.Node
	keyword   string
}

func parsePrismaField(line string) (modelField, bool) {
	code := fixkit.WithoutPrismaComment(line)
	match := prismaFieldRe.Exec(code)
	if match == nil {
		return modelField{}, false
	}
	return modelField{
		name:     match.Groups[1],
		typ:      match.Groups[2],
		list:     match.Matched[3],
		nullable: strings.HasSuffix(code[:match.End()], "?"),
		citext:   match.Groups[2] == "String" && hasCitextAttribute(line),
		relation: parseRelationAttr(code[match.End():]),
	}, true
}

// The datasource name varies. Ignore quoted defaults and comments, including
// a URL containing // before the actual native type attribute.
func hasCitextAttribute(line string) bool {
	if !strings.Contains(line, ".Citext") {
		return false
	}
	for _, match := range citextAttributeRe.All(line) {
		if match.Matched[1] {
			return true
		}
	}
	return false
}

func extractRelationList(pattern *jsre.Regexp, text string) []string {
	match := pattern.Exec(text)
	if match == nil || !match.Matched[1] {
		return nil
	}
	var result []string
	for _, item := range strings.Split(match.Groups[1], ",") {
		trimmed := jskit.Trim(item)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func parseRelationAttr(rest string) *relationAttribute {
	match := relationAttrRe.Exec(rest)
	if match == nil || !match.Matched[1] {
		return nil
	}
	inside := match.Groups[1]
	name := ""
	if m := relationPosNameRe.Exec(inside); m != nil && m.Matched[1] {
		name = m.Groups[1]
	} else if m := relationKeyNameRe.Exec(inside); m != nil && m.Matched[1] {
		name = m.Groups[1]
	}
	return &relationAttribute{
		name:       name,
		fields:     extractRelationList(fieldsListRe, inside),
		references: extractRelationList(referencesListRe, inside),
	}
}

func schemaTextOf(root string) string {
	var texts []string
	for _, loc := range schemaFiles {
		if data, err := observed.ReadFile(filepath.Join(root, loc)); err == nil {
			texts = append(texts, string(data))
			break
		}
	}
	if entries, err := observed.ReadDir(filepath.Join(root, schemaFolder)); err == nil {
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".prisma") {
				continue
			}
			data, err := observed.ReadFile(filepath.Join(root, schemaFolder, entry.Name()))
			if err != nil {
				continue
			}
			texts = append(texts, string(data))
		}
	}
	return strings.Join(texts, "\n")
}

// projectSchemas keeps the models of each project root for one run, so many findings read the schema once.
type projectSchemas struct {
	models rule.Memo[string, map[string][]modelField]
}

func (schemas *projectSchemas) modelsFor(absFileName string) map[string][]modelField {
	root := schema.FindProjectRoot(observed.FS(), filepath.Dir(absFileName))
	return schemas.models.Get(root, func() map[string][]modelField { return parsePrismaModels(schemaTextOf(root)) })
}

func parsePrismaModels(text string) map[string][]modelField {
	models := make(map[string][]modelField)
	blocks := modelCloseRe.Split(text)
	if len(blocks) <= 1 {
		return models
	}
	for _, block := range blocks[:len(blocks)-1] {
		match := modelHeaderRe.Exec(block)
		if match == nil {
			continue
		}
		modelName := match.Groups[1]
		body := block[match.End():]
		var fields []modelField
		for _, line := range strings.Split(body, "\n") {
			if field, ok := parsePrismaField(line); ok {
				fields = append(fields, field)
			}
		}
		models[modelName] = fields
	}
	return models
}

func foreignKeyOf(models map[string][]modelField, modelName string, relationName string) *foreignKeyInfo {
	parentFields := models[modelName]
	var listField *modelField
	for i := range parentFields {
		if parentFields[i].name == relationName {
			listField = &parentFields[i]
			break
		}
	}
	if listField == nil || !listField.list {
		return nil
	}
	listRelName := ""
	if listField.relation != nil {
		listRelName = listField.relation.name
	}
	childFields := models[listField.typ]
	var matching []*modelField
	for i := range childFields {
		f := &childFields[i]
		if f.typ == modelName && !f.list && f.relation != nil && len(f.relation.fields) == 1 && f.relation.name == listRelName {
			matching = append(matching, f)
		}
	}
	if len(matching) != 1 || matching[0].relation == nil || len(matching[0].relation.references) != 1 {
		return nil
	}
	rel := matching[0].relation
	var reference *modelField
	for i := range parentFields {
		if parentFields[i].name == rel.references[0] {
			reference = &parentFields[i]
			break
		}
	}
	var fk *modelField
	for i := range childFields {
		if childFields[i].name == rel.fields[0] {
			fk = &childFields[i]
			break
		}
	}
	// An optional parent key could put null in the generated IN filter.
	// An optional child key is fine: only parent values populate that list.
	if reference == nil || fk == nil || reference.nullable || reference.list || fk.list || reference.typ != fk.typ || !primitiveRelationKeys[reference.typ] {
		return nil
	}
	// SQL can match differently cased keys that the generated Map treats as distinct.
	if reference.citext || fk.citext {
		return nil
	}
	return &foreignKeyInfo{
		model:      listField.typ,
		foreignKey: rel.fields[0],
		reference:  rel.references[0],
	}
}

func accessorOf(modelName string) string {
	if modelName == "" {
		return ""
	}
	first := jskit.CharAt(modelName, 0)
	return jskit.ToLowerCase(first) + modelName[len(first):]
}

// The groupBy evaluates its filter after the page resolves. Moving even a
// const reference across that await could observe mutations to the object.
func literalCountFilter(value *ast.Node) bool {
	if value == nil {
		return false
	}
	if ast.IsArrayLiteralExpression(value) {
		for _, item := range value.AsArrayLiteralExpression().Elements.Nodes {
			if !literalCountFilter(item) {
				return false
			}
		}
		return true
	}
	if !ast.IsObjectLiteralExpression(value) {
		return isLiteralNode(value)
	}
	if !plainCountOptions(value) {
		return false
	}
	for _, property := range value.Properties() {
		if !literalCountFilter(propertyValue(property)) {
			return false
		}
	}
	return true
}

// A required boolean passed by value cannot change across the await if
// this field is its only use. Reject shadowing and indirect parameter writes.
func singleBooleanCountFilter(call, filter *ast.Node) bool {
	if !ast.IsAwaitExpression(tsx.Parent(call)) || len(filter.Properties()) != 1 {
		return false
	}
	field := filter.Properties()[0]
	if _, ok := astkit.PropertyKey(field); !ok || !ast.IsPropertyAssignment(field) || !ast.IsIdentifier(field.Initializer()) {
		return false
	}
	value := field.Initializer()
	owner := tsx.FindAncestor(call, ast.IsFunctionLike)
	if owner == nil || fixkit.MentionsIdentifier(owner, "arguments") || fixkit.MentionsIdentifier(owner, "eval") {
		return false
	}
	for _, parameter := range tsx.Parameters(owner) {
		if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == value.Text() {
			return parameter.Type() != nil && parameter.Type().Kind == ast.KindBooleanKeyword &&
				parameter.Initializer() == nil && tsx.QuestionToken(parameter) == nil &&
				parameter.AsParameterDeclaration().DotDotDotToken == nil && !usedElsewhere(owner, parameter.Name(), value)
		}
	}
	return false
}

func countFilter(source *ast.SourceFile, call, property *ast.Node) (string, bool) {
	value := propertyValue(property)
	if value != nil && value.Kind == ast.KindTrueKeyword {
		return "", true
	}
	if value == nil || !ast.IsObjectLiteralExpression(value) || len(value.AsObjectLiteralExpression().Properties.Nodes) != 1 {
		return "", false
	}
	where := optionProperty(value, "where")
	if where != nil && ast.IsPropertyAssignment(where) {
		filter := propertyValue(where)
		if !ast.IsObjectLiteralExpression(filter) || (!literalCountFilter(filter) && !singleBooleanCountFilter(call, filter)) {
			return "", false
		}
		return fixkit.TextOf(source, where.Initializer()), true
	}
	return "", false
}

func removeProperty(source *ast.SourceFile, property *ast.Node, text string) sitefix.Edit {
	start := fixkit.Start(source, property)
	end := property.End()
	commaMatch := leadingCommaRe.Exec(text[end:])
	comma := ""
	if commaMatch != nil {
		comma = commaMatch.Groups[0]
		end += len(comma)
	}
	lineBegin := strings.LastIndexByte(text[:start], '\n') + 1
	lineFinish := strings.IndexByte(text[end:], '\n')
	if lineFinish >= 0 {
		lineFinish += end
	}
	if jskit.Trim(text[lineBegin:start]) == "" && lineFinish != -1 && jskit.Trim(text[end:lineFinish]) == "" {
		return sitefix.Edit{Start: lineBegin, End: lineFinish + 1, NewText: ""}
	}
	if comma == "" {
		if prev := trailingCommaRe.Exec(text[:start]); prev != nil {
			start -= len(prev.Groups[0])
		}
	}
	return sitefix.Edit{Start: start, End: end, NewText: ""}
}

func batchTransactionElement(call *ast.Node) *batchElement {
	expr := outsideParentheses(call)
	array := tsx.Parent(expr)
	if array == nil || !ast.IsArrayLiteralExpression(array) {
		return nil
	}
	outer := tsx.Parent(array)
	if outer != nil && ast.IsCallExpression(outer) &&
		ast.IsPropertyAccessExpression(outer.Expression()) &&
		outer.Expression().Name().Text() == "$transaction" {
		return &batchElement{expression: expr, array: array, outer: outer}
	}
	return nil
}

func batchRowsBinding(be *batchElement) *batchRows {
	awaited := tsx.Parent(be.outer)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	decl := tsx.Parent(awaited)
	if decl == nil || !ast.IsVariableDeclaration(decl) || decl.Initializer() != awaited {
		return nil
	}
	if tsx.DeclaredType(decl) != nil || !ast.IsArrayBindingPattern(decl.Name()) {
		return nil
	}
	list := tsx.Parent(decl)
	if list == nil || !ast.IsVariableDeclarationList(list) {
		return nil
	}
	isBlockScoped := list.Flags&(ast.NodeFlagsConst|ast.NodeFlagsLet) != 0
	if len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 || !isBlockScoped {
		return nil
	}
	stmt := tsx.Parent(list)
	if stmt == nil || !ast.IsVariableStatement(stmt) || tsx.Parent(stmt) == nil || !ast.IsBlock(tsx.Parent(stmt)) {
		return nil
	}
	queries := be.array.AsArrayLiteralExpression().Elements.Nodes
	idx := slices.Index(queries, be.expression)
	elems := decl.Name().AsBindingPattern().Elements.Nodes
	// A spread before this query can shift its position in the result tuple.
	if idx < 0 || idx >= len(elems) || slices.ContainsFunc(queries[:idx], ast.IsSpreadElement) {
		return nil
	}
	// The original row binding moves after the destructuring statement. A
	// sibling default or computed key could read it before it is initialized.
	for position, elem := range elems {
		// An omitted sibling binds nothing and cannot read the moved rows.
		if position != idx && (ast.IsOmittedExpression(elem) || (ast.IsBindingElement(elem) && elem.Name() == nil)) {
			continue
		}
		if !ast.IsBindingElement(elem) || elem.Name() == nil || !ast.IsIdentifier(elem.Name()) {
			return nil
		}
		binding := elem.AsBindingElement()
		if binding.Initializer != nil || binding.DotDotDotToken != nil || binding.PropertyName != nil {
			return nil
		}
	}
	kw := "let"
	if list.Flags&ast.NodeFlagsConst != 0 {
		kw = "const"
	}
	return &batchRows{name: elems[idx].Name(), statement: stmt, keyword: kw}
}

func countLines(source *ast.SourceFile, client string, relations []relationCount, reference string, rows string) []string {
	ids, ok := fixkit.FreshName(source, "pageIds", nil)
	if !ok {
		return nil
	}
	type namedRel struct {
		relationCount
		groups string
		byId   string
	}
	named := make([]namedRel, len(relations))
	for i, rel := range relations {
		groups, ok1 := fixkit.FreshName(source, rel.name+"Groups", nil)
		byId, ok2 := fixkit.FreshName(source, rel.name+"CountById", nil)
		if !ok1 || !ok2 {
			return nil
		}
		named[i] = namedRel{relationCount: rel, groups: groups, byId: byId}
	}
	groupCall := func(rel namedRel) string {
		keyFilter := "{ " + rel.foreignKey + ": { in: " + ids + " } }"
		where := keyFilter
		if rel.where != "" {
			where = "{ AND: [" + keyFilter + ", " + rel.where + "] }"
		}
		return client + "." + accessorOf(rel.model) + ".groupBy({ by: [\"" + rel.foreignKey + "\"], where: " + where + ", _count: { _all: true } })"
	}
	lines := []string{"const " + ids + " = " + rows + ".map((row) => row." + reference + ");"}
	if len(named) == 1 {
		lines = append(lines, "const "+named[0].groups+" = await "+groupCall(named[0])+";")
	} else {
		groupNames := make([]string, len(named))
		for i, rel := range named {
			groupNames[i] = rel.groups
		}
		lines = append(lines, "const ["+strings.Join(groupNames, ", ")+"] = await Promise.all([")
		for _, rel := range named {
			lines = append(lines, "  "+groupCall(rel)+",")
		}
		lines = append(lines, "]);")
	}
	for _, rel := range named {
		lines = append(lines, "const "+rel.byId+" = new Map("+rel.groups+".map((group) => [group."+rel.foreignKey+", group._count._all]));")
	}
	counts := make([]string, len(named))
	for i, rel := range named {
		counts[i] = rel.name + ": " + rel.byId + ".get(row." + reference + ") ?? 0"
	}
	lines = append(lines, rows+".map((row) => ({ ...row, _count: { "+strings.Join(counts, ", ")+" } }));")
	return lines
}

// The edit removes one property by source range. A spread, computed key
// or duplicate could leave a different selection in effect.
func plainCountOptions(object *ast.Node) bool {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return false
	}
	seen := make(map[string]bool)
	for _, property := range object.Properties() {
		name, ok := astkit.PropertyKey(property)
		if !ok || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

// Appending .then converts a lazy PrismaPromise to an ordinary promise.
// A saved or forwarded query may still be needed by a batch transaction.
func consumesPageQuery(call *ast.Node) bool {
	expression := outsideParentheses(call)
	parent := tsx.Parent(expression)
	if ast.IsAwaitExpression(parent) {
		return true
	}
	if !ast.IsReturnStatement(parent) && !(ast.IsArrowFunction(parent) && parent.Body() == expression) {
		return false
	}
	owner := tsx.FindAncestor(parent, ast.IsFunctionLike)
	return owner != nil && tsx.HasModifier(owner, ast.KindAsyncKeyword)
}

// Compare one property at a time. A dynamic key can replace any public
// member at that level, but cannot change the root or match a private name.
func matchesCountTarget(target, receiver *ast.Node) bool {
	target = ast.SkipOuterExpressions(target, ast.OEKAll)
	if ast.IsIdentifier(receiver) {
		return ast.IsIdentifier(target) && target.Text() == receiver.Text()
	}
	if receiver.Kind == ast.KindThisKeyword {
		return target.Kind == ast.KindThisKeyword
	}
	switch {
	case ast.IsPropertyAccessExpression(target):
		if target.Name().Text() != receiver.Name().Text() {
			return false
		}
	case ast.IsElementAccessExpression(target):
		if key, known := coresyntaxast.StaticMemberName(target); ast.IsPrivateIdentifier(receiver.Name()) || known && key != receiver.Name().Text() {
			return false
		}
	default:
		return false
	}
	return matchesCountTarget(target.Expression(), tsx.Unreparse(receiver.Expression()))
}

// A direct write to the client or its owner could switch the follow-up
// query to another connection. Without symbols, also skip shadowed writes.
func reassignsCountClient(source *ast.SourceFile, client *ast.Node) bool {
	var writes func(*ast.Node) bool
	writes = func(node *ast.Node) bool {
		var target *ast.Node
		if ast.IsDeleteExpression(node) {
			target = node.AsDeleteExpression().Expression
		} else if (ast.IsIdentifier(node) || ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) && ast.IsAssignmentTarget(node) {
			target = node
		}
		if target != nil {
			for receiver := client; ; receiver = tsx.Unreparse(receiver.Expression()) {
				if matchesCountTarget(target, receiver) {
					return true
				}
				if !ast.IsPropertyAccessExpression(receiver) {
					break
				}
			}
		}
		return tsx.ForEachChildUntil(node, writes)
	}
	return writes(source.AsNode())
}

func relationCountFix(input sitefix.Input, schemas *projectSchemas) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	msgMatch := pagedModelRe.Exec(input.Finding.Str("message"))
	if msgMatch == nil || !msgMatch.Matched[1] {
		return nil
	}
	modelName := msgMatch.Groups[1]
	call := fixkit.CalleeCall(node)
	if call == nil || len(call.Arguments()) != 1 {
		return nil
	}
	delegate := call.Expression()
	if !ast.IsPropertyAccessExpression(delegate) || !ast.IsPropertyAccessExpression(delegate.Expression()) {
		return nil
	}
	// Each groupBy reuses the receiver, so do not run a client factory again.
	receiver := delegate.Expression().Expression()
	if !fixkit.IsPlainReference(receiver) {
		return nil
	}
	client := fixkit.TextOf(source, receiver)
	if reassignsCountClient(source, receiver) {
		return nil
	}
	batch := batchTransactionElement(call)
	var rowsInfo *batchRows
	if batch != nil {
		rowsInfo = batchRowsBinding(batch)
		if rowsInfo == nil {
			return nil
		}
	} else if !consumesPageQuery(call) {
		return nil
	}
	options := ast.SkipOuterExpressions(call.Arguments()[0], ast.OEKAll)
	if !plainCountOptions(options) {
		return nil
	}
	projectionKey := ""
	for _, key := range []string{"select", "include"} {
		prop := optionProperty(options, key)
		if prop == nil {
			continue
		}
		val := propertyValue(prop)
		if val != nil && ast.IsObjectLiteralExpression(val) && optionProperty(val, "_count") != nil {
			projectionKey = key
			break
		}
	}
	if projectionKey == "" {
		return nil
	}
	projectionProp := optionProperty(options, projectionKey)
	projection := propertyValue(projectionProp)
	if !plainCountOptions(projection) {
		return nil
	}
	countProp := optionProperty(projection, "_count")
	if countProp == nil {
		return nil
	}
	countValue := propertyValue(countProp)
	if countValue == nil || !ast.IsObjectLiteralExpression(countValue) || len(countValue.AsObjectLiteralExpression().Properties.Nodes) != 1 {
		return nil
	}
	countedProp := optionProperty(countValue, "select")
	if countedProp == nil {
		return nil
	}
	countedValue := propertyValue(countedProp)
	if !plainCountOptions(countedValue) {
		return nil
	}
	propertyToRemove := countProp
	if projectionKey == "include" && len(projection.AsObjectLiteralExpression().Properties.Nodes) == 1 {
		propertyToRemove = projectionProp
	}
	models := schemas.modelsFor(input.File.Absolute)
	countedProps := countedValue.AsObjectLiteralExpression().Properties.Nodes
	if len(countedProps) == 0 {
		return nil
	}
	relations := make([]relationCount, 0, len(countedProps))
	for _, prop := range countedProps {
		name, ok := astkit.PropertyKey(prop)
		if !ok {
			return nil
		}
		where, ok := countFilter(source, call, prop)
		if !ok {
			return nil
		}
		fk := foreignKeyOf(models, modelName, name)
		if fk == nil {
			return nil
		}
		relations = append(relations, relationCount{foreignKeyInfo: *fk, name: name, where: where})
	}
	reference := relations[0].reference
	for _, rel := range relations[1:] {
		if rel.reference != reference {
			return nil
		}
	}
	if omit := optionProperty(options, "omit"); omit != nil {
		omitted := propertyValue(omit)
		if !plainCountOptions(omitted) {
			return nil
		}
		if key := optionProperty(omitted, reference); key != nil {
			if value := propertyValue(key); value == nil || value.Kind != ast.KindFalseKeyword {
				return nil
			}
		}
	}
	selected := optionProperty(projection, reference)
	if projectionKey == "select" && selected != nil {
		if !ast.IsPropertyAssignment(selected) || ast.SkipOuterExpressions(selected.Initializer(), ast.OEKAll).Kind != ast.KindTrueKeyword {
			return nil
		}
	}
	edits := []sitefix.Edit{removeProperty(source, propertyToRemove, text)}
	selectsReference := projectionKey == "include" || selected != nil
	added := ""
	if !selectsReference {
		opening := fixkit.Start(source, projection) + 1
		edits = append(edits, sitefix.Edit{Start: opening, End: opening, NewText: " " + reference + ": true,"})
		added = " It also selects `" + reference + "`, which the rows did not carry before."
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	if rowsInfo != nil {
		rows, ok := fixkit.FreshName(source, "pageRows", nil)
		if !ok {
			return nil
		}
		lines := countLines(source, client, relations, reference, rows)
		if lines == nil {
			return nil
		}
		lines[len(lines)-1] = rowsInfo.keyword + " " + rowsInfo.name.Text() + " = " + lines[len(lines)-1]
		indent := fixkit.IndentationAt(text, fixkit.Start(source, rowsInfo.statement))
		var inserted strings.Builder
		for _, line := range lines {
			inserted.WriteString(eol)
			inserted.WriteString(indent)
			inserted.WriteString(line)
		}
		edits = append(edits,
			sitefix.Edit{Start: fixkit.Start(source, rowsInfo.name), End: rowsInfo.name.End(), NewText: rows},
			sitefix.Edit{Start: rowsInfo.statement.End(), End: rowsInfo.statement.End(), NewText: inserted.String()},
		)
		return &sitefix.Result{
			Edits: edits,
			Note:  "The batch reads the page without counts, and the counts come from one groupBy per relation over the page's ids right after it, outside the batch transaction. Rows keep the `_count` shape." + added,
		}
	}
	rows, ok := fixkit.FreshName(source, "pageRows", nil)
	if !ok {
		return nil
	}
	indent := fixkit.IndentationAt(text, call.End())
	body := countLines(source, client, relations, reference, rows)
	if body == nil {
		return nil
	}
	body[len(body)-1] = "return " + body[len(body)-1]
	lines := make([]string, 0, len(body)+2)
	lines = append(lines, ".then(async ("+rows+") => {")
	for _, line := range body {
		lines = append(lines, "  "+line)
	}
	lines = append(lines, "})")
	for i := 1; i < len(lines); i++ {
		lines[i] = indent + lines[i]
	}
	edits = append(edits, sitefix.Edit{Start: call.End(), End: call.End(), NewText: strings.Join(lines, eol)})
	return &sitefix.Result{
		Edits: edits,
		Note:  "The page is read first and the counts come from one groupBy per relation over the page's ids, so they are read in a separate query (inside an interactive transaction keep using its client). Rows keep the `_count` shape." + added,
	}
}
