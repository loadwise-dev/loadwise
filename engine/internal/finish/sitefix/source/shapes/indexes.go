package shapes

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The index fixes, including the Drizzle ones and the Prisma field helpers they need.

const (
	typeormPackage  = "typeorm"
	indexImportName = "Index"
	maxKeyLength    = 255
	maxVarcharLen   = 255
	mysqlCorePkg    = "drizzle-orm/mysql-core"
	maxMigDepth     = 4
)

var (
	typedFileRe          = jsre.MustCompile(`\.[cm]?tsx?$`, "")
	prismaSuggestionRe   = jsre.MustCompile(`^@@index\(\[[\w, ()":.]*\](?:, type: Gin)?, map: "\w+"\)$`, "")
	prismaIndexListRe    = jsre.MustCompile(`^@@index\(\[(.*)\], map: "(\w+)"\)$`, "")
	typeormEntitySuggRe  = jsre.MustCompile(`^@Index\('\w+', \[(?:'\w+'(?:, )?)+\]\)$`, "")
	typeormPropSuggRe    = jsre.MustCompile(`^@Index\('\w+'\)$`, "")
	typeormNamedIndexRe  = jsre.MustCompile(`^@Index\('(\w+)'`, "")
	typeormIndexListRe   = jsre.MustCompile(`^@Index\('(\w+)', \[(.*)\]\)$`, "")
	typeormQuotedColRe   = jsre.MustCompile(`'(\w+)'`, "g")
	typeormPropMsgRe     = jsre.MustCompile("the `([^`]+)` property of entity", "")
	modelMsgRe           = jsre.MustCompile("^Model `([^`]+)`", "")
	tableMsgRe           = jsre.MustCompile("^Table `([\\w]+)` is declared here\\.$", "")
	dropNoteRe           = jsre.MustCompile(`Then drop [^.]*\.`, "")
	freeTextPrismaAttrRe = jsre.MustCompile(`@db\.(?:Text|MediumText|LongText|Xml)\b`, "")
	freeTextNamesRe      = jsre.MustCompile(`^(?:description|comments?|body|content|bio|summary|notes|details|remarks)$`, "i")
	prismaFieldRe        = jsre.MustCompile(`^\s*(\w+)\s+(\w+)(\[\])?\??`, "")
	leadingWordRe        = jsre.MustCompile(`^\w+`, "")
	leadingIndentRe      = jsre.MustCompile(`^[ \t]*`, "")
	wordOnlyRe           = jsre.MustCompile(`^\w+$`, "")
	charOrTextRe         = jsre.MustCompile(`char|text`, "")
	stringWordRe         = jsre.MustCompile(`\bstring\b`, "")
	regexEscapeRe        = jsre.MustCompile(`[.*+?^${}()|[\]\\]`, "g")
	plainDrizzleIndexRe  = jsre.MustCompile(`^index\('([a-zA-Z_][\w]{0,63})'\)\.on\((table\.\w+(?:, table\.\w+)*)\)$`, "")
	sqlMigrationFolderRe = jsre.MustCompile(`^migrations?$`, "i")
	databaseStatementRe  = jsre.MustCompile("build it with `([^`]+)`", "")
	drizzleKitConfigRe   = jsre.MustCompile(`drizzle-kit|\bdialect\s*:`, "")
	drizzleConfigOutRe   = jsre.MustCompile(`\bout\s*:\s*(['"`+"`"+`])([^'"`+"`"+`]+)\1`, "")
	freeTextColumnTypes  = map[string]bool{
		"text": true, "mediumtext": true, "longtext": true, "json": true, "jsonb": true,
		"simple-json": true, "simple-array": true, "bytea": true, "blob": true, "longblob": true, "xml": true,
	}
	relationDecorators = map[string]bool{"ManyToOne": true, "OneToOne": true}
	scalarDrizzleTypes = map[string]bool{
		"int": true, "bigint": true, "smallint": true, "tinyint": true, "date": true, "datetime": true, "timestamp": true, "varchar": true,
	}
	skippedFolders     = map[string]bool{"node_modules": true, "dist": true, "build": true, "coverage": true}
	drizzleConfigNames = []string{"drizzle.config.ts", "drizzle.config.js", "drizzle.config.mjs", "drizzle.config.cjs"}
	migrationNotes     = map[string]string{
		"prisma":  "run `npx prisma migrate dev`",
		"typeorm": "for example `npx typeorm migration:generate`",
		"drizzle": "run `npx drizzle-kit generate`",
	}
)

type declarationLink struct {
	file    string
	line    int
	column  int
	message string
}

type parsedPrismaField struct {
	name       string
	typ        string
	list       bool
	attributes string
}

func parsePrismaField(line string) (parsedPrismaField, bool) {
	code := fixkit.WithoutPrismaComment(line)
	match := prismaFieldRe.Exec(code)
	if match == nil {
		return parsedPrismaField{}, false
	}
	return parsedPrismaField{
		name:       match.Groups[1],
		typ:        match.Groups[2],
		list:       match.Matched[3],
		attributes: code[match.End():],
	}, true
}

