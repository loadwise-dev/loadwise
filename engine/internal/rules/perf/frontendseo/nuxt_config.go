package frontendseo

import (
	"math"
	"path"
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

var configFiles = rule.NewKey[*rule.Memo[string, string]]("frontendseo.configFiles")
var parsedConfigs = rule.NewKey[*rule.Memo[string, *parsedConfig]]("frontendseo.parsedConfigs")

func nullProtoRecord() *rule.Object                             { return rule.NewObject() }
func setOwnProperty(target *rule.Object, key string, value any) { target.Set(key, value) }

func ensureNestedRecord(parent *rule.Object, key string) *rule.Object {
	existing, _ := parent.Get(key)
	if record, ok := existing.(*rule.Object); ok {
		return record
	}
	created := nullProtoRecord()
	setOwnProperty(parent, key, created)
	return created
}

type tomlScanState struct {
	multilineQuote           string
	singleQuote              byte
	bracketDepth, braceDepth int
}

// All delimiters are ASCII. Intermediate offsets stay byte indices until slicing the same text.
func advanceTomlQuote(text string, index int, state *tomlScanState) (int, bool) {
	char := text[index]
	if state.multilineQuote != "" {
		if state.multilineQuote == `"""` && char == '\\' {
			return index + 1, true
		}
		if end, ok := closingQuoteEnd(text, index, state.multilineQuote); ok {
			state.multilineQuote = ""
			return end, true
		}
		return index, true
	}
	if state.singleQuote != 0 {
		if char == '\\' && state.singleQuote == '"' {
			return index + 1, true
		}
		if char == state.singleQuote {
			state.singleQuote = 0
		}
		return index, true
	}
	if strings.HasPrefix(text[index:], `"""`) || strings.HasPrefix(text[index:], "'''") {
		state.multilineQuote = text[index : index+3]
		return index + 2, true
	}
	if char == '"' || char == '\'' {
		state.singleQuote = char
		return index, true
	}
	return 0, false
}

func updateTomlDepth(char byte, state *tomlScanState) {
	switch char {
	case '[':
		state.bracketDepth++
	case ']':
		if state.bracketDepth > 0 {
			state.bracketDepth--
		}
	case '{':
		state.braceDepth++
	case '}':
		if state.braceDepth > 0 {
			state.braceDepth--
		}
	}
}

func splitTomlList(inner string) []string {
	var items []string
	start := 0
	var state tomlScanState
	for index := 0; index < len(inner); index++ {
		if quotedEnd, ok := advanceTomlQuote(inner, index, &state); ok {
			index = quotedEnd
			continue
		}
		char := inner[index]
		if char == ',' && state.bracketDepth == 0 && state.braceDepth == 0 {
			if part := jskit.Trim(inner[start:index]); part != "" {
				items = append(items, part)
			}
			start = index + 1
		} else {
			updateTomlDepth(char, &state)
		}
	}
	if tail := jskit.Trim(inner[start:]); tail != "" {
		items = append(items, tail)
	}
	return items
}

func findTomlEquals(text string) int {
	var quote byte
	for index := 0; index < len(text); index++ {
		char := text[index]
		if quote != 0 {
			if char == '\\' && quote == '"' {
				index++
			} else if char == quote {
				quote = 0
			}
			continue
		}
		if char == '"' || char == '\'' {
			quote = char
			continue
		}
		if char == '=' {
			return index
		}
	}
	return -1
}

func assignTomlPath(target *rule.Object, keyPath string, value any) bool {
	keyParts := splitTomlPath(keyPath)
	if len(keyParts) == 0 || value == rule.Undefined {
		return false
	}
	cursor := target
	for _, part := range keyParts[:len(keyParts)-1] {
		cursor = ensureNestedRecord(cursor, part)
	}
	setOwnProperty(cursor, keyParts[len(keyParts)-1], value)
	return true
}

var (
	tomlOpeningLine      = jsre.MustCompile(`^\r?\n`, "")
	tomlLineContinuation = jsre.MustCompile(`\\\r?\n[ \t\r\n]*`, "g")
	tomlBasicEscape      = jsre.MustCompile(`\\(?:([btnfr"\\])|u([0-9a-fA-F]{4})|U([0-9a-fA-F]{8}))`, "g")
)

func decodeTomlBasicString(raw string, multiline bool) string {
	body := raw
	if multiline {
		body = tomlOpeningLine.Replace(body, func(*jsre.Match) string { return "" })
		body = tomlLineContinuation.Replace(body, func(*jsre.Match) string { return "" })
	}
	pairedEnd := -1
	// Prepared once: ExecFrom copies the whole string for every surrogate pair.
	var input *jsre.Input
	return tomlBasicEscape.Replace(body, func(match *jsre.Match) string {
		if match.Index == pairedEnd {
			return ""
		}
		if simple, ok := match.Group(1); ok {
			switch simple {
			case "b":
				return "\b"
			case "t":
				return "\t"
			case "n":
				return "\n"
			case "f":
				return "\f"
			case "r":
				return "\r"
			default:
				return simple
			}
		}
		hex, ok := match.Group(2)
		if !ok {
			hex = match.Groups[3]
		}
		codePoint, _ := jskit.ParseInt(hex, 16)
		// Adjacent high and low escapes become one code point in a JavaScript string.
		if codePoint >= 0xd800 && codePoint <= 0xdbff {
			if input == nil {
				input = jsre.NewInput(body)
			}
			if next := tomlBasicEscape.ExecInput(input, match.End()); next != nil && next.Index == match.End() {
				low, valid := jskit.ParseInt(next.Groups[2]+next.Groups[3], 16)
				if valid && low >= 0xdc00 && low <= 0xdfff {
					pairedEnd = next.Index
					return string(utf16.DecodeRune(rune(codePoint), rune(low)))
				}
			}
		}
		if codePoint <= 0x10ffff {
			return string(rune(codePoint))
		}
		return match.Groups[0]
	})
}

func parseTomlString(trimmed string) (string, bool) {
	if len(trimmed) >= 6 && strings.HasPrefix(trimmed, `"""`) && strings.HasSuffix(trimmed, `"""`) {
		return decodeTomlBasicString(trimmed[3:len(trimmed)-3], true), true
	}
	if len(trimmed) >= 6 && strings.HasPrefix(trimmed, "'''") && strings.HasSuffix(trimmed, "'''") {
		return tomlOpeningLine.Replace(trimmed[3:len(trimmed)-3], func(*jsre.Match) string { return "" }), true
	}
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		return decodeTomlBasicString(trimmed[1:len(trimmed)-1], false), true
	}
	if len(trimmed) >= 2 && trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'' {
		return trimmed[1 : len(trimmed)-1], true
	}
	return "", false
}

