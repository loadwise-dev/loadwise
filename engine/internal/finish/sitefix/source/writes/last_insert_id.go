package writes

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Port of performance/site-fixes/last-insert-id.ts and performance/orm/last-insert-id.ts (insertedIdQuery, constDeclaration).

const (
	lastInsertPrintWidth = 120
	helperName           = "readInsertedId"
	helperFileName       = "read-inserted-id.ts"
	databaseDirName      = "database"
	lastInsertReviewNote = "Check the generated key and its type with your mysql2 settings, including custom typeCast and big-number options. The original lookup runs only when the insert response supplies no ID."
)

var (
	idQueryRe             = jsre.MustCompile(`^\s*select\s+last_insert_id\s*\(\s*\)\s+(?:as\s+)?([A-Za-z_]\w*)\s*(?:;\s*)?$`, "i")
	relativeJsSpecifierRe = jsre.MustCompile(`^\.\.?\/.*\.js$`, "")
	nodeResolutionRe      = jsre.MustCompile(`^node(?:16|18|20|next)$`, "i")
	tsExtensionRe         = jsre.MustCompile(`\.[cm]?ts$`, "")
	mtsCtsExtensionRe     = jsre.MustCompile(`\.[cm]ts$`, "")
	leadingIdCommentRe    = jsre.MustCompile(`^\s*(?://\s*get the last inserted id using raw sql\.?[ \t]*(?:\r?\n)\s*)?$`, "i")
	commentTokenRe        = jsre.MustCompile(`//|/\*`, "")
	leadingSpacesRe       = jsre.MustCompile(`^\s*`, "")
	helperSource          = strings.Join([]string{
		"import { sql, type SQL } from 'drizzle-orm';",
		"",
		"type InsertResult = readonly [{ insertId?: number }, ...unknown[]] | undefined;",
		"",
		"// The mysql2 insert result carries the generated key. LAST_INSERT_ID() answers for the connection that ran the",
		"// insert, so call this inside the same transaction as the insert.",
		"export async function " + helperName + "(",
		"  insertResult: InsertResult,",
		"  database: { execute(query: SQL): Promise<unknown> },",
		"): Promise<number> {",
		"  const insertId = insertResult?.[0]?.insertId;",
		"  if (insertId !== undefined) return insertId;",
		"  const [rows] = (await database.execute(sql`SELECT LAST_INSERT_ID() as id`)) as unknown as [Array<{ id: number }>];",
		"  return rows[0]!.id;",
		"}",
		"",
	}, "\n")
)

type insertedIdSite struct {
	query       *ast.Node
	alias       string
	declaration *ast.Node
	statement   *ast.Node
	insert      *ast.Node
	receiver    *ast.Node
	next        *ast.Node
}

type sharedHelper struct {
	edit   sitefix.Edit
	create *sitefix.Target
}

type extractedId struct {
	result     *ast.Node
	edits      []sitefix.Edit
	usesHelper bool
}

func methodReceiver(call *ast.Node, name string) *ast.Node {
	if call != nil && ast.IsCallExpression(call) &&
		ast.IsPropertyAccessExpression(call.Expression()) &&
		call.Expression().Name().Text() == name &&
		!ast.IsOptionalChain(call) {
		return call.Expression().Expression()
	}
	return nil
}

func constDeclaration(statement *ast.Node) *ast.Node {
	if statement != nil && ast.IsVariableStatement(statement) {
		list := statement.AsVariableStatement().DeclarationList
		if list.Flags&ast.NodeFlagsConst != 0 {
			decls := list.AsVariableDeclarationList().Declarations.Nodes
			if len(decls) == 1 {
				return decls[0]
			}
		}
	}
	return nil
}

