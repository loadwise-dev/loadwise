// Port of lib/security/files/server-template-markup.ts.
package filesci

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Raw (unescaped) output markers of server-side template engines for template-raw-html-binding:
// ejs `<%-`, eta `<%~`, Handlebars and Mustache `{{{` and `{{&`, Nunjucks `| safe`, Pug `!=` and `!{`.

type serverTemplateEngine struct {
	read     func(text string) []RawOutput
	isExempt func(expression string) bool
}

// Layouts insert the already rendered page under these names: express-ejs-layouts and
// express-handlebars `body`, eta `it.body`, Eleventy `content`.
var layoutValues = jskit.NewSet("body", "content", "it.body", "locals.body")

// Pug has no layout local; Eleventy still passes `content` to Pug layouts. Express 2 Jade layouts used `body`.
var pugLayoutValues = jskit.NewSet("content")

// Partial and layout helpers return markup rendered by the engine itself, already escaped.
var layoutHelpers = jskit.NewSet("block", "defineContent", "include", "includeAsync", "includeFile", "partial")
var sanitizerNames = jskit.NewSet("filterXSS", "sanitize", "sanitizeHtml", "xss")
var quotedLiteral = jsre.MustCompile(`^(?:'[^']*'|"[^"]*")$`, "")

// Nunjucks' built-in `escape` (alias `e`) HTML-escapes the value before `safe` marks it.
var nunjucksSanitizingFilters = jskit.NewSet("filterXSS", "sanitize", "sanitizeHtml", "xss", "e", "escape")

var trailingSemicolon = jsre.MustCompile(`;\s*$`, "")
var leadingParenthesis = jsre.MustCompile(`^\(\s*`, "")
var whitespaceRun = jsre.MustCompile(`\s+`, "")
var leadingFilterName = jsre.MustCompile(`^\s*(\w+)`, "")
var trailingTagMarker = jsre.MustCompile(`[-_]$`, "")
var mustacheTags = jsre.MustCompile(`\{\{\{([^{}]*?)\}\}\}|\{\{&([^{}]*?)\}\}`, "g")

func tagOutputs(text string, opener textMatcher, closer textMatcher) []RawOutput {
	outputs := []RawOutput{}
	for _, found := range delimited(text, opener, closer) {
		outputs = append(outputs, RawOutput{Offset: found.offset, Expression: jskit.Trim(found.body)})
	}
	return outputs
}

func collect(text string, pattern *jsre.Regexp) []RawOutput {
	outputs := []RawOutput{}
	for _, match := range pattern.All(text) {
		expression, found := match.Group(1)
		if !found {
			expression, _ = match.Group(2)
		}
		outputs = append(outputs, RawOutput{Offset: match.Index, Expression: jskit.Trim(expression)})
	}
	return outputs
}

func readEjs(text string) []RawOutput {
	return tagOutputs(blank(text, literalMatcher("<%#"), literalMatcher("%>")), literalMatcher("<%-"), optionalLeadMatcher("%>"))
}

// etaTagHeader is `/<%[-_]?\s*(~)?/y` at `open`, where the text starts with `<%`: the length of the match and whether
// the `~` group took part.
func etaTagHeader(text string, open int) (length int, tilde bool) {
	position := open + 2
	if position < len(text) && (text[position] == '-' || text[position] == '_') {
		position++
	}
	for position < len(text) {
		character, size := firstRune(text[position:])
		if !jskit.IsWhitespace(character) {
			break
		}
		position += size
	}
	if position < len(text) && text[position] == '~' {
		tilde = true
		position++
	}
	return position - open, tilde
}

// Eta ends a tag at the first `%>` outside strings and `/* */` comments, so a marker inside another
// tag's string or comment is not a tag. An unclosed tag or string ends the scan, as Eta rejects it.
func etaTagEnd(text string, start int) int {
	index := start
	for index < len(text) {
		character := text[index]
		if character == '%' && index+1 < len(text) && text[index+1] == '>' {
			return index
		}
		if character == '"' || character == '\'' || character == '`' {
			index = closingQuote(text, index)
		} else if character == '/' && index+1 < len(text) && text[index+1] == '*' {
			commentEnd := indexFrom(text, "*/", index+2)
			if commentEnd < 0 {
				index = -1
			} else {
				index = commentEnd + 1
			}
		}
		if index < 0 {
			return -1
		}
		index++
	}
	return -1
}