func parseTomlArray(inner string) []any {
	items := []any{}
	for _, item := range splitTomlList(inner) {
		parsed := parseTomlValue(item)
		if parsed == rule.Undefined {
			parsed = nil
		}
		items = append(items, parsed)
	}
	return items
}

func parseTomlInlineTable(inner string) any {
	table := nullProtoRecord()
	for _, entry := range splitTomlList(inner) {
		eqIndex := findTomlEquals(entry)
		if eqIndex <= 0 {
			return rule.Undefined
		}
		value := parseTomlValue(entry[eqIndex+1:])
		if !assignTomlPath(table, entry[:eqIndex], value) {
			return rule.Undefined
		}
	}
	return table
}

var (
	tomlDecimal   = jsre.MustCompile(`^[+-]?\d(?:_?\d)*(?:\.\d(?:_?\d)*)?(?:[eE][+-]?\d(?:_?\d)*)?$`, "")
	tomlHex       = jsre.MustCompile(`^0x[0-9a-fA-F](?:_?[0-9a-fA-F])*$`, "")
	tomlOctal     = jsre.MustCompile(`^0o[0-7](?:_?[0-7])*$`, "")
	tomlBinary    = jsre.MustCompile(`^0b[01](?:_?[01])*$`, "")
	tomlNonFinite = jsre.MustCompile(`^[+-]?(?:inf|nan)$`, "")
)

