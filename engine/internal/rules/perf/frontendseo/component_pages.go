package frontendseo

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendfrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Shared by the Nuxt and SvelteKit route rules: where a component sits in its package, what its package depends on,
// and the markup around its script blocks, which the virtual script blanks out.
var (
	// A component whose name says it writes the document head, such as <Seo>, <MetaTags>, <seo-head> or <meta-tags>.
	headComponent         = jsre.MustCompile(`<([A-Z][\w.]*|[a-z][a-z0-9]*(?:-[a-z0-9]+)+)`, "g")
	componentWordBoundary = jsre.MustCompile(`[._\-\d]+|(?<=[a-z])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])`, "")
	// Expressions in markup: Svelte blocks, Vue interpolations and bound or directive attributes.
	svelteExpression  = jsre.MustCompile(`\{([^{}]*(?:\{[^{}]*\}[^{}]*)*)\}`, "g")
	vueBoundAttribute = jsre.MustCompile(`\s(?::[\w.:-]+|v-(?!on:)[\w.:-]+|#[\w.-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`, "g")
	// Quoted strings render constant text rather than reading a name.
	quotedString = jsre.MustCompile(`'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"`, "g")
)

// Whether the package that holds fileName (or an ancestor package) depends on name.
func packageDependsOn(fileSystem vfs.FS, fileName, name string) bool {
	for root, ok := packageRootOf(fileSystem, fileName); ok; {
		if frontendlifecycle.ManifestDependencies(fileSystem, root).Has(name) {
			return true
		}
		parent := tspath.GetDirectoryPath(root)
		if parent == root {
			break
		}
		root, ok = frontendlifecycle.NearestPackageRoot(fileSystem, parent)
	}
	return false
}

// The package root of a file, for reading the package's config and shell files.
func packageRootOf(fileSystem vfs.FS, fileName string) (string, bool) {
	resolved := system.NormalizeSlashes(fileName)
	if !tspath.IsRootedDiskPath(resolved) {
		resolved = tspath.GetNormalizedAbsolutePath(resolved, rule.ScanOf(fileSystem).CurrentDirectory)
	} else {
		resolved = tspath.NormalizePath(resolved)
	}
	return frontendlifecycle.NearestPackageRoot(fileSystem, tspath.GetDirectoryPath(resolved))
}

type componentPaths struct{ component, scoped string }

// The component behind a virtual script and its path inside its package, when the script is one of extension.
func scriptComponent(fileSystem vfs.FS, sourceFile *ast.SourceFile, extension string) *componentPaths {
	component, ok := sharedmisc.ComponentOfScript(sourceFile.FileName())
	if !ok || !strings.HasSuffix(jskit.ToLowerCase(component), extension) {
		return nil
	}
	return &componentPaths{component: component, scoped: frontendlifecycle.PackagePath(fileSystem, component)}
}

type textOutcome struct{ status, text string }

func readTextOutcome(fileSystem vfs.FS, fileName string) textOutcome {
	text, err := system.ReadBoundedSource(fileSystem, fileName, "Project")
	if system.ErrorCode(err) == "ENOENT" {
		return textOutcome{status: "missing"}
	}
	if err != nil {
		return textOutcome{status: "unreadable"}
	}
	return textOutcome{status: "ok", text: text}
}

func readText(fileSystem vfs.FS, fileName string) (string, bool) {
	outcome := readTextOutcome(fileSystem, fileName)
	return outcome.text, outcome.status == "ok"
}

func rawOpeningEnd(text string, from int) int {
	for cursor := from; cursor < len(text); cursor++ {
		character := text[cursor]
		if character == '>' {
			return cursor
		}
		if character == '\'' || character == '"' {
			next := strings.IndexByte(text[cursor+1:], character)
			if next == -1 {
				break
			}
			cursor += 1 + next
		}
	}
	return -1
}

type markupOutcome struct{ status, markup string }

// Keep JavaScript whitespace semantics while searching the original UTF-8
// source. Building a rune index for the entire template dwarfs short scripts.
const componentWhitespace = `[\s\v\p{Zs}\x{2028}\x{2029}\x{FEFF}]`

