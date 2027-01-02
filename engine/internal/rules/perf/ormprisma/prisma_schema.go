package ormprisma

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/indexrules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	schemamodel "github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type prismaAttribute struct {
	block      bool
	name, args string
}
type prismaArguments struct {
	positional []string
	named      map[string]string
}
type logicalLine struct {
	text  string
	line  int
	raw   string
	depth int
}
type schemaBlock struct {
	kind, name, file string
	line, column     int
	entries          []logicalLine
}
type prismaField struct {
	name, fieldType string
	list, optional  bool
	attributes      []prismaAttribute
	line, column    int
}
type schemaSource struct{ file, text string }
type sourceLocation struct {
	file string
	line int
}

var (
	prismaConfigFiles           = []string{"prisma.config.ts", "prisma.config.mts", "prisma.config.js", "prisma.config.mjs"}
	configuredSchemaPathPattern = jsre.MustCompile("\\bschema\\s*:\\s*['\"`]([^'\"`]+)['\"`]", "")
	attributePattern            = jsre.MustCompile(`@(@?)([\w.]+)`, "g")
	namedArgumentPattern        = jsre.MustCompile(`^(\w+)\s*:([\s\S]*)$`, "")
	quotedValuePattern          = jsre.MustCompile(`^"((?:[^"\\]|\\.)*)"$`, "")
	escapedCharacterPattern     = jsre.MustCompile(`\\(.)`, "g")
	indexKeyPattern             = jsre.MustCompile(`^(\w+)\s*(?:\(([\s\S]*)\))?$`, "")
	rawValuePattern             = jsre.MustCompile(`^raw\(\s*("(?:[^"\\]|\\.)*")\s*\)$`, "")
	schemaLineBreak             = jsre.MustCompile(`\r?\n`, "")
	blockOpening                = jsre.MustCompile(`^(model|view|enum|type|datasource|generator)\s+(\w+)\s*\{(?:(.*)\})?$`, "")
	fieldPattern                = jsre.MustCompile(`^(\w+)\s+(\w+)`, "")
	ignorePattern               = jsre.MustCompile(`^@@ignore\b`, "")
	mapPattern                  = jsre.MustCompile(`^@@map\b`, "")
	qualifierPattern            = jsre.MustCompile(`^@@schema\b`, "")
	previewFeaturesPattern      = jsre.MustCompile(`^previewFeatures\s*=\s*(\[[^\]]*\])`, "")
	providerPattern             = jsre.MustCompile(`^provider\s*=\s*("[^"]*")`, "")
)

// All delimiters are ASCII, so byte offsets can index the original text directly.
func stripComment(line string) string {
	quoted := false
	for index := 0; index < len(line); index++ {
		character := line[index]
		switch {
		case character == '\\' && quoted:
			index++
		case character == '"':
			quoted = !quoted
		case !quoted && character == '/' && index+1 < len(line) && line[index+1] == '/':
			return line[:index]
		}
	}
	return line
}

func depthChange(text string) int {
	depth := 0
	quoted := false
	for index := 0; index < len(text); index++ {
		character := text[index]
		switch {
		case character == '\\' && quoted:
			index++
		case character == '"':
			quoted = !quoted
		case !quoted && (character == '(' || character == '['):
			depth++
		case !quoted && (character == ')' || character == ']'):
			depth--
		}
	}
	return depth
}

// Splits on commas outside quotes, brackets and parentheses.
func splitTopLevel(text string) []string {
	var parts []string
	depth, start := 0, 0
	quoted := false
	for index := 0; index < len(text); index++ {
		character := text[index]
		switch {
		case character == '\\' && quoted:
			index++
		case character == '"':
			quoted = !quoted
		case quoted:
			continue
		case character == '(' || character == '[' || character == '{':
			depth++
		case character == ')' || character == ']' || character == '}':
			depth--
		case character == ',' && depth == 0:
			parts = append(parts, jskit.Trim(text[start:index]))
			start = index + 1
		}
	}
	if last := jskit.Trim(text[start:]); last != "" {
		parts = append(parts, last)
	}
	return parts
}