func insertedIdQuery(call *ast.Node) *insertedIdSite {
	receiver := methodReceiver(call, "execute")
	if receiver == nil || !ast.IsIdentifier(receiver) || len(call.Arguments()) != 1 {
		return nil
	}
	query := call.Arguments()[0]
	if !ast.IsTaggedTemplateExpression(query) {
		return nil
	}
	tmpl := query.AsTaggedTemplateExpression().Template
	if !ast.IsNoSubstitutionTemplateLiteral(tmpl) {
		return nil
	}
	match := idQueryRe.Exec(tmpl.Text())
	if match == nil {
		return nil
	}
	alias, ok := match.Group(1)
	if !ok {
		return nil
	}
	awaited := tsx.Parent(call)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	declaration := tsx.Parent(awaited)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	list := tsx.Parent(declaration)
	if list == nil {
		return nil
	}
	statement := tsx.Parent(list)
	if statement == nil || !ast.IsVariableStatement(statement) || constDeclaration(statement) != declaration {
		return nil
	}
	block := tsx.Parent(statement)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	siblings := tsx.Statements(block)
	index := slices.Index(siblings, statement)
	if index <= 0 {
		return nil
	}
	insert := siblings[index-1]
	if !ast.IsExpressionStatement(insert) || !ast.IsAwaitExpression(insert.Expression()) {
		return nil
	}
	values := insert.Expression().Expression()
	builder := methodReceiver(values, "values")
	insertReceiver := methodReceiver(builder, "insert")
	if insertReceiver == nil || !ast.IsCallExpression(values) || !ast.IsCallExpression(builder) {
		return nil
	}
	if !ast.IsIdentifier(insertReceiver) || insertReceiver.Text() != receiver.Text() ||
		len(builder.Arguments()) != 1 || len(values.Arguments()) != 1 {
		return nil
	}
	row := values.Arguments()[0]
	if !ast.IsObjectLiteralExpression(row) {
		return nil
	}
	var next *ast.Node
	if index+1 < len(siblings) {
		next = siblings[index+1]
	}
	return &insertedIdSite{
		query:       query,
		alias:       alias,
		declaration: declaration,
		statement:   statement,
		insert:      insert,
		receiver:    receiver,
		next:        next,
	}
}

func firstElement(value *ast.Node, optional bool) *ast.Node {
	element := ast.SkipOuterExpressions(value, ast.OEKAll)
	if element != nil && ast.IsElementAccessExpression(element) {
		ea := element.AsElementAccessExpression()
		if (ea.QuestionDotToken != nil) == optional &&
			ast.IsNumericLiteral(ea.ArgumentExpression) &&
			ea.ArgumentExpression.Text() == "0" {
			return ast.SkipOuterExpressions(ea.Expression, ast.OEKAll)
		}
	}
	return nil
}