func parseTomlNumber(trimmed string) any {
	var radix int
	switch {
	case tomlDecimal.Test(trimmed):
		number, _ := jskit.ToNumber(strings.ReplaceAll(trimmed, "_", ""))
		return number
	case tomlHex.Test(trimmed):
		radix = 16
	case tomlOctal.Test(trimmed):
		radix = 8
	case tomlBinary.Test(trimmed):
		radix = 2
	case tomlNonFinite.Test(trimmed):
		return nil
	default:
		return rule.Undefined
	}
	number, _ := jskit.ParseInt(strings.ReplaceAll(trimmed[2:], "_", ""), radix)
	return number
}

func parseTomlValue(raw string) any {
	trimmed := jskit.Trim(raw)
	switch trimmed {
	case "true":
		return true
	case "false":
		return false
	}
	if number := parseTomlNumber(trimmed); number != rule.Undefined {
		return number
	}
	if str, ok := parseTomlString(trimmed); ok {
		return str
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		return parseTomlArray(jskit.Trim(trimmed[1 : len(trimmed)-1]))
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		return parseTomlInlineTable(jskit.Trim(trimmed[1 : len(trimmed)-1]))
	}
	return rule.Undefined
}

func closingQuoteEnd(line string, index int, multilineQuote string) (int, bool) {
	if !strings.HasPrefix(line[index:], multilineQuote) {
		return 0, false
	}
	end := index + 2
	for end+1 < len(line) && line[end+1] == multilineQuote[0] {
		end++
	}
	return end, true
}

func scanTomlLine(line string, state *tomlScanState) string {
	state.singleQuote = 0
	for index := 0; index < len(line); index++ {
		if quotedEnd, ok := advanceTomlQuote(line, index, state); ok {
			index = quotedEnd
			continue
		}
		char := line[index]
		if char == '#' {
			return line[:index]
		}
		updateTomlDepth(char, state)
	}
	return line
}

func splitTomlPath(pathText string) []string {
	var parts []string
	var current strings.Builder
	var quote byte
	for index := 0; index < len(pathText); index++ {
		char := pathText[index]
		if quote != 0 {
			if char == quote {
				quote = 0
			} else {
				current.WriteByte(char)
			}
			continue
		}
		if char == '"' || char == '\'' {
			quote = char
			continue
		}
		if char == '.' {
			if part := jskit.Trim(current.String()); part != "" {
				parts = append(parts, part)
			}
			current.Reset()
			continue
		}
		current.WriteByte(char)
	}
	if part := jskit.Trim(current.String()); part != "" {
		parts = append(parts, part)
	}
	return parts
}

// currentArrayEntry is the table of an array of tables that a nested section extends: its last entry, or a new one.
func currentArrayEntry(parent *rule.Object, key string, array []any) *rule.Object {
	if len(array) > 0 {
		if last, ok := array[len(array)-1].(*rule.Object); ok {
			return last
		}
	}
	next := nullProtoRecord()
	setOwnProperty(parent, key, append(array, next))
	return next
}

func navigateTomlSection(root *rule.Object, sectionParts []string, isArrayTable bool) *rule.Object {
	if len(sectionParts) == 0 {
		return nil
	}
	cursor := root
	for _, part := range sectionParts[:len(sectionParts)-1] {
		existing, _ := cursor.Get(part)
		if array, ok := existing.([]any); ok {
			cursor = currentArrayEntry(cursor, part, array)
			continue
		}
		cursor = ensureNestedRecord(cursor, part)
	}
	lastPart := sectionParts[len(sectionParts)-1]
	if !isArrayTable {
		return ensureNestedRecord(cursor, lastPart)
	}
	existing, _ := cursor.Get(lastPart)
	array, _ := existing.([]any)
	entry := nullProtoRecord()
	setOwnProperty(cursor, lastPart, append(array, entry))
	return entry
}

var tomlLineBreak = jsre.MustCompile(`\r?\n`, "")

// maxTomlNesting is far above any real configuration. Each level reads all the text inside it again, so a value of
// thousands of brackets takes quadratic time.
const maxTomlNesting = 64