var (
	componentOpener = regexp.MustCompile(`<!--|<([sS](?i:cript|tyle))(?:` + componentWhitespace + `|[/>])`)
	scriptEnd       = regexp.MustCompile(`</[sS](?i:cript)` + componentWhitespace + `*>`)
	styleEnd        = regexp.MustCompile(`</[sS](?i:tyle)` + componentWhitespace + `*>`)
	commentEnd      = regexp.MustCompile(`--!?>`)
)

func componentMarkupOutcome(fileSystem vfs.FS, fileName string) markupOutcome {
	framework := "Vue"
	if strings.HasSuffix(jskit.ToLowerCase(fileName), ".svelte") {
		framework = "Svelte"
	}
	text, err := system.ReadBoundedSource(fileSystem, fileName, framework)
	if system.ErrorCode(err) == "ENOENT" {
		return markupOutcome{status: "missing"}
	}
	if err != nil {
		return markupOutcome{status: "unreadable"}
	}

	var markup strings.Builder
	cursor := 0
	visitRawBlocks(text, func(start, _, _, end int, _ bool) {
		markup.WriteString(text[cursor:start])
		markup.WriteByte(' ')
		cursor = end
	})
	if cursor == 0 {
		return markupOutcome{status: "ok", markup: text}
	}
	markup.WriteString(text[cursor:])
	return markupOutcome{status: "ok", markup: markup.String()}
}

// Visit script, style and comment ranges in source order without parsing their bodies.
func visitRawBlocks(text string, visit func(start, bodyStart, bodyEnd, end int, script bool)) {
	cursor := 0
	for cursor < len(text) {
		match := componentOpener.FindStringSubmatchIndex(text[cursor:])
		if match == nil {
			return
		}
		start := cursor + match[0]
		bodyStart := cursor + match[1]
		closingTag := commentEnd
		if match[2] >= 0 {
			tagEnd := cursor + match[3]
			openingEnd := rawOpeningEnd(text, tagEnd)
			if openingEnd == -1 {
				visit(start, len(text), len(text), len(text), false)
				return
			}
			bodyStart = openingEnd + 1
			if text[openingEnd-1] == '/' {
				visit(start, bodyStart, bodyStart, bodyStart, false)
				cursor = bodyStart
				continue
			}
			closingTag = styleEnd
			if strings.EqualFold(text[start+1:tagEnd], "script") {
				closingTag = scriptEnd
			}
		}
		close := closingTag.FindStringIndex(text[bodyStart:])
		if close == nil {
			visit(start, bodyStart, len(text), len(text), closingTag == scriptEnd)
			return
		}
		visit(start, bodyStart, bodyStart+close[0], bodyStart+close[1], closingTag == scriptEnd)
		cursor = bodyStart + close[1]
	}
}

// A component's markup with its scripts, styles and comments removed, or undefined when it cannot be read.
func componentMarkup(fileSystem vfs.FS, fileName string) (string, bool) {
	outcome := componentMarkupOutcome(fileSystem, fileName)
	return outcome.markup, outcome.status == "ok"
}

var (
	svelteElementName   = jsre.MustCompile(`^[a-z][\w:-]*$`, "")
	boundEventAttribute = jsre.MustCompile(`^(?::|v-bind:)on[A-Z]`, "")
	spreadPrefix        = jsre.MustCompile(`^\s*\.\.\.\s*(?=\{)`, "")
)

func isSvelteElement(tagName string) bool {
	if strings.HasPrefix(tagName, "svelte:") {
		return tagName == "svelte:body" || tagName == "svelte:document" || tagName == "svelte:window"
	}
	return svelteElementName.Test(tagName)
}

func isEventAttribute(name, dialect, tagName string) bool {
	if dialect == "svelte" {
		return strings.HasPrefix(name, "on:") || (len(name) > 2 && strings.HasPrefix(name, "on") && isSvelteElement(tagName))
	}
	return strings.HasPrefix(name, "@") || name == "v-on" || strings.HasPrefix(name, "v-on:") || boundEventAttribute.Test(name)
}