func closingParenthesis(text string, open int) int {
	depth := 0
	quoted := false
	for index := open; index < len(text); index++ {
		character := text[index]
		switch {
		case character == '\\' && quoted:
			index++
		case character == '"':
			quoted = !quoted
		case quoted:
			continue
		case character == '(':
			depth++
		case character == ')':
			depth--
			if depth == 0 {
				return index
			}
		}
	}
	return len(text)
}

// @id @map("x") @relation(fields: [a]) -> [{ name: 'id' }, { name: 'map', args: '"x"' }, ...]
func readAttributes(text string) []prismaAttribute {
	var attributes []prismaAttribute
	input := jsre.NewInput(text)
	for lastIndex := 0; lastIndex < len(text); {
		match := attributePattern.ExecInput(input, lastIndex)
		if match == nil {
			break
		}
		attribute := prismaAttribute{block: match.Groups[1] == "@", name: match.Groups[2]}
		lastIndex = match.End()
		if lastIndex < len(text) && text[lastIndex] == '(' {
			closeIndex := closingParenthesis(text, lastIndex)
			attribute.args = text[lastIndex+1 : closeIndex]
			lastIndex = closeIndex + 1
		}
		attributes = append(attributes, attribute)
	}
	return attributes
}

func readArguments(text string) prismaArguments {
	arguments := prismaArguments{named: make(map[string]string)}
	for _, part := range splitTopLevel(text) {
		if named := namedArgumentPattern.Exec(part); named != nil {
			arguments.named[named.Groups[1]] = jskit.Trim(named.Groups[2])
		} else {
			arguments.positional = append(arguments.positional, part)
		}
	}
	return arguments
}

func (arguments prismaArguments) namedOrFirst(name string) string {
	if value, ok := arguments.named[name]; ok {
		return value
	}
	if len(arguments.positional) > 0 {
		return arguments.positional[0]
	}
	return ""
}

func unquote(value string) (string, bool) {
	match := quotedValuePattern.Exec(jskit.Trim(value))
	if match == nil {
		return "", false
	}
	return escapedCharacterPattern.Replace(match.Groups[1], func(escape *jsre.Match) string { return escape.Groups[1] }), true
}

func listItems(value string) []string {
	trimmed := jskit.Trim(value)
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") {
		return nil
	}
	return splitTopLevel(trimmed[1 : len(trimmed)-1])
}

// name(ops: raw("gin_trgm_ops")), createdAt(sort: Desc) or a bare field name.
func readIndexKey(item string) *model.SchemaIndexKey {
	match := indexKeyPattern.Exec(item)
	if match == nil {
		return nil
	}
	key := &model.SchemaIndexKey{Column: match.Groups[1]}
	if key.Column == "sort" && match.Groups[2] != "" {
		order := readArguments(match.Groups[2]).positional
		if len(order) > 0 {
			key.Column = order[0]
			if len(order) > 1 {
				key.Direction = jskit.ToLowerCase(order[1])
			}
			return key
		}
	}
	named := readArguments(match.Groups[2]).named
	if direction := named["sort"]; direction != "" {
		key.Direction = jskit.ToLowerCase(direction)
	}
	if ops := named["ops"]; ops != "" {
		if raw := rawValuePattern.Exec(ops); raw != nil {
			key.Opclass, _ = unquote(raw.Groups[1])
		} else {
			key.Opclass = system.SnakeCase(ops)
		}
	}
	return key
}

func readPredicate(value string) string {
	if value == "" {
		return ""
	}
	if raw := rawValuePattern.Exec(value); raw != nil {
		predicate, _ := unquote(raw.Groups[1])
		return predicate
	}
	return value
}