func nestsTooDeep(value string) bool {
	depth := 0
	for index := range len(value) {
		switch value[index] {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		}
		if depth > maxTomlNesting {
			return true
		}
	}
	return false
}

func parseSimpleToml(text string) *rule.Object {
	root := nullProtoRecord()
	currentTarget := root
	var scanState tomlScanState
	// A builder, because appending to a string line by line is quadratic on an unclosed bracket.
	var pendingLine strings.Builder
	multiline := func() bool {
		return scanState.multilineQuote != "" || scanState.bracketDepth > 0 || scanState.braceDepth > 0
	}
	for _, rawLine := range tomlLineBreak.Split(text) {
		wasMultiline := multiline()
		code := scanTomlLine(rawLine, &scanState)
		if wasMultiline {
			pendingLine.WriteByte('\n')
		} else {
			pendingLine.Reset()
		}
		pendingLine.WriteString(code)
		if multiline() {
			continue
		}
		line := jskit.Trim(pendingLine.String())
		pendingLine.Reset()
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			isArrayTable := strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]")
			width := 1
			if isArrayTable {
				width = 2
			}
			sectionParts := splitTomlPath(line[width : len(line)-width])
			if next := navigateTomlSection(root, sectionParts, isArrayTable); next != nil {
				currentTarget = next
			}
			continue
		}
		eqIndex := findTomlEquals(line)
		if eqIndex <= 0 {
			continue
		}
		if nestsTooDeep(line[eqIndex+1:]) {
			continue
		}
		value := parseTomlValue(line[eqIndex+1:])
		assignTomlPath(currentTarget, line[:eqIndex], value)
	}
	return root
}

type parsedConfig struct {
	config     *ast.Node
	sourceFile *ast.SourceFile
}

func objectToSourceConfig(configFile string, parsed any) *parsedConfig {
	record, ok := orderedConfigValue(parsed).(*rule.Object)
	if !ok || record == nil {
		return nil
	}
	return parseConfigSource(configFile+".ts", "export default ("+jskit.JSONStringify(record)+")", false)
}

func parseConfigSource(configFile, text string, allowCommonJS bool) *parsedConfig {
	fileName := system.NormalizeSlashes(configFile)
	sourceFile := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, text, core.GetScriptKindFromFileName(fileName))
	config := configObject(sourceFile)
	if config == nil && allowCommonJS {
		config = commonJsConfigObject(sourceFile).effective
	}
	if config == nil {
		return nil
	}
	return &parsedConfig{config, sourceFile}
}

func orderedConfigValue(value any) any {
	switch parsed := value.(type) {
	case float64:
		// JSON.stringify converts overflows to null, including those inside arrays.
		if math.IsInf(parsed, 0) || math.IsNaN(parsed) {
			return nil
		}
	case *rule.Object:
		if parsed != nil {
			for _, key := range parsed.Keys() {
				item, _ := parsed.Get(key)
				parsed.Set(key, orderedConfigValue(item))
			}
		}
	case *collections.OrderedMap[string, any]:
		record := nullProtoRecord()
		for key, item := range parsed.Entries() {
			setOwnProperty(record, key, orderedConfigValue(item))
		}
		return record
	case []any:
		for index, item := range parsed {
			parsed[index] = orderedConfigValue(item)
		}
	}
	return value
}

// YAML aliases may refer to an ancestor. JSON.stringify rejects those cycles but permits repeated subtrees.
func yamlConfigValue(value any, ancestors map[any]bool) (any, bool) {
	var identity any
	switch item := value.(type) {
	case *yamlkit.Object:
		identity = item
	case []any:
		if len(item) == 0 {
			return item, true
		}
		identity = &item[0]
	case nil, bool, string, float64:
		return value, true
	default:
		return nil, false
	}
	if ancestors[identity] {
		return nil, false
	}
	ancestors[identity] = true
	defer delete(ancestors, identity)
	if object, ok := value.(*yamlkit.Object); ok {
		record := nullProtoRecord()
		for _, key := range object.Keys() {
			child, _ := object.Get(key)
			converted, valid := yamlConfigValue(child, ancestors)
			if !valid {
				return nil, false
			}
			setOwnProperty(record, key, converted)
		}
		return record, true
	}
	items := value.([]any)
	result := make([]any, len(items))
	for index, item := range items {
		converted, valid := yamlConfigValue(item, ancestors)
		if !valid {
			return nil, false
		}
		result[index] = converted
	}
	return result, true
}