func parseComponentSource(fileName, text string) *ast.SourceFile {
	kind := core.GetScriptKindFromFileName(fileName)
	if kind == core.ScriptKindUnknown {
		kind = core.ScriptKindTS
	}
	// The Go parser also requires absolute names for snippets outside a program.
	normalized := tspath.GetNormalizedAbsolutePath(system.NormalizeSlashes(fileName), "/")
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}, text, kind)
}

func eventSpreadRanges(markup string, start, end int, tagName string) [][2]int {
	if !isSvelteElement(tagName) {
		return nil
	}
	inner := markup[start+1 : end-1]
	prefix := spreadPrefix.Exec(inner)
	if prefix == nil {
		return nil
	}
	offset := start + prefix.End()
	return reportcontextunit.WithSyntax(func() [][2]int {
		code := "(" + inner[prefix.End():] + ")"
		source := parseComponentSource("svelte-spread.ts", code)
		statements := tsx.Statements(source.AsNode())
		if len(statements) == 0 || !ast.IsExpressionStatement(statements[0]) {
			return nil
		}
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(statements[0].Expression()))
		if !ast.IsObjectLiteralExpression(value) {
			return nil
		}
		var ranges [][2]int
		for _, property := range value.Properties() {
			name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if ok && name != "" && isEventAttribute(name, "svelte", tagName) {
				ranges = append(ranges, [2]int{offset + tsx.Start(source, property), offset + property.End()})
			}
		}
		return ranges
	})
}

// Event callback expressions never contribute to the document's rendered content.
func renderedComponentMarkup(fileSystem vfs.FS, fileName, dialect string) (string, bool) {
	markup, ok := componentMarkup(fileSystem, fileName)
	if !ok {
		return "", false
	}
	var parts strings.Builder
	cursor := 0
	omit := func(start, end int) {
		if cursor < start {
			parts.WriteString(markup[cursor:start])
		}
		parts.WriteByte(' ')
		cursor = end
	}
	// An incomplete template view cannot establish whether a state reference renders. Only a thrown error is
	// swallowed: a function that is not ported yet must still block the job.
	defer func() {
		if thrown := recover(); thrown != nil {
			if _, notPorted := thrown.(rule.NotPortedError); notPorted {
				panic(thrown)
			}
		}
	}()
	template.TemplateDocument(fileName, markup, template.TemplateDialect(dialect), &template.TemplateDocumentOptions{
		Observers: &template.TemplateObservers{
			Attribute: func(name string, start, end int, tagName string) {
				if name == "..." && dialect == "svelte" {
					for _, bounds := range eventSpreadRanges(markup, start, end, tagName) {
						omit(bounds[0], bounds[1])
					}
				} else if isEventAttribute(name, dialect, tagName) {
					omit(start, end)
				}
			},
		},
	})
	parts.WriteString(markup[cursor:])
	return parts.String(), true
}

// Copy ranges left to right. Replacing joined text can partly strip a tag like <scr<script>ipt>.
// A scanner emits only the ranges it never claimed, so removing markup cannot rebuild a tag.
func stripMarkupRanges(markup string, endOfMatch func(int) int) string {
	var parts strings.Builder
	cursor := 0
	for from := 0; from < len(markup); {
		index := strings.IndexByte(markup[from:], '<')
		if index == -1 {
			break
		}
		start := from + index
		end := endOfMatch(start)
		if end == -1 {
			from = start + 1
			continue
		}
		parts.WriteString(markup[cursor:start])
		cursor = end
		from = end
	}
	parts.WriteString(markup[cursor:])
	return parts.String()
}

// Markup with every complete tag removed, left to right.
func stripHtmlTags(markup string) string {
	return stripMarkupRanges(markup, func(start int) int {
		end := strings.IndexByte(markup[start+1:], '>')
		if end == -1 {
			return -1
		}
		return start + 1 + end + 1
	})
}

func rendersHeadComponent(markup string) bool {
	for _, match := range headComponent.All(markup) {
		name := match.Groups[1]
		if strings.ReplaceAll(jskit.ToLowerCase(name), "-", "") == "metatags" {
			return true
		}
		words := componentWordBoundary.Split(name)
		switch jskit.ToLowerCase(words[len(words)-1]) {
		case "seo", "meta", "head", "title":
			return true
		}
	}
	return false
}