// Joins attribute arguments that continue on following lines, keeping the first line's number.
func logicalLines(text string) []logicalLine {
	var lines []logicalLine
	var pending *logicalLine
	// The continued text is built here: appending to a string line by line is quadratic on an unclosed bracket.
	var continued strings.Builder
	flush := func() {
		pending.text = continued.String()
		lines = append(lines, *pending)
		pending = nil
	}
	for index, raw := range schemaLineBreak.Split(text) {
		content := stripComment(raw)
		if pending != nil {
			continued.WriteString(" " + jskit.Trim(content))
			pending.depth += depthChange(content)
		} else {
			continued.Reset()
			continued.WriteString(content)
			pending = &logicalLine{line: index + 1, raw: raw, depth: depthChange(content)}
		}
		if pending.depth <= 0 {
			flush()
		}
	}
	if pending != nil {
		flush()
	}
	return lines
}

func readBlocks(source schemaSource) []schemaBlock {
	var blocks []schemaBlock
	var current *schemaBlock
	for _, entry := range logicalLines(source.text) {
		trimmed := jskit.Trim(entry.text)
		if current == nil {
			opening := blockOpening.Exec(trimmed)
			if opening == nil {
				continue
			}
			name := opening.Groups[2]
			current = &schemaBlock{kind: opening.Groups[1], name: name, file: source.file, line: entry.line, column: jskit.IndexOf(entry.raw, name) + 1}
			if !opening.Matched[3] {
				continue
			}
			entry.text = jskit.Trim(opening.Groups[3])
			if entry.text != "" {
				current.entries = append(current.entries, entry)
			}
		} else if trimmed != "}" {
			if trimmed != "" {
				entry.text = trimmed
				current.entries = append(current.entries, entry)
			}
			continue
		}
		blocks = append(blocks, *current)
		current = nil
	}
	return blocks
}

func readField(entry logicalLine) *prismaField {
	match := fieldPattern.Exec(entry.text)
	if match == nil {
		return nil
	}
	end := match.End()
	if end < len(entry.text) && entry.text[end] == '(' {
		end = min(len(entry.text), closingParenthesis(entry.text, end)+1)
	}
	list := strings.HasPrefix(entry.text[end:], "[]")
	optional := strings.HasPrefix(entry.text[end:], "?")
	if list {
		end += 2
	} else if optional {
		end++
	}
	column := jskit.IndexOf(entry.raw, entry.text) + 1
	if column == 0 {
		column = jskit.IndexOf(entry.raw, match.Groups[1]) + 1
	}
	return &prismaField{name: match.Groups[1], fieldType: match.Groups[2], list: list, optional: optional, attributes: readAttributes(entry.text[end:]), line: entry.line, column: column}
}

// Prisma accepts a single-field index without brackets: @@index(projectId).
func keysFromList(value string) []model.SchemaIndexKey {
	trimmed := jskit.Trim(value)
	items := []string{trimmed}
	if trimmed == "" || strings.HasPrefix(trimmed, "[") {
		items = listItems(value)
	}
	var keys []model.SchemaIndexKey
	for _, item := range items {
		key := readIndexKey(item)
		if key == nil {
			return nil
		}
		keys = append(keys, *key)
	}
	return keys
}

func blockIndex(attribute prismaAttribute, location sourceLocation) *model.SchemaIndex {
	arguments := readArguments(attribute.args)
	keys := keysFromList(arguments.namedOrFirst("fields"))
	if len(keys) == 0 {
		return nil
	}
	method, ok := arguments.named["type"]
	if !ok {
		method = "BTree"
	}
	method = jskit.ToLowerCase(strings.Trim(method, "\""))
	switch method {
	case "btree", "hash", "gin", "gist", "spgist", "brin":
	default:
		return nil
	}
	mapped, ok := arguments.named["map"]
	if !ok {
		mapped = arguments.named["name"]
	}
	name, _ := unquote(mapped)
	unique := attribute.name != "index" || arguments.named["unique"] == "true"
	index := schemamodel.CreateIndex(schemamodel.IndexInit{Name: name, Keys: keys, Unique: unique, Primary: attribute.name == "id", Method: method, Predicate: readPredicate(arguments.named["where"]), File: location.file, Line: &location.line})
	return &index
}

func mappedName(attribute prismaAttribute) (string, bool) {
	return unquote(readArguments(attribute.args).namedOrFirst("name"))
}