func splitTopLevel(list string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(list); i++ {
		switch list[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, list[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, list[start:])
}

func freeTextNote(dropped []string) string {
	quoted := make([]string, len(dropped))
	for i, name := range dropped {
		quoted[i] = "`" + name + "`"
	}
	verb := "is"
	if len(dropped) > 1 {
		verb = "are"
	}
	return strings.Join(quoted, ", ") + " " + verb + " left out of the index: free-text columns make it large and only help exact whole-value matches."
}

func joinedNotes(notes ...string) string {
	var kept []string
	for _, n := range notes {
		if n != "" {
			kept = append(kept, n)
		}
	}
	return strings.Join(kept, " ")
}

func dropNoteFor(finding *jsv.Object) string {
	if m := dropNoteRe.Exec(finding.Str("message")); m != nil {
		return m.Groups[0] + " (left untouched here)"
	}
	return ""
}

func declarationFile(finding *jsv.Object) *declarationLink {
	related, ok := finding.Get("related").([]any)
	if !ok {
		return nil
	}
	for _, raw := range related {
		obj, ok := raw.(*jsv.Object)
		if !ok {
			continue
		}
		file, fOk := obj.Get("file").(string)
		line, lOk := obj.Int("line")
		col, cOk := obj.Int("column")
		msg, mOk := obj.Get("message").(string)
		if fOk && lOk && cOk && mOk && strings.HasSuffix(msg, " is declared here.") {
			return &declarationLink{file: file, line: line, column: col, message: msg}
		}
	}
	return nil
}

func offsetOfLineCol(entry *sitefix.File, line int, col int) (int, bool) {
	if line < 1 || line-1 >= len(entry.LineStarts) {
		return 0, false
	}
	return sitefix.OffsetAt(entry, line, col), true
}

// --- Prisma ---

func closingRowOf(lines []string, openingRow int) (int, bool) {
	depth := 0
	for row := openingRow; row < len(lines); row++ {
		col, depthAfter := closingColumn(lines[row], depth)
		depth = depthAfter
		if col < 0 {
			continue
		}
		if jskit.Trim(lines[row][:col]) == "" {
			return row, true
		}
		return 0, false
	}
	return 0, false
}

// closingColumn is where the line closes the last open brace, or -1, and the depth of open braces reached; strings and
// line comments are skipped.
func closingColumn(line string, depth int) (int, int) {
	quote := byte(0)
	for col := 0; col < len(line); col++ {
		ch := line[col]
		if quote != 0 {
			if ch == '\\' {
				col++
			} else if ch == quote {
				quote = 0
			}
		} else if ch == '"' || ch == '\'' {
			quote = ch
		} else if ch == '/' && col+1 < len(line) && line[col+1] == '/' {
			break
		} else if ch == '{' {
			depth++
		} else if ch == '}' {
			depth--
			if depth == 0 {
				return col, depth
			}
		}
	}
	return -1, depth
}

func isPrismaFreeText(body []string, fieldName string) bool {
	for _, line := range body {
		field, ok := parsePrismaField(line)
		if !ok || field.name != fieldName {
			continue
		}
		if field.typ == "Json" || field.typ == "Bytes" {
			return true
		}
		return field.typ == "String" && (freeTextPrismaAttrRe.Test(field.attributes) || freeTextNamesRe.Test(fieldName))
	}
	return false
}

func withoutPrismaFreeText(suggestion string, body []string) (string, []string, bool) {
	if strings.Contains(suggestion, "type: Gin") {
		return suggestion, nil, true
	}
	match := prismaIndexListRe.Exec(suggestion)
	if match == nil || !match.Matched[2] {
		return suggestion, nil, true
	}
	list, name := match.Groups[1], match.Groups[2]
	var dropped, kept []string
	for _, rawField := range splitTopLevel(list) {
		field := jskit.TrimStart(rawField)
		col := ""
		if cm := leadingWordRe.Exec(field); cm != nil {
			col = cm.Groups[0]
		}
		if col != "" && isPrismaFreeText(body, col) {
			dropped = append(dropped, col)
		} else {
			kept = append(kept, field)
		}
	}
	if len(dropped) == 0 {
		return suggestion, nil, true
	}
	if len(kept) == 0 {
		return "", nil, false
	}
	return "@@index([" + strings.Join(kept, ", ") + "], map: \"" + name + "\")", dropped, true
}

func prismaIndexFix(entry *sitefix.File, decl *declarationLink, finding *jsv.Object) *sitefix.Result {
	suggestion, ok := finding.Get("suggestion").(string)
	if !ok {
		return nil
	}
	modelMatch := modelMsgRe.Exec(decl.message)
	if modelMatch == nil || !modelMatch.Matched[1] || !prismaSuggestionRe.Test(suggestion) {
		return nil
	}
	modelName := modelMatch.Groups[1]
	rawLines := strings.Split(entry.Text, "\n")
	lines := make([]string, len(rawLines))
	for i, l := range rawLines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	openingRow := decl.line - 1
	if openingRow < 0 || openingRow >= len(lines) {
		return nil
	}
	escaped := regexEscapeRe.Replace(modelName, func(m *jsre.Match) string { return `\` + m.Groups[0] })
	openingRe := jsre.MustCompile(`^\s*model\s+`+escaped+`\s*\{`, "")
	if !openingRe.Test(lines[openingRow]) {
		return nil
	}
	closingRow, ok := closingRowOf(lines, openingRow)
	if !ok || closingRow <= openingRow {
		return nil
	}
	body := lines[openingRow+1 : closingRow]
	trimmed, dropped, ok := withoutPrismaFreeText(suggestion, body)
	if !ok {
		return nil
	}
	for _, line := range body {
		if jskit.Trim(line) == trimmed {
			return nil
		}
	}
	lastContent := ""
	hasContent := false
	for i := len(body) - 1; i >= 0; i-- {
		if jskit.Trim(body[i]) != "" {
			lastContent = body[i]
			hasContent = true
			break
		}
	}
	if !hasContent {
		return nil
	}
	indent := ""
	if im := leadingIndentRe.Exec(lastContent); im != nil {
		indent = im.Groups[0]
	}
	eol := "\n"
	if strings.Contains(entry.Text, "\r\n") {
		eol = "\r\n"
	}
	start := entry.LineStarts[closingRow]
	ftNote := ""
	if len(dropped) > 0 {
		ftNote = freeTextNote(dropped)
	}
	return &sitefix.Result{
		Targets: []sitefix.Target{{
			File:  decl.file,
			Edits: []sitefix.Edit{{Start: start, End: start, NewText: indent + trimmed + eol}},
		}},
		Note: joinedNotes(ftNote, dropNoteFor(finding)),
	}
}

// --- TypeORM ---

func decoratorNameOf(dec *ast.Node) string {
	expr := dec.Expression()
	callee := expr
	if ast.IsCallExpression(expr) {
		callee = expr.Expression()
	}
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	return ""
}

func isFirstOnItsLine(text string, source *ast.SourceFile, node *ast.Node) bool {
	start := fixkit.Start(source, node)
	return jskit.Trim(text[fixkit.LineStart(text, start):start]) == ""
}

func decoratorsOf(node *ast.Node) []*ast.Node {
	var out []*ast.Node
	if mods := node.Modifiers(); mods != nil {
		for _, mod := range mods.Nodes {
			if ast.IsDecorator(mod) {
				out = append(out, mod)
			}
		}
	}
	return out
}

// indexSpecifier is the first specifier that imports the index decorator, under any local name.
func indexSpecifier(namedImports []*ast.Node) *ast.ImportSpecifier {
	for _, bindings := range namedImports {
		for _, elem := range bindings.AsNamedImports().Elements.Nodes {
			spec := elem.AsImportSpecifier()
			origName := spec.Name().Text()
			if spec.PropertyName != nil {
				origName = spec.PropertyName.Text()
			}
			if origName == indexImportName {
				return spec
			}
		}
	}
	return nil
}

func indexImportEdits(source *ast.SourceFile) ([]sitefix.Edit, bool) {
	var named []*ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		imp := stmt.AsImportDeclaration()
		if !ast.IsStringLiteral(imp.ModuleSpecifier) || imp.ModuleSpecifier.Text() != typeormPackage {
			continue
		}
		clause := imp.ImportClause
		if clause == nil || clause.IsTypeOnly() {
			continue
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings != nil && ast.IsNamedImports(bindings) {
			named = append(named, bindings)
		}
	}
	if spec := indexSpecifier(named); spec != nil {
		if spec.IsTypeOnly || spec.Name().Text() != indexImportName {
			return nil, false
		}
		return nil, true
	}
	if len(named) == 0 || fixkit.NameTaken(source, indexImportName) {
		return nil, false
	}
	bindings := named[0]
	elems := bindings.AsNamedImports().Elements.Nodes
	if len(elems) == 0 {
		return nil, false
	}
	first := elems[0]
	last := elems[len(elems)-1]
	text := source.Text()
	lineStarts := sitefix.LineStartsOf(text)
	multiline := sitefix.LineOf(lineStarts, fixkit.Start(source, first)) != sitefix.LineOf(lineStarts, fixkit.Start(source, last))
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	insertion := ", " + indexImportName
	if multiline {
		insertion = "," + eol + fixkit.IndentationAt(text, fixkit.Start(source, last)) + indexImportName
	}
	stmtEnd := tsx.Parent(tsx.Parent(bindings)).End()
	return []sitefix.Edit{
		{Start: last.End(), End: last.End(), NewText: insertion},
		{Start: stmtEnd, End: stmtEnd, NewText: ""},
	}, true
}

func entityClassAt(source *ast.SourceFile, offset int) *ast.Node {
	var found *ast.Node
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found != nil {
			return
		}
		if ast.IsClassDeclaration(node) && node.Name() != nil && fixkit.Start(source, node.Name()) == offset {
			found = node
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	return found
}

func isTypeormEntity(klass *ast.Node) bool {
	for _, dec := range decoratorsOf(klass) {
		if decoratorNameOf(dec) == "Entity" {
			return true
		}
	}
	return false
}

func classPropertyNamed(klass *ast.Node, name string) *ast.Node {
	for _, member := range klass.AsClassDeclaration().Members.Nodes {
		if ast.IsPropertyDeclaration(member) && ast.IsIdentifier(member.Name()) && member.Name().Text() == name {
			return member
		}
	}
	return nil
}

func buildTypeormEdits(entry *sitefix.File, klass *ast.Node, property *ast.Node, suggestion string) ([]sitefix.Edit, bool) {
	if klass == nil || !isTypeormEntity(klass) || entry.Source == nil {
		return nil, false
	}
	source := entry.Source
	var anchor *ast.Node
	var anchors []sitefix.Edit
	if property != nil {
		if tsx.Parent(property) != klass {
			return nil, false
		}
		decs := decoratorsOf(property)
		if len(decs) == 0 {
			return nil, false
		}
		for _, dec := range decs {
			if decoratorNameOf(dec) == indexImportName {
				return nil, false
			}
		}
		anchor = decs[0]
		anchors = append(anchors, sitefix.Edit{Start: property.Name().End(), End: property.Name().End(), NewText: ""})
	} else {
		decs := decoratorsOf(klass)
		for _, dec := range decs {
			if strings.ReplaceAll(fixkit.TextOf(source, dec), "\"", "'") == suggestion {
				return nil, false
			}
		}
		if len(decs) == 0 {
			return nil, false
		}
		anchor = decs[0]
	}
	if anchor == nil || !isFirstOnItsLine(entry.Text, source, anchor) {
		return nil, false
	}
	importEdits, ok := indexImportEdits(source)
	if !ok {
		return nil, false
	}
	insertion := fixkit.InsertLinesBefore(source, anchor, []string{suggestion})
	if strings.Contains(entry.Text, "\r\n") {
		insertion.NewText = strings.ReplaceAll(insertion.NewText, "\n", "\r\n")
	}
	edits := append([]sitefix.Edit{insertion}, anchors...)
	edits = append(edits, importEdits...)
	return edits, true
}

func stringOption(options *ast.Node, key string) string {
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return ""
	}
	for _, prop := range options.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsPropertyAssignment(prop) && ast.IsIdentifier(prop.Name()) && prop.Name().Text() == key {
			init := prop.Initializer()
			if ast.IsStringLiteralLike(init) || ast.IsNumericLiteral(init) {
				return init.Text()
			}
			return ""
		}
	}
	return ""
}

func isTypeormFreeText(source *ast.SourceFile, property *ast.Node) bool {
	var colDec *ast.Node
	for _, dec := range decoratorsOf(property) {
		if decoratorNameOf(dec) == "Column" {
			colDec = dec
			break
		}
	}
	if colDec == nil {
		return false
	}
	var args []*ast.Node
	if ast.IsCallExpression(colDec.Expression()) {
		args = colDec.Expression().Arguments()
	}
	var options *ast.Node
	for _, arg := range args {
		if ast.IsObjectLiteralExpression(arg) {
			options = arg
			break
		}
	}
	typ := ""
	if len(args) > 0 && ast.IsStringLiteralLike(args[0]) {
		typ = strings.ToLower(args[0].Text())
	} else if opt := stringOption(options, "type"); opt != "" {
		typ = strings.ToLower(opt)
	}
	if typ != "" && freeTextColumnTypes[typ] {
		return true
	}
	if lenStr := stringOption(options, "length"); lenStr != "" {
		if length, ok := jskit.ToNumber(lenStr); ok && length > maxKeyLength {
			return true
		}
	}
	isStr := false
	if typ != "" {
		isStr = charOrTextRe.Test(typ)
	} else if declared := tsx.DeclaredType(property); declared != nil {
		isStr = stringWordRe.Test(fixkit.TextOf(source, declared))
	}
	return isStr && ast.IsIdentifier(property.Name()) && freeTextNamesRe.Test(property.Name().Text())
}

func withoutTypeormFreeText(source *ast.SourceFile, suggestion string, klass *ast.Node) (string, []string, bool) {
	match := typeormIndexListRe.Exec(suggestion)
	if match == nil || !match.Matched[2] {
		return "", nil, false
	}
	name, colList := match.Groups[1], match.Groups[2]
	matches := typeormQuotedColRe.All(colList)
	var dropped, kept []string
	for _, m := range matches {
		col := m.Groups[1]
		prop := classPropertyNamed(klass, col)
		if prop != nil && isTypeormFreeText(source, prop) {
			dropped = append(dropped, col)
		} else {
			kept = append(kept, "'"+col+"'")
		}
	}
	if len(dropped) == 0 {
		return suggestion, nil, true
	}
	if len(kept) == 0 {
		return "", nil, false
	}
	return "@Index('" + name + "', [" + strings.Join(kept, ", ") + "])", dropped, true
}

func extendsBaseClass(klass *ast.Node) bool {
	clauses := klass.AsClassDeclaration().HeritageClauses
	if clauses == nil {
		return false
	}
	for _, clause := range clauses.Nodes {
		if clause.AsHeritageClause().Token == ast.KindExtendsKeyword {
			return true
		}
	}
	return false
}

func typeormFromDeclaration(entry *sitefix.File, decl *declarationLink, finding *jsv.Object) *sitefix.Result {
	suggestion, ok := finding.Get("suggestion").(string)
	if !ok || entry.Source == nil {
		return nil
	}
	isPropSugg := typeormPropSuggRe.Test(suggestion)
	if !isPropSugg && !typeormEntitySuggRe.Test(suggestion) {
		return nil
	}
	offset, ok := offsetOfLineCol(entry, decl.line, decl.column)
	if !ok {
		return nil
	}
	klass := entityClassAt(entry.Source, offset)
	if klass == nil {
		return nil
	}
	dropNote := dropNoteFor(finding)
	var edits []sitefix.Edit
	var inheritedNote, freeText string
	if isPropSugg {
		pm := typeormPropMsgRe.Exec(finding.Str("message"))
		if pm == nil || !pm.Matched[1] {
			return nil
		}
		propName := pm.Groups[1]
		prop := classPropertyNamed(klass, propName)
		if prop != nil && isTypeormFreeText(entry.Source, prop) {
			return nil
		}
		if prop != nil {
			edits, ok = buildTypeormEdits(entry, klass, prop, suggestion)
		} else {
			nm := typeormNamedIndexRe.Exec(suggestion)
			if nm == nil || !nm.Matched[1] || !wordOnlyRe.Test(propName) {
				return nil
			}
			if !extendsBaseClass(klass) {
				return nil
			}
			edits, ok = buildTypeormEdits(entry, klass, nil, "@Index('"+nm.Groups[1]+"', ['"+propName+"'])")
			inheritedNote = "`" + propName + "` is declared on the base class, so the index is added to this entity only."
		}
	} else {
		var dropped []string
		suggestion, dropped, ok = withoutTypeormFreeText(entry.Source, suggestion, klass)
		if !ok {
			return nil
		}
		if len(dropped) > 0 {
			freeText = freeTextNote(dropped)
		}
		edits, ok = buildTypeormEdits(entry, klass, nil, suggestion)
	}
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Targets: []sitefix.Target{{File: decl.file, Edits: edits}},
		Note:    joinedNotes(freeText, inheritedNote, dropNote),
	}
}

func joinColumnName(property *ast.Node) string {
	decs := decoratorsOf(property)
	isRel := false
	var joinCol *ast.Node
	for _, dec := range decs {
		name := decoratorNameOf(dec)
		if relationDecorators[name] {
			isRel = true
		}
		if name == "JoinColumn" && joinCol == nil {
			joinCol = dec
		}
	}
	if !isRel || joinCol == nil || !ast.IsCallExpression(joinCol.Expression()) {
		return ""
	}
	defaultName := ""
	if !ast.IsComputedPropertyName(property.Name()) {
		defaultName = property.Name().Text() + "Id"
	}
	args := joinCol.Expression().Arguments()
	if len(args) > 1 {
		return ""
	}
	if len(args) == 0 {
		return defaultName
	}
	options := args[0]
	if !ast.IsObjectLiteralExpression(options) {
		return ""
	}
	for _, opt := range options.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsPropertyAssignment(opt) && ast.IsIdentifier(opt.Name()) && opt.Name().Text() == "name" {
			if ast.IsStringLiteralLike(opt.Initializer()) {
				return opt.Initializer().Text()
			}
			return ""
		}
	}
	return defaultName
}

func typeormFromProperty(entry *sitefix.File, finding *jsv.Object, node *ast.Node) *sitefix.Result {
	suggestion, ok := finding.Get("suggestion").(string)
	findingFile := finding.Str("file")
	if !ok || findingFile == "" || !typeormPropSuggRe.Test(suggestion) {
		return nil
	}
	relation := tsx.Parent(node)
	if relation == nil || !ast.IsPropertyDeclaration(relation) || relation.Name() != node {
		return nil
	}
	klass := tsx.Parent(relation)
	pm := typeormPropMsgRe.Exec(finding.Str("message"))
	if pm == nil || !pm.Matched[1] || klass == nil || !ast.IsClassDeclaration(klass) {
		return nil
	}
	propName := pm.Groups[1]
	relName := ""
	if !ast.IsComputedPropertyName(relation.Name()) {
		relName = relation.Name().Text()
	}
	var prop *ast.Node
	if propName == relName {
		prop = relation
	} else {
		prop = classPropertyNamed(klass, propName)
	}
	note := ""
	if prop == nil && joinColumnName(relation) == propName {
		prop = relation
		note = "On a relation property `@Index()` indexes its join column `" + propName + "`."
	}
	if prop == nil {
		return nil
	}
	edits, ok := buildTypeormEdits(entry, klass, prop, suggestion)
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Targets: []sitefix.Target{{File: findingFile, Edits: edits}},
		Note:    note,
	}
}

// --- Drizzle ---

func drizzleCoreImports(source *ast.SourceFile) map[string]bool {
	names := make(map[string]bool)
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		imp := stmt.AsImportDeclaration()
		if !ast.IsStringLiteral(imp.ModuleSpecifier) || imp.ModuleSpecifier.Text() != mysqlCorePkg {
			continue
		}
		clause := imp.ImportClause
		if clause == nil || clause.IsTypeOnly() {
			continue
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, elem := range bindings.AsNamedImports().Elements.Nodes {
			spec := elem.AsImportSpecifier()
			if !spec.IsTypeOnly && spec.PropertyName == nil {
				names[spec.Name().Text()] = true
			}
		}
	}
	return names
}

func indexableDrizzleColumn(columns *ast.Node, name string, imports map[string]bool) bool {
	var col *ast.Node
	for _, prop := range columns.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsPropertyAssignment(prop) && !ast.IsComputedPropertyName(prop.Name()) && prop.Name().Text() == name {
			col = prop
			break
		}
	}
	if col == nil {
		return false
	}
	builder := col.Initializer()
	for builder != nil && ast.IsCallExpression(builder) && ast.IsPropertyAccessExpression(builder.Expression()) {
		builder = builder.Expression().Expression()
	}
	if builder == nil || !ast.IsCallExpression(builder) || !ast.IsIdentifier(builder.Expression()) {
		return false
	}
	typ := builder.Expression().Text()
	if !imports[typ] || !scalarDrizzleTypes[typ] {
		return false
	}
	if typ != "varchar" {
		return true
	}
	args := builder.Arguments()
	if len(args) < 2 || !ast.IsObjectLiteralExpression(args[1]) {
		return false
	}
	props := args[1].AsObjectLiteralExpression().Properties.Nodes
	if len(props) != 1 {
		return false
	}
	length := props[0]
	if !ast.IsPropertyAssignment(length) || ast.IsComputedPropertyName(length.Name()) || length.Name().Text() != "length" {
		return false
	}
	init := length.Initializer()
	if !ast.IsNumericLiteral(init) {
		return false
	}
	n, err := strconv.ParseFloat(init.Text(), 64)
	return err == nil && n > 0 && n <= maxVarcharLen
}

func canAppendDrizzleIndex(elements []*ast.Node, param string, name string, keys []string) bool {
	for _, entry := range elements {
		if !ast.IsCallExpression(entry) || !ast.IsPropertyAccessExpression(entry.Expression()) || entry.Expression().Name().Text() != "on" {
			return false
		}
		builder := entry.Expression().Expression()
		if !ast.IsCallExpression(builder) || !ast.IsIdentifier(builder.Expression()) {
			return false
		}
		bName := builder.Expression().Text()
		if bName != "index" && bName != "uniqueIndex" {
			return false
		}
		bArgs := builder.Arguments()
		if len(bArgs) == 0 || !ast.IsStringLiteral(bArgs[0]) || strings.ToLower(bArgs[0].Text()) == strings.ToLower(name) {
			return false
		}
		eArgs := entry.Arguments()
		for _, key := range eArgs {
			if !ast.IsPropertyAccessExpression(key) || !ast.IsIdentifier(key.Expression()) || key.Expression().Text() != param {
				return false
			}
		}
		samePrefix := true
		for i, k := range keys {
			if i >= len(eArgs) || !ast.IsPropertyAccessExpression(eArgs[i]) || eArgs[i].Name().Text() != k {
				samePrefix = false
				break
			}
		}
		if samePrefix {
			return false
		}
	}
	return true
}

func redundantDrizzleIndexes(elements []*ast.Node, keys []string) []string {
	if len(keys) < 2 {
		return nil
	}
	var out []string
	for _, entry := range elements {
		if !ast.IsCallExpression(entry) || !ast.IsPropertyAccessExpression(entry.Expression()) {
			continue
		}
		builder := entry.Expression().Expression()
		if !ast.IsCallExpression(builder) || !ast.IsIdentifier(builder.Expression()) {
			continue
		}
		eArgs := entry.Arguments()
		bArgs := builder.Arguments()
		if builder.Expression().Text() == "index" && len(eArgs) == 1 &&
			ast.IsPropertyAccessExpression(eArgs[0]) && eArgs[0].Name().Text() == keys[0] &&
			len(bArgs) > 0 && ast.IsStringLiteral(bArgs[0]) {
			out = append(out, bArgs[0].Text())
		}
	}
	return out
}

func fileExists(p string) bool {
	_, err := observed.Stat(p)
	return err == nil
}

// resolveFrom is path.resolve(folder, target).
func resolveFrom(folder string, target string) string {
	if filepath.IsAbs(target) {
		return target
	}
	if target != "" && os.IsPathSeparator(target[0]) {
		return filepath.VolumeName(folder) + target
	}
	return filepath.Join(folder, target)
}

func drizzleKitMigrations(dir string) bool {
	for current := dir; ; {
		for _, name := range drizzleConfigNames {
			data, err := observed.ReadFile(filepath.Join(current, name))
			if err != nil {
				continue
			}
			config := string(data)
			if !drizzleKitConfigRe.Test(config) {
				continue
			}
			out := "./drizzle"
			if m := drizzleConfigOutRe.Exec(config); m != nil && m.Matched[2] {
				out = m.Groups[2]
			}
			return fileExists(resolveFrom(current, out))
		}
		if fileExists(filepath.Join(current, "package.json")) {
			return false
		}
		parent := filepath.Dir(current)
		if parent == current {
			return true
		}
		current = parent
	}
}

func packageRootOf(dir string) string {
	for current := dir; ; {
		if fileExists(filepath.Join(current, "package.json")) {
			return current
		}
		parent := filepath.Dir(current)
		// A manifest above the temporary folder never claims the throwaway projects in it.
		if parent == current || sharedcore.IsTempRoot(observed.FS(), current) {
			return dir
		}
		current = parent
	}
}

// folderEntries is readdirSync: Windows lists a folder in the order of its file system, other systems by name.
func folderEntries(folder string) ([]os.DirEntry, error) {
	if runtime.GOOS != "windows" {
		return observed.ReadDir(folder)
	}
	handle, err := observed.Open(folder)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	return handle.ReadDir(-1)
}

func sqlMigrationsFolder(packageRoot string) string {
	var search func(string, int) string
	search = func(current string, depth int) string {
		entries, err := folderEntries(current)
		if err != nil {
			return ""
		}
		hasSQL := false
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".sql") {
				hasSQL = true
				break
			}
		}
		if sqlMigrationFolderRe.Test(filepath.Base(current)) && hasSQL {
			return current
		}
		if depth == maxMigDepth {
			return ""
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || skippedFolders[e.Name()] {
				continue
			}
			if found := search(filepath.Join(current, e.Name()), depth+1); found != "" {
				return found
			}
		}
		return ""
	}
	found := search(packageRoot, 0)
	if found == "" {
		return ""
	}
	rel, err := filepath.Rel(packageRoot, found)
	if err != nil {
		return ""
	}
	return tspath.NormalizeSlashes(rel)
}

// migrationFolders keeps the folder found per package root for one run, so a project with many index findings is walked
// once.
type migrationFolders struct {
	kit rule.Memo[string, bool]
	sql rule.Memo[string, string]
}

func drizzleMigrationNote(dir string, findingMsg string, folders *migrationFolders) string {
	packageRoot := packageRootOf(dir)
	folder := folders.sql.Get(packageRoot, func() string { return sqlMigrationsFolder(packageRoot) })
	if folder == "" {
		return "This project has no drizzle-kit migrations folder, so write the migration that creates this index by hand."
	}
	creation := ""
	if m := databaseStatementRe.Exec(findingMsg); m != nil && m.Matched[1] {
		creation = " with `" + m.Groups[1] + "`"
	}
	return "This project applies hand-written SQL migrations (" + folder + "), so no index is created until a new migration there creates it" + creation + "; follow the folder's numbering and naming."
}

func drizzleIndexFix(entry *sitefix.File, decl *declarationLink, finding *jsv.Object, folders *migrationFolders) *sitefix.Result {
	suggestionText, ok := finding.Get("suggestion").(string)
	if !ok || entry.Source == nil {
		return nil
	}
	match := plainDrizzleIndexRe.Exec(suggestionText)
	tm := tableMsgRe.Exec(decl.message)
	if match == nil || !match.Matched[2] || tm == nil || !tm.Matched[1] {
		return nil
	}
	indexName, keyList, tableName := match.Groups[1], match.Groups[2], tm.Groups[1]
	offset, ok := offsetOfLineCol(entry, decl.line, decl.column)
	if !ok {
		return nil
	}
	source := entry.Source
	imports := drizzleCoreImports(source)
	if !imports["mysqlTable"] || !imports["index"] {
		return nil
	}
	var call *ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if !ast.IsVariableStatement(stmt) {
			continue
		}
		for _, v := range stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if init := v.Initializer(); init != nil && fixkit.Start(source, init) == offset {
				call = init
				break
			}
		}
		if call != nil {
			break
		}
	}
	if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != "mysqlTable" || len(call.Arguments()) != 3 {
		return nil
	}
	args := call.Arguments()
	name, columns, extras := args[0], args[1], args[2]
	if !ast.IsStringLiteral(name) || name.Text() != tableName || !ast.IsObjectLiteralExpression(columns) || !ast.IsArrowFunction(extras) {
		return nil
	}
	params := tsx.Parameters(extras)
	if len(params) != 1 || !ast.IsIdentifier(params[0].Name()) || params[0].Name().Text() == "index" || !ast.IsArrayLiteralExpression(extras.Body()) {
		return nil
	}
	paramName := params[0].Name().Text()
	rawKeys := strings.Split(keyList, ", ")
	keys := make([]string, len(rawKeys))
	for i, k := range rawKeys {
		keys[i] = strings.TrimPrefix(k, "table.")
	}
	if len(keys) > 2 {
		return nil
	}
	for _, k := range keys {
		if !indexableDrizzleColumn(columns, k, imports) {
			return nil
		}
	}
	elemList := extras.Body().AsArrayLiteralExpression().Elements
	elements := elemList.Nodes
	if len(elements) == 0 || !elemList.HasTrailingComma() || !canAppendDrizzleIndex(elements, paramName, indexName, keys) {
		return nil
	}
	closePos := extras.Body().End() - 1
	start := fixkit.LineStart(entry.Text, closePos)
	if jskit.Trim(entry.Text[start:closePos]) != "" {
		return nil
	}
	indent := fixkit.IndentationAt(entry.Text, fixkit.Start(source, elements[len(elements)-1]))
	eol := "\n"
	if strings.Contains(entry.Text, "\r\n") {
		eol = "\r\n"
	}
	text := indent + strings.ReplaceAll(suggestionText, "table.", paramName+".") + "," + eol
	notes := []string{"Confirm the query plan, existing database indexes, and write cost before generating a migration. This edit only adds the non-unique index declaration."}
	for _, redundant := range redundantDrizzleIndexes(elements, keys) {
		notes = append(notes, "The new index starts with `"+keys[0]+"`, so `"+redundant+"` becomes redundant; drop it in the same migration once the plan confirms.")
	}
	if dir := filepath.Dir(entry.Absolute); entry.Absolute != "" && !folders.kit.Get(dir, func() bool { return drizzleKitMigrations(dir) }) {
		notes = append(notes, drizzleMigrationNote(dir, finding.Str("message"), folders))
	}
	return &sitefix.Result{
		Targets:        []sitefix.Target{{File: decl.file, Edits: []sitefix.Edit{{Start: start, End: start, NewText: text}}}},
		RequiresReview: true,
		Note:           strings.Join(notes, " "),
	}
}

// --- Dispatch ---

func withMigrationNote(fix *sitefix.Result, orm string) *sitefix.Result {
	if fix == nil {
		return nil
	}
	generate := migrationNotes[orm]
	sentence := "Generate a migration for this index (" + generate + ") unless the schema is synchronized from the entities."
	if orm == "prisma" || orm == "drizzle" {
		sentence = "Generate a migration for this index (" + generate + ")."
	}
	fix.Note = joinedNotes(fix.Note, sentence)
	return fix
}

func fixFromDeclaration(input sitefix.Input, folders *migrationFolders) *sitefix.Result {
	if _, ok := input.Finding.Get("suggestion").(string); !ok {
		return nil
	}
	decl := declarationFile(input.Finding)
	if decl == nil || input.Load == nil {
		return nil
	}
	entry := input.Load.Load(decl.file)
	if entry == nil {
		return nil
	}
	if strings.HasSuffix(decl.file, ".prisma") {
		return withMigrationNote(prismaIndexFix(entry, decl, input.Finding), "prisma")
	}
	if strings.HasPrefix(decl.message, "Table `") {
		return withMigrationNote(drizzleIndexFix(entry, decl, input.Finding, folders), "drizzle")
	}
	return withMigrationNote(typeormFromDeclaration(entry, decl, input.Finding), "typeorm")
}

func fixForeignKey(input sitefix.Input, folders *migrationFolders) *sitefix.Result {
	if _, ok := input.Finding.Get("suggestion").(string); !ok {
		return nil
	}
	findingFile := input.Finding.Str("file")
	if findingFile == "" || input.Load == nil {
		return nil
	}
	if strings.HasSuffix(findingFile, ".prisma") {
		return fixFromDeclaration(input, folders)
	}
	entry := input.Load.Load(findingFile)
	if entry == nil || input.Node == nil {
		return nil
	}
	return withMigrationNote(typeormFromProperty(entry, input.Finding, input.Node), "typeorm")
}