func markupExpressions(markup, dialect string) []string {
	if dialect == "svelte" {
		var expressions []string
		for _, match := range svelteExpression.All(markup) {
			expressions = append(expressions, match.Groups[1])
		}
		return expressions
	}
	expressions := frontendfrontend.InterpolationExpressions(markup)
	for _, match := range vueBoundAttribute.All(markup) {
		expression, ok := match.Group(1)
		if !ok {
			expression = match.Groups[2]
		}
		expressions = append(expressions, expression)
	}
	return expressions
}

func collectBindingInfo(name *ast.Node, source *ast.SourceFile, names *jskit.Set[string], reads *[]string) {
	if name == nil {
		return
	}
	if ast.IsIdentifier(name) {
		names.Add(name.Text())
		return
	}
	if ast.IsObjectBindingPattern(name) || ast.IsArrayBindingPattern(name) {
		for _, element := range name.Elements() {
			if !ast.IsBindingElement(element) {
				continue
			}
			if property := element.PropertyName(); property != nil && ast.IsComputedPropertyName(property) {
				*reads = append(*reads, tsx.Text(source, property.Expression()))
			}
			if initializer := tsx.Unreparse(element.Initializer()); initializer != nil {
				*reads = append(*reads, tsx.Text(source, initializer))
			}
			collectBindingInfo(element.Name(), source, names, reads)
		}
	}
}

// A v-for or #each binding arrives as markup text, outside the program, so it is parsed on its own.
func analyzeBinding(binding string) (*jskit.Set[string], []string) {
	names := jskit.NewSet[string]()
	var reads []string
	source := parseComponentSource("binding.ts", "function _("+binding+") {}")
	statements := tsx.Statements(source.AsNode())
	if len(statements) > 0 && ast.IsFunctionDeclaration(statements[0]) {
		for _, parameter := range tsx.Parameters(statements[0]) {
			if initializer := tsx.Unreparse(parameter.Initializer()); initializer != nil {
				reads = append(reads, tsx.Text(source, initializer))
			}
			collectBindingInfo(parameter.Name(), source, names, &reads)
		}
	}
	return names, reads
}

// items in items.value or { active: items } reads the binding, unlike { items: true }, row.items or { get items() {} }.
func identifierIsRead(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if parent == nil {
		return true
	}
	if (ast.IsPropertyAccessExpression(parent) || ast.IsPropertyAssignment(parent) || ast.IsMethodDeclaration(parent) ||
		ast.IsGetAccessorDeclaration(parent) || ast.IsSetAccessorDeclaration(parent)) && parent.Name() == node {
		return false
	}
	return !ast.IsQualifiedName(parent) && !ast.IsTypeNode(parent)
}

// items.length, the supplemental count a page may show without serving it in its document.
func readsLength(node *ast.Node) bool {
	access := tsx.Parent(node)
	return access != nil && ast.IsPropertyAccessExpression(access) && tsx.Unreparse(access.Expression()) == node && access.Name().Text() == "length"
}