func usedElsewhere(block *ast.Node, declaration *ast.Node, use *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsIdentifier(node) {
			if node.Text() == declaration.Text() && node != declaration && node != use {
				found = true
			}
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(block)
	return found
}

func databaseDirectory(absFileName string) string {
	dir := filepath.Dir(absFileName)
	for {
		candidate := filepath.Join(dir, databaseDirName)
		if info, err := observed.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
		if _, err := observed.Stat(filepath.Join(dir, "package.json")); err == nil {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// compilerOptionsNeedExtensions reads the file as TypeScript does: with comments, trailing commas and exact names.
func compilerOptionsNeedExtensions(configFile string, text string) bool {
	type object interface{ Get(string) (any, bool) }
	fileName := tspath.NormalizePath(configFile)
	parsed, _ := tsoptions.ParseConfigFileTextToJson(fileName, tspath.Path(fileName), text)
	config, ok := parsed.(object)
	if !ok {
		return false
	}
	value, _ := config.Get("compilerOptions")
	options, ok := value.(object)
	if !ok {
		return false
	}
	for _, name := range []string{"module", "moduleResolution"} {
		value, _ := options.Get(name)
		if setting, ok := value.(string); ok && nodeResolutionRe.Test(setting) {
			return true
		}
	}
	return false
}

func resolvesLikeNode(absFileName string, load sitefix.Loader) bool {
	if load == nil {
		return false
	}
	dir := filepath.Dir(absFileName)
	for {
		configFile := filepath.Join(dir, "tsconfig.json")
		if config := load.Load(configFile); config != nil {
			return compilerOptionsNeedExtensions(configFile, config.Text)
		}
		if _, err := observed.Stat(filepath.Join(dir, "package.json")); err == nil {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func writesImportExtensions(source *ast.SourceFile, absFileName string, load sitefix.Loader) bool {
	if mtsCtsExtensionRe.Test(absFileName) {
		return true
	}
	for _, stmt := range tsx.Statements(source.AsNode()) {
		var spec *ast.Node
		if ast.IsImportDeclaration(stmt) {
			spec = stmt.AsImportDeclaration().ModuleSpecifier
		} else if ast.IsExportDeclaration(stmt) {
			spec = stmt.AsExportDeclaration().ModuleSpecifier
		}
		if spec != nil && ast.IsStringLiteral(spec) && relativeJsSpecifierRe.Test(spec.Text()) {
			return true
		}
	}
	return resolvesLikeNode(absFileName, load)
}

func importSpecifier(source *ast.SourceFile, absFileName string, helperFile string, load sitefix.Loader) string {
	rel, err := filepath.Rel(filepath.Dir(absFileName), helperFile)
	if err != nil {
		rel = helperFile
	}
	normalized := strings.TrimSuffix(tspath.NormalizeSlashes(rel), ".ts")
	spec := normalized
	if !strings.HasPrefix(spec, ".") {
		spec = "./" + spec
	}
	if writesImportExtensions(source, absFileName, load) {
		return spec + ".js"
	}
	return spec
}

func importEdit(source *ast.SourceFile, text string, specifier string) sitefix.Edit {
	statement := "import { " + helperName + " } from '" + specifier + "';"
	var imports []*ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if ast.IsImportDeclaration(stmt) {
			imports = append(imports, stmt)
		}
	}
	lines := []string{statement}
	if len(imports) == 0 {
		// With no import to follow, the empty line keeps a blank line after the new one.
		lines = append(lines, "")
	}
	return fixkit.NewImportInsertion(text, source, imports, lines)
}

func findSharedHelper(source *ast.SourceFile, text string, absFileName string, reportedFile string, load sitefix.Loader) *sharedHelper {
	if !tsExtensionRe.Test(absFileName) || fixkit.NameTaken(source, helperName) {
		return nil
	}
	dir := databaseDirectory(absFileName)
	if dir == "" {
		return nil
	}
	helperFile := filepath.Join(dir, helperFileName)
	var existing *sitefix.File
	if load != nil {
		existing = load.Load(helperFile)
	}
	if existing != nil && !strings.Contains(existing.Text, "export async function "+helperName+"(") {
		return nil
	}
	reported := helperFile
	if !filepath.IsAbs(reportedFile) {
		// Relative to the folder the run was asked about, which need not be the folder of this process.
		if rel, err := filepath.Rel(filepath.Dir(absFileName), helperFile); err == nil {
			reported = filepath.Join(filepath.Dir(reportedFile), rel)
		}
	}
	var create *sitefix.Target
	if existing == nil {
		create = &sitefix.Target{File: reported, Create: true, Text: helperSource}
	}
	return &sharedHelper{
		edit:   importEdit(source, text, importSpecifier(source, absFileName, helperFile, load)),
		create: create,
	}
}

func insertIdOrLookup(source *ast.SourceFile, site *insertedIdSite, initializer *ast.Node, result *ast.Node, rowAccess string) (sitefix.Edit, bool) {
	declaredQuery := site.declaration.Initializer()
	if declaredQuery == nil {
		return sitefix.Edit{}, false
	}
	initStart := fixkit.Start(source, initializer)
	text := fixkit.TextOf(source, initializer)
	relStart := fixkit.Start(source, result) - initStart
	width := result.End() - fixkit.Start(source, result)
	query := "(" + fixkit.TextOf(source, declaredQuery) + ")"
	original := text[:relStart] + query + text[relStart+width:]
	fallback := original
	if rowAccess != "" {
		fallback = "(" + original + ")" + rowAccess
	}
	insertId := fixkit.TextOf(source, result) + "?.[0]?.insertId"
	sourceText := source.Text()
	lineStart := fixkit.LineStart(sourceText, initStart)
	prefix := sourceText[lineStart:initStart]
	if tsx.UTF16Len(prefix)+tsx.UTF16Len(insertId)+tsx.UTF16Len(fallback)+len(" ?? ;") <= lastInsertPrintWidth {
		return fixkit.ReplaceNode(source, initializer, insertId+" ?? "+fallback), true
	}
	indentMatch := leadingSpacesRe.Exec(prefix)
	indent := "  "
	if indentMatch != nil {
		indent = indentMatch.Groups[0] + "  "
	}
	trivia := sourceText[initializer.Pos():initStart]
	return sitefix.Edit{
		Start:   initializer.Pos() + len(jskit.TrimEnd(trivia)),
		End:     initializer.End(),
		NewText: "\n" + indent + insertId + " ??\n" + indent + fallback,
	}, true
}

func directResult(source *ast.SourceFile, value *ast.Node, site *insertedIdSite) *ast.Node {
	if value == nil || !ast.IsPropertyAccessExpression(value) || ast.IsOptionalChain(value) || value.Name().Text() != site.alias {
		return nil
	}
	row := firstElement(value.Expression(), false)
	if row == nil {
		return nil
	}
	return firstElement(row, false)
}

func directIdRead(source *ast.SourceFile, site *insertedIdSite, initializer *ast.Node, result *ast.Node, helper *sharedHelper) *extractedId {
	var edit sitefix.Edit
	if helper != nil {
		edit = fixkit.ReplaceNode(source, initializer, "await "+helperName+"("+fixkit.TextOf(source, result)+", "+site.receiver.Text()+")")
	} else {
		var ok bool
		edit, ok = insertIdOrLookup(source, site, initializer, result, "")
		if !ok {
			return nil
		}
	}
	return &extractedId{result: result, edits: []sitefix.Edit{edit}, usesHelper: helper != nil}
}

func fallbackAccess(source *ast.SourceFile, site *insertedIdSite, block *ast.Node, extractedName *ast.Node) *ast.Node {
	if site.next == nil {
		return nil
	}
	siblings := tsx.Statements(block)
	nextIndex := slices.Index(siblings, site.next)
	if nextIndex < 0 || nextIndex+1 >= len(siblings) {
		return nil
	}
	next := constDeclaration(siblings[nextIndex+1])
	if next == nil {
		return nil
	}
	convert := next.Initializer()
	if convert == nil || !ast.IsCallExpression(convert) || len(convert.Arguments()) != 1 ||
		fixkit.TextOf(source, convert.Expression()) != "Number" {
		return nil
	}
	fallback := convert.Arguments()[0]
	if !ast.IsBinaryExpression(fallback) || fallback.AsBinaryExpression().OperatorToken.Kind != ast.KindQuestionQuestionToken {
		return nil
	}
	access := fallback.AsBinaryExpression().Left
	if !ast.IsPropertyAccessExpression(access) || access.AsPropertyAccessExpression().QuestionDotToken == nil ||
		access.Name().Text() != site.alias {
		return nil
	}
	if !ast.IsIdentifier(access.Expression()) ||
		access.Expression().Text() != extractedName.Text() ||
		usedElsewhere(block, extractedName, access.Expression()) {
		return nil
	}
	return access
}

func separateRowRead(source *ast.SourceFile, site *insertedIdSite, extracted *ast.Node, initializer *ast.Node, block *ast.Node) *extractedId {
	row := firstElement(ast.SkipOuterExpressions(initializer, ast.OEKAll), true)
	if row == nil {
		return nil
	}
	result := firstElement(row, false)
	if result == nil || tsx.DeclaredType(extracted) != nil || !ast.IsIdentifier(extracted.Name()) {
		return nil
	}
	access := fallbackAccess(source, site, block, extracted.Name())
	if access == nil {
		return nil
	}
	id, ok := fixkit.FreshName(source, extracted.Name().Text()+"Id", nil)
	if !ok {
		return nil
	}
	lookupEdit, ok := insertIdOrLookup(source, site, initializer, result, "?."+site.alias)
	if !ok {
		return nil
	}
	return &extractedId{
		result: result,
		edits: []sitefix.Edit{
			fixkit.ReplaceNode(source, extracted.Name(), id),
			lookupEdit,
			fixkit.ReplaceNode(source, access, id),
		},
	}
}

func extractId(source *ast.SourceFile, site *insertedIdSite, extracted *ast.Node, helper *sharedHelper) *extractedId {
	initializer := extracted.Initializer()
	if initializer == nil {
		return nil
	}
	block := tsx.Parent(site.statement)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	if direct := directResult(source, ast.SkipOuterExpressions(initializer, ast.OEKAll), site); direct != nil {
		return directIdRead(source, site, initializer, direct, helper)
	}
	return separateRowRead(source, site, extracted, initializer, block)
}

func insertResultFix(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	findingFile := input.Finding.Str("file")
	if findingFile == "" {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	call := fixkit.CalleeCall(node)
	if call == nil {
		return nil
	}
	site := insertedIdQuery(call)
	if site == nil {
		return nil
	}
	declarationName := site.declaration.Name()
	if !ast.IsIdentifier(declarationName) {
		return nil
	}
	extracted := constDeclaration(site.next)
	if extracted == nil || extracted.Initializer() == nil {
		return nil
	}
	var helper *sharedHelper
	if site.alias == "id" {
		helper = findSharedHelper(source, text, input.File.Absolute, findingFile, input.Load)
	}
	read := extractId(source, site, extracted, helper)
	if read == nil || read.result == nil || !ast.IsIdentifier(read.result) || read.result.Text() != declarationName.Text() {
		return nil
	}
	if usedElsewhere(tsx.Parent(site.statement), declarationName, read.result) {
		return nil
	}
	leading := text[site.insert.End():fixkit.Start(source, site.statement)]
	if !leadingIdCommentRe.Test(leading) {
		return nil
	}
	if commentTokenRe.Test(fixkit.TextOf(source, site.statement) + fixkit.TextOf(source, extracted.Initializer())) {
		return nil
	}
	insertStart := fixkit.Start(source, site.insert)
	edits := make([]sitefix.Edit, 0, len(read.edits)+2)
	edits = append(edits,
		sitefix.Edit{Start: insertStart, End: insertStart, NewText: "const " + read.result.Text() + " = "},
		sitefix.Edit{Start: site.insert.End(), End: site.statement.End(), NewText: ""},
	)
	edits = append(edits, read.edits...)
	if read.usesHelper && helper != nil {
		targetEdits := append(edits, helper.edit)
		targets := []sitefix.Target{{File: findingFile, Edits: targetEdits}}
		if helper.create != nil {
			targets = append(targets, *helper.create)
		}
		return &sitefix.Result{
			Targets:        targets,
			RequiresReview: true,
			SeparateEdits:  true,
			Note:           "Reads the generated key through " + helperName + ", one shared helper next to the database code (" + helperFileName + "), with the LAST_INSERT_ID() fallback in the same transaction. Remove the sql import here if nothing else uses it. " + lastInsertReviewNote,
		}
	}
	return &sitefix.Result{
		Edits:          edits,
		RequiresReview: true,
		Note:           lastInsertReviewNote,
	}
}