func fieldColumnName(field prismaField) string {
	for _, attribute := range field.attributes {
		if attribute.name == "map" {
			if name, ok := mappedName(attribute); ok {
				return name
			}
			break
		}
	}
	return field.name
}

// relationArguments is the field's first @relation, with the related model filled in from the field type.
func relationArguments(field prismaField) (map[string]string, bool) {
	for _, attribute := range field.attributes {
		if attribute.name != "relation" {
			continue
		}
		relation := readArguments(attribute.args).named
		if _, ok := relation["type"]; !ok {
			relation["type"] = field.fieldType
		}
		return relation, true
	}
	return nil, false
}

func buildModel(block schemaBlock, schema *model.PrismaSchema) *model.SchemaTable {
	var fields []prismaField
	var blockAttributes []logicalLine
	for _, entry := range block.entries {
		if strings.HasPrefix(entry.text, "@@") {
			blockAttributes = append(blockAttributes, entry)
		} else if field := readField(entry); field != nil {
			fields = append(fields, *field)
		}
	}
	tableName, namespace := block.name, ""
	foundMapping, foundNamespace := false, false
	for _, entry := range blockAttributes {
		if ignorePattern.Test(entry.text) {
			return nil
		}
		if !foundMapping && mapPattern.Test(entry.text) {
			foundMapping = true
			if name, ok := mappedName(readAttributes(entry.text)[0]); ok {
				tableName = name
			}
		}
		if !foundNamespace && qualifierPattern.Test(entry.text) {
			foundNamespace = true
			namespace, _ = mappedName(readAttributes(entry.text)[0])
		}
	}
	if namespace != "" {
		tableName = namespace + "." + tableName
	}
	table := schemamodel.CreateTable(schemamodel.TableInit{Name: block.name, DbName: tableName, File: block.file, Line: &block.line, Column: &block.column})
	table.Orm = model.SchemaOrmPrisma
	// An explicit empty mapping is distinct from an omitted mapping in Prisma.
	table.DbName = tableName
	if schema.Dialect != nil {
		table.Dialect = *schema.Dialect
	}
	var relations []map[string]string
	required := map[string]bool{}
	for _, field := range fields {
		scalar := false
		switch field.fieldType {
		case "String", "Boolean", "Int", "BigInt", "Float", "Decimal", "DateTime", "Json", "Bytes", "Unsupported":
			scalar = true
		}
		ignored := false
		for _, attribute := range field.attributes {
			if attribute.name == "ignore" {
				ignored = true
				break
			}
		}
		relationField := !scalar && !schema.Enums.Has(field.fieldType)
		if relationField && field.list && !ignored {
			if schema.ListRelations == nil {
				schema.ListRelations = make(map[[2]string]string)
			}
			schema.ListRelations[[2]string{block.name, field.name}] = field.fieldType
		}
		if relationField {
			if relation, ok := relationArguments(field); ok {
				relations = append(relations, relation)
			}
			continue
		}
		if ignored {
			continue
		}
		columnType := field.fieldType
		if schema.Enums.Has(field.fieldType) {
			columnType = "enum"
		} else if field.list {
			columnType += "[]"
		}
		dbName := fieldColumnName(field)
		column := schemamodel.CreateColumn(schemamodel.ColumnInit{Name: field.name, DbName: dbName, Type: columnType, File: block.file, Line: &field.line, Column: &field.column})
		column.DbName = dbName
		// @db.Text and friends decide how wide a String column really is.
		for _, attribute := range field.attributes {
			if nativeType, ok := strings.CutPrefix(attribute.name, "db."); ok {
				column.NativeType = nativeType
				break
			}
		}
		table.Columns.Set(field.name, column)
		required[field.name] = !field.optional && !field.list
		for _, attribute := range field.attributes {
			if attribute.name != "id" && attribute.name != "unique" {
				continue
			}
			name, _ := unquote(readArguments(attribute.args).named["map"])
			table.Indexes = append(table.Indexes, schemamodel.CreateIndex(schemamodel.IndexInit{Name: name, Keys: []model.SchemaIndexKey{{Column: field.name}}, Unique: true, Primary: attribute.name == "id", File: block.file, Line: &field.line}))
		}
	}
	collectBlockIndexes(blockAttributes, block, table)
	for _, relation := range relations {
		fieldNames := listItems(relation["fields"])
		references := listItems(relation["references"])
		if schema.Prisma8 {
			if index := relation["index"]; len(fieldNames) == len(references) && (index == "" || index == "true") {
				addRelationIndex(table, fieldNames)
			}
			if relation["constraint"] == "false" {
				continue
			}
		}
		setRelationColumns(table, relation["type"], fieldNames, references)
		if schema.RequiredCascades != nil && relation["onDelete"] == "Cascade" && len(fieldNames) == 1 &&
			len(references) == 1 && references[0] != "" && required[fieldNames[0]] {
			column, _ := table.Columns.Get(fieldNames[0])
			schema.RequiredCascades[column.ForeignKey] = true
		}
	}
	return table
}