func parseConfigObject(configFile, text string) *parsedConfig {
	switch jskit.ToLowerCase(path.Ext(configFile)) {
	case ".json", ".jsonc":
		normalized := system.NormalizeSlashes(configFile)
		result, diagnostics := tsoptions.ParseConfigFileTextToJson(normalized, tspath.Path(normalized), text)
		if len(diagnostics) != 0 {
			return nil
		}
		return objectToSourceConfig(configFile, result)
	case ".json5":
		return parseConfigSource(configFile+".ts", "export default ("+text+")", false)
	case ".yaml", ".yml":
		parsed, err := yamlkit.Parse(text, nil, nil)
		if err != nil {
			return nil
		}
		record, valid := yamlConfigValue(parsed, make(map[any]bool))
		if !valid {
			return nil
		}
		return objectToSourceConfig(configFile, record)
	case ".toml":
		return objectToSourceConfig(configFile, parseSimpleToml(text))
	}
	return parseConfigSource(configFile, text, true)
}

// c12 resolves only the first matching config, in its supported extension order.
func nuxtConfigFile(context *rule.Context, root string) string {
	memo := configFiles.InScan(context.Scan, func() *rule.Memo[string, string] { return &rule.Memo[string, string]{} })
	return memo.Get(root, func() string {
		for _, extension := range []string{"js", "mjs", "cjs", "ts", "mts", "cts", "json", "jsonc", "json5", "yaml", "yml", "toml"} {
			file := tspath.CombinePaths(root, "nuxt.config."+extension)
			if context.FS().FileExists(file) || context.FS().DirectoryExists(file) {
				return file
			}
		}
		return ""
	})
}

// Every page of a project reads the same config, so each scan reads and parses it once.
func nuxtConfigValue[Result any](context *rule.Context, configFile string, read func(config *ast.Node, sourceFile *ast.SourceFile) Result) Result {
	var zero Result
	if configFile == "" {
		return zero
	}
	return reportcontextunit.WithSyntax(func() Result {
		memo := parsedConfigs.InScan(context.Scan, func() *rule.Memo[string, *parsedConfig] { return &rule.Memo[string, *parsedConfig]{} })
		parsed := memo.Get(configFile, func() *parsedConfig {
			outcome := readTextOutcome(context.FS(), configFile)
			if outcome.status != "ok" {
				return nil
			}
			return parseConfigObject(configFile, outcome.text)
		})
		if parsed == nil {
			return zero
		}
		return read(parsed.config, parsed.sourceFile)
	})
}

// A source file can be shared by several programs. Reconstruct the CommonJS writes from its
// top-level statements without hanging mutable WeakMap state off compiler nodes.
func cjsWrites(config *ast.Node) cjsScanState {
	sourceFile := ast.GetSourceFileOfNode(config)
	if sourceFile == nil || configObject(sourceFile) != nil {
		return cjsScanState{}
	}
	state := commonJsConfigObject(sourceFile)
	if state.effective != config {
		return cjsScanState{}
	}
	return state
}

func effectiveConfigProperty(config *ast.Node, name string) (*ast.Node, bool) {
	mutated := cjsWrites(config).mutated
	if mutated["*"] || mutated[name] {
		return nil, true
	}
	return coresyntaxast.EffectiveProperty(config, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
}

func constInitializer(name string, sourceFile *ast.SourceFile) *ast.Node {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		list := statement.AsVariableStatement().DeclarationList
		if list.Flags&ast.NodeFlagsConst == 0 {
			continue
		}
		for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
			if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name && declaration.Initializer() != nil {
				return sharedmisc.UnwrapExpression(declaration.Initializer())
			}
		}
	}
	return nil
}