// Keep the text check when the expression does not parse, such as a Svelte {#if} block.
func expressionReadsName(expression, name string, ignoreCount bool) (bool, bool) {
	source := parseComponentSource("markup.ts", "("+expression+");")
	statements := tsx.Statements(source.AsNode())
	if len(statements) == 0 || !ast.IsExpressionStatement(statements[0]) || !ast.IsParenthesizedExpression(statements[0].Expression()) {
		return false, false
	}
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsIdentifier(node) && node.Text() == name && identifierIsRead(node) && !(ignoreCount && readsLength(node)) {
			found = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(statements[0].Expression().Expression())
	return found, true
}

var (
	vForTag       = jsre.MustCompile(`<([A-Za-z][\w:-]*)\b[^>]*\bv-for\s*=\s*(?:"([^"]*)"|'([^']*)')[^>]*>`, "g")
	vForSeparator = jsre.MustCompile(`\s(?:in|of)\s+`, "")
	vForAttribute = jsre.MustCompile(`\bv-for\s*=\s*(?:"[^"]*"|'[^']*')`, "")
)

func unshadowedVueMarkup(markup, name string) string {
	tags, closings := newVForTags(markup), newClosingTags(markup)
	var result strings.Builder
	copied, cursor := 0, 0
	for match := tags.next(cursor); match != nil; match = tags.next(cursor) {
		cursor = match.End()
		expr, double := match.Group(2)
		quote := "\""
		if !double {
			expr = match.Groups[3]
			quote = "'"
		}
		sep := vForSeparator.Exec(expr)
		if sep == nil {
			continue
		}
		binding := jskit.Trim(expr[:sep.Index])
		if strings.HasPrefix(binding, "(") && strings.HasSuffix(binding, ")") {
			binding = binding[1 : len(binding)-1]
		}
		names, reads := analyzeBinding(binding)
		rhs := expr[sep.End():]
		result.WriteString(markup[copied:match.Index])
		if names.Has(name) {
			if !strings.HasSuffix(match.Groups[0], "/>") {
				cursor = closings.end(match.Groups[1], cursor)
			}
			result.WriteString("{{ " + rhs + " }}")
			copied = cursor
			continue
		}
		sanitized := strings.Join(append(reads, rhs), ", ")
		result.WriteString(vForAttribute.Replace(match.Groups[0], func(attribute *jsre.Match) string {
			// The TS passes a replacement string and the pattern has no capturing groups.
			return strings.NewReplacer("$$", "$", "$&", attribute.Groups[0], "$`", match.Groups[0][:attribute.Index], "$'", match.Groups[0][attribute.End():]).Replace("v-for=" + quote + sanitized + quote)
		}))
		copied = cursor
	}
	result.WriteString(markup[copied:])
	return result.String()
}

var eachSeparator = jsre.MustCompile(`\sas\s+`, "")

// eachOpening is the next `\{#each\s+` of markup and where it ends; start is -1 when there is none.
func eachOpening(markup string) (start, end int) {
	const keyword = "{#each"
	for from := 0; ; {
		found := strings.Index(markup[from:], keyword)
		if found == -1 {
			return -1, -1
		}
		start = from + found
		from = start + len(keyword)
		if header := jskit.TrimStart(markup[from:]); len(header) < len(markup)-from {
			return start, len(markup) - len(header)
		}
	}
}

// eachBlockToken is the next `\{(#each\b|:else\}|\/each\s*\})` of markup at or after from, told apart by its second
// byte; kind is 0 when there is none. It is read by hand, as a regular expression copies the whole markup.
func eachBlockToken(markup string, from int) (start, end int, kind byte) {
	for {
		found := strings.IndexByte(markup[from:], '{')
		if found == -1 {
			return 0, 0, 0
		}
		start = from + found
		from = start + 1
		rest := markup[from:]
		switch {
		case strings.HasPrefix(rest, "#each") && (len(rest) == len("#each") || !isWordByte(rest[len("#each")])):
			return start, from + len("#each"), '#'
		case strings.HasPrefix(rest, ":else}"):
			return start, from + len(":else}"), ':'
		case strings.HasPrefix(rest, "/each"):
			if closer := jskit.TrimStart(rest[len("/each"):]); strings.HasPrefix(closer, "}") {
				return start, len(markup) - len(closer) + 1, '/'
			}
		}
	}
}

// The fallback markup runs against the outer scope, so it must survive the rewrite that masks the binding.
func eachBlockBounds(markup string, from int) (closeStart, closeEnd, elseEnd int) {
	depth := 1
	elseEnd = -1
	for start, end, kind := eachBlockToken(markup, from); kind != 0; start, end, kind = eachBlockToken(markup, end) {
		switch kind {
		case '#':
			depth++
		case ':':
			if depth == 1 {
				elseEnd = end
			}
		default:
			depth--
			if depth == 0 {
				return start, end, elseEnd
			}
		}
	}
	return len(markup), len(markup), elseEnd
}

func splitEachClause(clause string) (binding, key string) {
	trimmed := jskit.TrimEnd(clause)
	if !strings.HasSuffix(trimmed, ")") {
		return trimmed, ""
	}
	depth := 0
	for i := len(trimmed) - 1; i >= 0; i-- {
		switch trimmed[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return jskit.TrimEnd(trimmed[:i]), trimmed[i+1 : len(trimmed)-1]
			}
		}
	}
	return trimmed, ""
}