func setRelationColumns(table *model.SchemaTable, target string, fields, references []string) {
	for position, field := range fields {
		column, ok := table.Columns.Get(field)
		if !ok || position >= len(references) || references[position] == "" {
			continue
		}
		key := &model.ColumnForeignKey{Table: target, Column: references[position], Position: &position}
		// Overlapping relations cannot be disambiguated by the single key on a column.
		if position == 0 && len(fields) > 1 && len(fields) == len(references) && column.ForeignKey == nil {
			key.CompositeColumns = fields
		}
		column.ForeignKey = key
	}
}

func collectBlockIndexes(blockAttributes []logicalLine, block schemaBlock, table *model.SchemaTable) {
	for _, entry := range blockAttributes {
		for _, attribute := range readAttributes(entry.text) {
			if attribute.name != "id" && attribute.name != "unique" && attribute.name != "index" {
				continue
			}
			if index := blockIndex(attribute, sourceLocation{file: block.file, line: entry.line}); index != nil {
				table.Indexes = append(table.Indexes, *index)
			}
		}
	}
}

// readGeneratorBlock records the preview features that the generator's first previewFeatures line turns on.
func readGeneratorBlock(block schemaBlock, schema *model.PrismaSchema) {
	for _, entry := range block.entries {
		features := previewFeaturesPattern.Exec(entry.text)
		if features == nil {
			continue
		}
		for _, item := range listItems(features.Groups[1]) {
			feature, _ := unquote(item)
			switch feature {
			case "strictUndefinedChecks":
				schema.StrictUndefinedChecks = true
			case "nativeDistinct":
				schema.NativeDistinct = true
			}
		}
		break
	}
}

// readDatasourceBlock records the provider of the datasource's first provider line; a later datasource replaces it.
func readDatasourceBlock(block schemaBlock, schema *model.PrismaSchema, providerDialects map[string]string) {
	schema.Provider, schema.Dialect = nil, nil
	for _, entry := range block.entries {
		name, mode, found := strings.Cut(entry.text, "=")
		if found && (strings.TrimSpace(name) == "relationMode" || strings.TrimSpace(name) == "referentialIntegrity") && strings.TrimSpace(mode) != `"foreignKeys"` {
			schema.RequiredCascades = nil
		}
	}
	for _, entry := range block.entries {
		provider := providerPattern.Exec(entry.text)
		if provider == nil {
			continue
		}
		if value, ok := unquote(provider.Groups[1]); ok {
			schema.Provider = &value
			if dialect, known := providerDialects[value]; known {
				schema.Dialect = &dialect
			}
		}
		break
	}
}