// In eta `<%-` only trims whitespace; `~` is the raw output prefix. `<%/* ... */%>` is a comment.
func readEta(text string) []RawOutput {
	outputs := []RawOutput{}
	for open := strings.Index(text, "<%"); open >= 0; {
		headerLength, tilde := etaTagHeader(text, open)
		bodyStart := open + headerLength
		close := etaTagEnd(text, bodyStart)
		if close < 0 {
			break
		}
		if tilde {
			body := trailingTagMarker.Replace(text[bodyStart:close], func(*jsre.Match) string { return "" })
			outputs = append(outputs, RawOutput{Offset: open, Expression: jskit.Trim(body)})
		}
		open = indexFrom(text, "<%", close+2)
	}
	return outputs
}

func readMustache(text string) []RawOutput {
	visible := blank(text, literalMatcher("{{!"), literalMatcher("}}"))
	// A set-delimiter tag changes the markers for the rest of the file.
	delimiterChange := strings.Index(visible, "{{=")
	scanned := visible
	if delimiterChange >= 0 {
		scanned = visible[:delimiterChange]
	}
	return collect(scanned, mustacheTags)
}

func calleeName(callee *ast.Node) (string, bool) {
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

// scriptValue parses `(expression);`; nil is `undefined`. The returned node belongs to a source file that stays alive
// with it.
func scriptValue(expression string) *ast.Node {
	source := "(" + trailingSemicolon.Replace(expression, func(*jsre.Match) string { return "" }) + ");"
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/template.ts", Path: tspath.Path("/template.ts")}, source, core.ScriptKindTS)
	if len(parsed.Diagnostics()) > 0 || len(parsed.Statements.Nodes) != 1 || !ast.IsExpressionStatement(parsed.Statements.Nodes[0]) {
		return nil
	}
	value := ast.SkipOuterExpressions(parsed.Statements.Nodes[0].Expression(), ast.OEKAll)
	if ast.IsAwaitExpression(value) {
		value = ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
	}
	// ejs-mate writes `block('head').toString()`.
	if ast.IsCallExpression(value) &&
		len(value.Arguments()) == 0 &&
		ast.IsPropertyAccessExpression(value.Expression()) &&
		value.Expression().Name().Text() == "toString" {
		value = ast.SkipOuterExpressions(value.Expression().Expression(), ast.OEKAll)
	}
	return value
}

// ejs and eta (and Pug, with its own layout names) output JavaScript expressions.
func isExemptScript(expression string, layouts *jskit.Set[string]) bool {
	if layouts.Has(expression) {
		return true
	}
	value := scriptValue(expression)
	if value == nil {
		return false
	}
	if ast.IsStringLiteralLike(value) {
		return true
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	name, _ := calleeName(value.Expression())
	return (ast.IsIdentifier(value.Expression()) && layoutHelpers.Has(name)) || sanitizerNames.Has(name)
}

// A sanitizing filter anywhere before `| safe` (`html | sanitize | safe`) makes the output reviewed.
func isExemptNunjucks(expression string) bool {
	firstFilter := strings.Index(withoutStrings(expression), "|")
	if firstFilter < 0 {
		return isExemptScript(expression, layoutValues)
	}
	filters := strings.SplitSeq(withoutStrings(expression)[firstFilter+1:], "|")
	for filter := range filters {
		name := ""
		if match := leadingFilterName.Exec(filter); match != nil {
			name = match.Groups[1]
		}
		if nunjucksSanitizingFilters.Has(name) {
			return true
		}
	}
	return isExemptScript(jskit.Trim(expression[:firstFilter]), layoutValues)
}

// Handlebars tags start with a value path or a helper name.
func isExemptHandlebars(expression string) bool {
	if quotedLiteral.Test(expression) {
		return true
	}
	// A root subexpression `(sanitize value)` calls the helper like a plain `sanitize value`.
	head := whitespaceRun.Split(leadingParenthesis.Replace(expression, func(*jsre.Match) string { return "" }))[0]
	return layoutValues.Has(head) || layoutHelpers.Has(head) || strings.HasPrefix(head, "_sections.") || sanitizerNames.Has(head)
}

// Mustache has no helpers: a tag is a context lookup, so only the layout body name is exempt.
func isExemptMustache(expression string) bool {
	return expression == "body"
}

func javascriptEngine(read func(text string) []RawOutput) serverTemplateEngine {
	return serverTemplateEngine{read: read, isExempt: func(expression string) bool { return isExemptScript(expression, layoutValues) }}
}

func handlebarsReader(text string) []RawOutput {
	return readHandlebars(text, nil, nil)
}

func nunjucksReader(text string) []RawOutput {
	return readNunjucks(text, nil, nil)
}

var handlebarsEngine = serverTemplateEngine{read: handlebarsReader, isExempt: isExemptHandlebars}
var nunjucksEngine = serverTemplateEngine{read: nunjucksReader, isExempt: isExemptNunjucks}
var serverTemplateEngines = map[string]serverTemplateEngine{
	".ejs":        javascriptEngine(readEjs),
	".eta":        javascriptEngine(readEta),
	".handlebars": handlebarsEngine,
	".hbs":        handlebarsEngine,
	".jade":       javascriptEngine(readPug),
	".mustache":   {read: readMustache, isExempt: isExemptMustache},
	".njk":        nunjucksEngine,
	".nunjucks":   nunjucksEngine,
	".pug":        {read: readPug, isExempt: func(expression string) bool { return isExemptScript(expression, pugLayoutValues) }},
}

// extension is path.extname(file).toLowerCase().
func extension(file string) string {
	base := file[strings.LastIndexAny(file, `/\`)+1:]
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 {
		return ""
	}
	return jskit.ToLowerCase(base[dot:])
}

func engineFor(file string) (serverTemplateEngine, bool) {
	engine, found := serverTemplateEngines[extension(file)]
	return engine, found
}

// IsServerTemplateFile is isServerTemplateFile.
func IsServerTemplateFile(file string) bool {
	_, found := engineFor(file)
	return found
}

// Readers return outputs in text order, so one forward pass gives every position in linear time. Offsets are byte
// offsets; the column is counted in UTF-16 units from the start of the line.
func positionFinder(text string) func(offset int) (line int, column int) {
	line := 1
	lineStart := 0
	scanned := 0
	// The UTF-16 length of text[lineStart:columnByte], kept so a long line is read once.
	columnLineStart, columnByte, columnUnits := 0, 0, 0
	return func(offset int) (int, int) {
		for ; scanned < offset; scanned++ {
			if text[scanned] != '\n' {
				continue
			}
			line++
			lineStart = scanned + 1
		}
		if offset < lineStart {
			return line, 1 - tsx.UTF16Len(text[offset:lineStart])
		}
		if columnLineStart != lineStart || offset < columnByte {
			columnLineStart, columnByte, columnUnits = lineStart, lineStart, 0
		}
		columnUnits += tsx.UTF16Len(text[columnByte:offset])
		columnByte = offset
		return line, columnUnits + 1
	}
}

// CheckServerTemplateMarkup is checkServerTemplateMarkup.
func CheckServerTemplateMarkup(ruleID string, file string, text string) []model.FileFinding {
	engine, found := engineFor(file)
	if !found {
		return []model.FileFinding{}
	}
	positionAt := positionFinder(text)
	findings := []model.FileFinding{}
	for _, output := range engine.read(text) {
		if output.Expression == "" || engine.isExempt(output.Expression) {
			continue
		}
		line, column := positionAt(output.Offset)
		findings = append(findings, rule.EmptyFinding().
			Set("ruleId", ruleID).
			Set("line", line).
			Set("column", column).
			Set("message", "This template outputs a value without HTML escaping. Review the value source and sanitization.").
			Set("contextualReason", "The trust or sanitization of the value could not be established from this template."))
	}
	return findings
}