func unshadowedSvelteMarkup(markup, name string) string {
	var result strings.Builder
	rest := markup
	for start, headerStart := eachOpening(rest); start != -1; start, headerStart = eachOpening(rest) {
		end := collections.ClosingBracketBytes(rest, start)
		if end == -1 {
			break
		}
		header := rest[headerStart : end-1]
		separator := eachSeparator.Exec(header)
		if separator == nil {
			result.WriteString(rest[:end])
			rest = rest[end:]
			continue
		}
		collection := jskit.TrimEnd(header[:separator.Index])
		binding, key := splitEachClause(header[separator.End():])
		names, reads := analyzeBinding(binding)
		result.WriteString(rest[:start])
		if names.Has(name) {
			closeStart, closeEnd, elseEnd := eachBlockBounds(rest, end)
			result.WriteString("{" + collection + "}")
			// The fallback is read again, as it may open blocks of its own.
			if elseEnd != -1 {
				rest = rest[elseEnd:closeStart] + rest[closeEnd:]
			} else {
				rest = rest[closeEnd:]
			}
			continue
		}
		expressions := append([]string{collection}, reads...)
		if key != "" {
			expressions = append(expressions, key)
		}
		result.WriteString("{" + strings.Join(expressions, "}{") + "}")
		rest = rest[end:]
	}
	result.WriteString(rest)
	return result.String()
}

func unshadowedMarkup(markup, dialect, name string) string {
	if dialect == "vue" && strings.Contains(markup, "v-for") {
		return unshadowedVueMarkup(markup, name)
	}
	if dialect == "svelte" && strings.Contains(markup, "{#each") {
		return unshadowedSvelteMarkup(markup, name)
	}
	return markup
}

// Whether markup reads name in an expression, not just as text.
func markupReads(markup, dialect, name string, ignoreCount ...bool) bool {
	if !strings.Contains(markup, name) {
		return false
	}
	word := `(?<![\w$.])` + system.EscapeRegExp(name) + `(?![\w$])`
	value := jsre.MustCompile(word, "")
	var count *jsre.Regexp
	if len(ignoreCount) > 0 && ignoreCount[0] {
		count = jsre.MustCompile(word+`\s*(?:\?\.|\.)\s*length(?![\w$])`, "g")
	}
	for _, expression := range markupExpressions(unshadowedMarkup(markup, dialect, name), dialect) {
		code := quotedString.Replace(expression, func(*jsre.Match) string { return "''" })
		// The text check is a cheap gate; the parsed check then drops property keys and member names.
		if !value.Test(code) {
			continue
		}
		if found, parsed := expressionReadsName(code, name, count != nil); parsed {
			if found {
				return true
			}
			continue
		}
		if count != nil {
			code = count.Replace(code, func(*jsre.Match) string { return "" })
		}
		if value.Test(code) {
			return true
		}
	}
	return false
}

// Whether a state's initial value holds no content yet: none, a literal, or an empty array or object.
func startsEmpty(initial *ast.Node) bool {
	if initial == nil {
		return true
	}
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(initial))
	if ast.IsArrayLiteralExpression(value) {
		return len(value.Elements()) == 0
	}
	if ast.IsObjectLiteralExpression(value) {
		return len(value.Properties()) == 0
	}
	return evidencefrontendseo.IsLiteralValue(value)
}

func excludeSetupPopulated(states *jskit.Set[string], sourceFile *ast.SourceFile, stateWrite evidencefrontendseo.StateWrite) {
	prefilled := jskit.NewSet[string]()
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		// A Svelte legacy reactive assignment at script scope also runs on the server.
		setup := statement
		if ast.IsLabeledStatement(statement) && statement.Label().Text() == "$" {
			setup = statement.AsLabeledStatement().Statement
		}
		if !ast.IsExpressionStatement(setup) {
			continue
		}
		write := stateWrite(sharedmisc.UnwrapExpression(tsx.Unreparse(setup.Expression())))
		if write == nil {
			continue
		}
		// Both callers return only state and value, omitting the optional append flag.
		if !startsEmpty(write.Value) {
			prefilled.Add(write.State)
		} else {
			prefilled.Delete(write.State)
		}
	}
	for _, state := range prefilled.Values() {
		states.Delete(state)
	}
}