func parsePrismaSchema(sources []schemaSource) *model.PrismaSchema {
	var blocks []schemaBlock
	schema := &model.PrismaSchema{Models: jskit.NewMap[string, *model.SchemaTable](), Views: jskit.NewSet[string](), Enums: jskit.NewSet[string]()}
	schema.RequiredCascades = map[*model.ColumnForeignKey]bool{}
	for _, source := range sources {
		const notice = "// This file is automatically generated by Keystone, do not modify it manually."
		firstLine, _, _ := strings.Cut(source.text, "\n")
		if strings.TrimSpace(firstLine) == notice {
			if schema.KeystoneFiles == nil {
				schema.KeystoneFiles = make(map[string]bool)
			}
			schema.KeystoneFiles[source.file] = true
		}
		blocks = append(blocks, readBlocks(source)...)
	}
	for _, source := range sources {
		if isPrismaContract(source.text) {
			schema.Prisma8 = true
			setContractDialect(schema, contractCapabilityPattern.FindStringSubmatch(source.text))
			break
		}
	}
	providerDialects := map[string]string{"postgresql": "postgres", "postgres": "postgres", "cockroachdb": "postgres", "mysql": "mysql", "sqlite": "sqlite", "sqlserver": "sqlserver", "mongodb": "mongo"}
	for _, block := range blocks {
		switch block.kind {
		case "enum":
			schema.Enums.Add(block.name)
		case "view":
			schema.Views.Add(block.name)
		case "generator":
			readGeneratorBlock(block, schema)
		case "datasource":
			readDatasourceBlock(block, schema, providerDialects)
		}
	}
	for _, block := range blocks {
		if block.kind != "model" {
			continue
		}
		if table := buildModel(block, schema); table != nil {
			schema.Models.Set(table.Name, table)
		}
	}
	return schema
}

func readJson(fileSystem vfs.FS, filename string) map[string]any {
	parsed, err := system.ParseJsonFile(fileSystem, filename)
	if err != nil {
		return nil
	}
	manifest, _ := parsed.(map[string]any)
	return manifest
}

func prismaFilesIn(fileSystem vfs.FS, directory string) []string {
	var files []string
	var visit func(string)
	visit = func(folder string) {
		entries := fileSystem.GetAccessibleEntries(folder)
		for _, name := range entries.Files {
			if _, linked := entries.Symlinks[name]; linked || !strings.HasSuffix(name, ".prisma") {
				continue
			}
			filename := tspath.CombinePaths(folder, name)
			if !strings.Contains("/"+filename, "/node_modules/") {
				files = append(files, filename)
			}
		}
		for _, name := range entries.Directories {
			if _, linked := entries.Symlinks[name]; !linked && name != "node_modules" {
				visit(tspath.CombinePaths(folder, name))
			}
		}
	}
	visit(directory)
	jskit.SortStrings(files)
	return files
}

// The schema path a prisma.config file names, such as defineConfig({ schema: 'prisma/schema' }).
// The file is read as text and never executed.
func configuredSchemaPath(fileSystem vfs.FS, root string) string {
	for _, configFile := range prismaConfigFiles {
		text, ok := fileSystem.ReadFile(tspath.CombinePaths(root, configFile))
		if !ok {
			continue
		}
		if configured := configuredSchemaPathPattern.Exec(text); configured != nil {
			return tspath.ResolvePath(root, configured.Groups[1])
		}
		if path := contractSourcePath(text); path != "" {
			return tspath.ResolvePath(root, path)
		}
	}
	return ""
}

// Prisma's own lookup order: package.json#prisma.schema, prisma.config, then prisma/schema.prisma,
// a prisma/schema folder, schema.prisma.
func findPrismaSchemaFiles(fileSystem vfs.FS, root string) []string {
	manifest := readJson(fileSystem, tspath.CombinePaths(root, "package.json"))
	prisma, _ := manifest["prisma"].(map[string]any)
	configFileSchema := configuredSchemaPath(fileSystem, root)
	var candidates []string
	if configured, ok := prisma["schema"].(string); ok {
		candidates = append(candidates, tspath.ResolvePath(root, configured))
	}
	if configFileSchema != "" {
		candidates = append(candidates, configFileSchema)
	}
	candidates = append(candidates, tspath.CombinePaths(root, "prisma", "schema.prisma"), tspath.CombinePaths(root, "prisma", "schema"), tspath.CombinePaths(root, "schema.prisma"))
	for _, candidate := range candidates {
		if fileSystem.FileExists(candidate) {
			return []string{candidate}
		}
		if fileSystem.DirectoryExists(candidate) {
			if files := prismaFilesIn(fileSystem, candidate); len(files) > 0 {
				return files
			}
		}
	}
	return defaultContractFiles(fileSystem, root)
}