// The root identifier of a member access such as dir.pages, dir['pages'] or dir.pages.slug.
func memberRootIdentifier(expression *ast.Node) *ast.Node {
	for cursor := expression; cursor != nil; {
		if ast.IsPropertyAccessExpression(cursor) || ast.IsElementAccessExpression(cursor) {
			cursor = sharedmisc.UnwrapExpression(cursor.Expression())
			continue
		}
		if ast.IsIdentifier(cursor) {
			return cursor
		}
		return nil
	}
	return nil
}

func targetOfObjectAssign(call *ast.Node) *ast.Node {
	return memberRootIdentifier(isObjectAssignCall(call))
}

// A const object initializer is only its effective value while nothing writes to it. Any member write,
// delete, or Object.assign target makes the final shape unknown, so callers must not resolve the declaration.
func constObjectMutated(name string, sourceFile *ast.SourceFile) bool {
	isTarget := func(root *ast.Node) bool {
		return root != nil && root.Text() == name && !shadowsTopLevelName(root, sourceFile)
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			if ast.IsAssignmentOperator(binary.OperatorToken.Kind) && isTarget(memberRootIdentifier(sharedmisc.UnwrapExpression(binary.Left))) {
				return true
			}
		}
		if ast.IsDeleteExpression(node) && isTarget(memberRootIdentifier(sharedmisc.UnwrapExpression(node.Expression()))) {
			return true
		}
		if ast.IsCallExpression(node) && isTarget(targetOfObjectAssign(node)) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(sourceFile.AsNode())
}

func constBindingValue(name string, sourceFile *ast.SourceFile) (*ast.Node, bool) {
	initializer := constInitializer(name, sourceFile)
	if initializer == nil {
		return nil, false
	}
	isObject := ast.IsObjectLiteralExpression(initializer) || ast.IsArrayLiteralExpression(initializer)
	if isObject && constObjectMutated(name, sourceFile) {
		return nil, true
	}
	return initializer, false
}

func propertyExpression(config *ast.Node, key string, sourceFile *ast.SourceFile) (*ast.Node, bool) {
	if assigned := cjsWrites(config).finalLiterals[key]; assigned != nil {
		return assigned, false
	}
	option, unknown := effectiveConfigProperty(config, key)
	if option == nil || unknown {
		return nil, unknown
	}
	if ast.IsPropertyAssignment(option) {
		value := sharedmisc.UnwrapExpression(option.Initializer())
		if value != nil && ast.IsIdentifier(value) {
			if resolved, unknown := constBindingValue(value.Text(), sourceFile); unknown || resolved != nil {
				return resolved, unknown
			}
		}
		return value, false
	}
	if ast.IsShorthandPropertyAssignment(option) {
		resolved, unknown := constBindingValue(option.Name().Text(), sourceFile)
		return resolved, unknown || resolved == nil
	}
	return nil, true
}

func nestedConfigExpression(root *ast.Node, keys []string, sourceFile *ast.SourceFile) (*ast.Node, bool) {
	current := root
	for _, key := range keys {
		if current == nil {
			return nil, false
		}
		if !ast.IsObjectLiteralExpression(current) {
			return nil, true
		}
		var unknown bool
		current, unknown = propertyExpression(current, key, sourceFile)
		if unknown {
			return nil, true
		}
	}
	return current, false
}

func envOverrideExpression(config *ast.Node, keys []string, sourceFile *ast.SourceFile) (*ast.Node, bool) {
	envName, unknown := propertyExpression(config, "envName", sourceFile)
	if unknown {
		return nil, true
	}
	environment := "production"
	if envName != nil && ast.IsStringLiteralLike(envName) {
		environment = envName.Text()
	}
	if envLayer, unknown := nestedConfigExpression(config, append([]string{"$env", environment}, keys...), sourceFile); unknown || envLayer != nil {
		return envLayer, unknown
	}
	if dollarLayer, unknown := nestedConfigExpression(config, append([]string{"$" + environment}, keys...), sourceFile); unknown || dollarLayer != nil {
		return dollarLayer, unknown
	}
	return nestedConfigExpression(config, keys, sourceFile)
}