// Resolve the binding so that a parameter or nested declaration cannot stand in for a top-level helper.
func topLevelFunctionBody(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if ast.IsFunctionDeclaration(declaration) {
		if ast.IsSourceFile(tsx.Parent(declaration)) {
			return declaration.Body()
		}
		return nil
	}
	if !ast.IsVariableDeclaration(declaration) || !ast.IsVariableDeclarationList(tsx.Parent(declaration)) {
		return nil
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) || !ast.IsSourceFile(tsx.Parent(statement)) {
		return nil
	}
	initial := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	if initial != nil && (ast.IsArrowFunction(initial) || ast.IsFunctionExpression(initial)) {
		return tsx.Unreparse(initial.Body())
	}
	return nil
}

// The body of a lifecycle hook's callback, such as onMount(async () => { ... }) or onMounted(fetchPosts).
func hookCallbackBody(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	callback := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
	if callback == nil {
		return nil
	}
	if ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback) {
		return tsx.Unreparse(callback.Body())
	}
	// A named callback declared in the same script: onMounted(populate).
	if ast.IsIdentifier(callback) {
		return topLevelFunctionBody(callback, typeChecker)
	}
	return nil
}

// One scan of a component script for client-only fetches.
type clientFetchScan struct {
	sourceFile *ast.SourceFile
	mountBody  func(call *ast.Node) *ast.Node
	stateWrite evidencefrontendseo.StateWrite
	isFetch    func(callee *ast.Node) bool
	isRendered func(state string) bool
	checker    *checker.Checker
	visit      func(found *evidencefrontendseo.ClientFetch)
}

// Each fetch that fills rendered state from a mount callback the script reaches, including the callbacks of local
// helpers it calls. A helper the component never calls is not visited.
func forEachClientFetch(scan clientFetchScan) {
	inspected := map[*ast.Node]bool{}
	var inspect func(*ast.Node)
	inspect = func(body *ast.Node) {
		if inspected[body] {
			return
		}
		inspected[body] = true
		found := evidencefrontendseo.ContentFetch(body, scan.stateWrite, scan.isFetch, scan.isRendered, scan.checker)
		if found != nil {
			scan.visit(found)
		}
		// A helper the hook body calls runs in the browser too, so its fetch fills the same state.
		var helperCalls func(*ast.Node)
		helperCalls = func(node *ast.Node) {
			tsx.ForEachChild(node, func(child *ast.Node) {
				// An inner function runs only when something calls it, which contentFetch already checks.
				if ast.IsFunctionLike(child) {
					return
				}
				if ast.IsCallExpression(child) {
					callee := sharedmisc.UnwrapExpression(tsx.Unreparse(child.Expression()))
					if callee != nil && ast.IsIdentifier(callee) {
						if helper := topLevelFunctionBody(callee, scan.checker); helper != nil {
							inspect(helper)
						}
					}
				}
				helperCalls(child)
			})
		}
		helperCalls(body)
	}
	followedBodies := map[*ast.Node]bool{}
	var follow func(*ast.Node)
	follow = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) {
			if body := scan.mountBody(node); body != nil {
				inspect(body)
			}
			callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
			if callee != nil && ast.IsIdentifier(callee) {
				if helper := topLevelFunctionBody(callee, scan.checker); helper != nil && !followedBodies[helper] {
					followedBodies[helper] = true
					// Setup code runs on the server, so only a hook it registers makes its fetch client-only.
					follow(helper)
				}
			}
		}
		tsx.ForEachChild(node, follow)
	}
	for _, statement := range tsx.Statements(scan.sourceFile.AsNode()) {
		follow(statement)
	}
}

// The node a finding about the whole component points at: its first script statement.
func firstScriptStatement(sourceFile *ast.SourceFile) *ast.Node {
	statements := tsx.Statements(sourceFile.AsNode())
	// The empty export after the component text is the script's last statement, never one the author wrote, so it
	// is the anchor only for a script that holds no statement but a comment.
	if len(statements) > 1 || len(statements) == 1 && ast.IsExportDeclaration(statements[0]) {
		return statements[0]
	}
	return nil
}