// LoadPrismaSchema is loadPrismaSchema; nil where TypeScript returns undefined.
func LoadPrismaSchema(fileSystem vfs.FS, root string) *model.PrismaSchema {
	inventory := inventoryOf(fileSystem)
	if inventory != nil {
		if cached, ok := inventory.schemas.Get(root); ok {
			return cached
		}
	}
	var sources []schemaSource
	var schema *model.PrismaSchema
	for _, file := range findPrismaSchemaFiles(fileSystem, root) {
		if text, ok := fileSystem.ReadFile(file); ok {
			if strings.HasSuffix(file, ".ts") {
				schema = loadEmittedContract(fileSystem, root, file, text)
				break
			}
			sources = append(sources, schemaSource{file: file, text: strings.TrimPrefix(text, "\uFEFF")})
		} else {
			schemamodel.ReportSchemaSkip(underInventory(fileSystem), file, "Could not read the Prisma schema. Its models were skipped.")
		}
	}
	if len(sources) > 0 {
		schema = parsePrismaSchema(sources)
		if schema.Prisma8 && schema.Dialect == nil {
			config := contractConfig(fileSystem, root, sources[0].file)
			setContractDialect(schema, configCapabilityPattern.FindStringSubmatch(config))
		}
	}
	if inventory != nil {
		inventory.schemas.Set(root, schema)
	}
	return schema
}

func keystoneIndexAdvice(finding *rule.Finding) {
	finding.Set("schemaGenerator", "Keystone").
		Set("contextualReason", "Keystone generates this Prisma schema. Direct edits will be overwritten.").
		Set("suggestion", "Review the indexes in your Keystone configuration and regenerate the schema before creating a migration.")
}

// index-missing-foreign-key findings on the schema file itself, which the source scan never visits.
func checkSchemaFile(context *rule.Context, root string) []*rule.Finding {
	schema := LoadPrismaSchema(prismaFileSystem(context), root)
	if schema == nil {
		return nil
	}
	var findings []*rule.Finding
	owners := accountCascadeTargets(schema)
	for _, table := range schema.Models.Values() {
		for _, column := range table.Columns.Values() {
			if column.ForeignKey == nil {
				continue
			}
			finding := indexrules.ForeignKeyFinding(context, table, column.Name, model.SchemaOrmPrisma)
			if finding == nil {
				continue
			}
			located := rule.NewFinding(context.Scan.RelativeToWorkingDirectory(column.File), *column.Line, *column.Column, "index-missing-foreign-key", finding.Message)
			link := perfmisc.DeclarationLinkIn(context.Scan.CurrentDirectory, table)
			related := rule.NewObject().Set("file", link.File).Set("line", link.Line).Set("column", link.Column).Set("message", link.Message)
			located.Set("suggestion", finding.Suggestion).Set("related", []*rule.Object{related})
			if schema.Prisma8 {
				located.Set("message", "No index starts with the foreign key `"+table.Name+"."+column.Name+"` in the Prisma 8 contract. PostgreSQL may scan the referencing table when a referenced row changes.")
				located.Set("prismaVersion", 8).Set("suggestion", "Restore the default relation index or declare a covering index in the contract source, then regenerate the contract.")
			}
			if finding.ContextualReason != nil && *finding.ContextualReason != "" {
				located.Set("contextualReason", *finding.ContextualReason)
			}
			if owners[column.ForeignKey] {
				located.Set("confidence", "confirmed").Set("confidenceReason", evidence.UnindexedOwnerKey)
			}
			if schema.KeystoneFiles[column.File] {
				keystoneIndexAdvice(located)
			}
			findings = append(findings, located)
		}
	}
	return findings
}
