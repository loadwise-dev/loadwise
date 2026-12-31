package editorserver

// What a hover shows to change: source-backed rewrites where the line has a known shape, otherwise the finding's own
// advice or the rule's example.

import (
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

type sourceRewrite struct {
	language, inline, note, code, before string
}

type comparison struct {
	kind, before, after, language, note, inline, message string
}

// findingFacts is what a comparison reads of a published finding.
type findingFacts struct {
	source, code, message string
	suggestion, saved     any
	at                    textRange
}

const maxExcerptLength = 220

func cleanLine(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return jskit.Trim(strings.Map(func(character rune) rune {
		if unicode.In(character, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return character
	}, text))
}

func findingReview(suggestion any, example *fixExample) string {
	if cleaned := cleanLine(suggestion); cleaned != "" {
		return cleaned
	}
	if example == nil {
		return ""
	}
	return cleanLine(example.Review)
}

func flaggedLine(text string, column int) string {
	if jskit.Length(jskit.Trim(text)) <= maxExcerptLength {
		return jskit.Trim(text)
	}
	// Center long lines on the reported token, including when a generated file occupies a single line.
	length := jskit.Length(text)
	start := max(0, min(column-maxExcerptLength/2, length-maxExcerptLength))
	end := start + maxExcerptLength
	excerpt := jskit.Trim(sliceUnits(text, start, end))
	if start > 0 {
		excerpt = "…" + excerpt
	}
	if end < length {
		excerpt += "…"
	}
	return excerpt
}

func findingComparison(document *editorDocument, finding findingFacts, example *fixExample) *comparison {
	at := finding.at.Start
	if document.isDirty || at.Line < 0 || at.Line >= document.lineCount() {
		return nil
	}
	text := document.line(at.Line)
	if at.Character < 0 || at.Character > jskit.Length(text) || jskit.Trim(text) == "" {
		return nil
	}
	rewrite := controlFlowRewrite(document, finding)
	if rewrite == nil {
		rewrite = sourceRewriteFor(document, finding)
	}
	if rewrite != nil {
		before := rewrite.before
		if before == "" {
			before = jskit.Trim(text)
		}
		return &comparison{kind: "source", before: before, after: rewrite.code, language: rewrite.language,
			note: rewrite.note, inline: rewrite.inline}
	}
	if suggestion := findingReview(finding.suggestion, example); suggestion != "" {
		return &comparison{kind: "review", before: flaggedLine(text, at.Character), inline: suggestion}
	}
	if example == nil {
		return nil
	}
	return &comparison{kind: "illustration", before: flaggedLine(text, at.Character), after: example.Code,
		language: example.Language, note: example.Note, message: finding.message, inline: example.Inline}
}

// An omitted semicolon can continue the expression on the next line.
var membershipExpression = jsre.MustCompile(`^\s*(return\s+)?(?:(!)\s*)?([$A-Z_a-z][$\w]*)\.(every|some)\(\s*(\()?([$A-Z_a-z][$\w]*)(\))?\s*=>\s*([$A-Z_a-z][$\w]*(?:\.[$A-Z_a-z][$\w]*)?)\.includes\(\s*([$A-Z_a-z][$\w]*)\s*\)\s*\);\s*$`, "")

var (
	constDeclaration = jsre.MustCompile(`^const ([$A-Z_a-z][$\w]*)\s*=$`, "")
	orAlternative    = jsre.MustCompile(`^([$A-Z_a-z][$\w]*\.includes\(\s*[$A-Z_a-z][$\w]*\s*\))\s*\|\|$`, "")
)

func sourceRewriteFor(document *editorDocument, finding findingFacts) *sourceRewrite {
	if finding.source != "loadwise perf" || !slices.Contains(scriptLanguages, document.languageID) || document.isDirty {
		return nil
	}
	at := finding.at.Start
	if at.Line < 0 || at.Line >= document.lineCount() {
		return nil
	}
	line := document.line(at.Line)
	language := scriptLanguage(document.languageID)
	if finding.code != "array-repeated-membership" {
		site := perfSiteRewrite(document, line, finding)
		if site != nil {
			site.language = language
		}
		return site
	}
	if strings.HasPrefix(finding.message, "This array was copied from a Set") {
		return nil
	}
	includes := strings.LastIndex(line, ".includes(")
	if includes < 0 {
		if at.Character != 0 {
			return nil
		}
	} else if jskit.Length(line[:includes])+1 != at.Character {
		return nil
	}
	match := membershipExpression.Exec(line)
	if match == nil {
		return nil
	}
	group := match.Groups
	returns, negate, values, quantifier, open, parameter, closing, lookup, argument :=
		group[1], group[2], group[3], group[4], group[5], group[6], group[7], group[8], group[9]
	parts := strings.Split(lookup, ".")
	receiver, setName := parts[0], parts[len(parts)-1]+"Set"
	if (open != "") != (closing != "") || parameter != argument || parameter == receiver || receiver == "globalThis" ||
		values == "globalThis" || values == setName || parameter == setName || receiver == setName {
		return nil
	}
	result := &sourceRewrite{
		language: language,
		inline:   lookup + ".includes(" + argument + ") → " + setName + ".has(" + argument + ") with a Set built before the loop",
		note:     "Build the set here when the lookup array is stable and repeated searches justify its construction cost. Keep any surrounding guards.",
	}
	build := "const " + setName + " = new globalThis.Set(" + lookup + ");"
	check := negate + values + "." + quantifier + "((" + parameter + ") => " + setName + ".has(" + parameter + "));"
	emptyResult := (quantifier == "every") != (negate != "")
	// A block preserves a preceding unbraced branch and keeps the new name local.
	if returns != "" {
		guard := ""
		if receiver != lookup {
			guard = "  if (" + values + ".length === 0) return " + strconv.FormatBool(emptyResult) + ";\n"
		}
		result.code = "{\n" + guard + "  " + build + "\n  return " + check + "\n}"
		return result
	}
	// In a short-circuiting declaration the lookup can be expensive or unavailable on the early path.
	if at.Line < 2 {
		return nil
	}
	declaration := jskit.Trim(document.line(at.Line - 2))
	name, alternative := "", ""
	if found := constDeclaration.Exec(declaration); found != nil {
		name = found.Groups[1]
	}
	if found := orAlternative.Exec(jskit.Trim(document.line(at.Line - 1))); found != nil {
		alternative = found.Groups[1]
	}
	if name == "" || !strings.HasPrefix(alternative, values+".includes(") || name == setName || name == "globalThis" || emptyResult {
		return nil
	}
	result.before = declaration + "\n  " + alternative + " ||\n  " + jskit.Trim(line)
	result.code = "let " + name + " = " + alternative + ";\nif (!" + name + " && " + values + ".length > 0) {\n  " + build + "\n  " + name + " = " + check + "\n}"
	return result
}

const (
	maxStatementLength = 360
	maxFilterLines     = 6
)

var (
	filterEnd      = jsre.MustCompile(`^\}\s*\)`, "")
	findOneCall    = jsre.MustCompile(`^(findOneBy|findOne)(?=\s*\()`, "")
	callReceiver   = jsre.MustCompile(`(?:^|[^$\w.])([$\w.]+)$`, "")
	openObjectCall = jsre.MustCompile(`\(\s*\{\s*$`, "")
	leadingSpace   = jsre.MustCompile(`^\s*`, "")
	syncFSMessage  = jsre.MustCompile(`\bfs\.(writeFile|appendFile|readFile)Sync\b`, "")
	syncStatement  = jsre.MustCompile(`^(?:([$A-Z_a-z][$\w]*)\.)?([$A-Z_a-z][$\w]*)\s*(\(.*\));\s*$`, "")
	syncPrefix     = jsre.MustCompile(`^(?:return\s+|(?:const|let)\s+[$A-Z_a-z][$\w]*\s*=\s*)$`, "")
	stringLiteral  = jsre.MustCompile(`"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'`, "g")
	simpleCall     = jsre.MustCompile(`^\(\s*[A-Za-z_$][\w$.,()[\]\s]*\)$`, "")
)

func indentOf(line string) string {
	return line[:len(line)-len(strings.TrimLeftFunc(line, jskit.IsWhitespace))]
}

func filterSuffix(document *editorDocument, row int, indentation string) (string, bool) {
	suffix := ""
	for offset := 1; offset <= maxFilterLines && row+offset < document.lineCount(); offset++ {
		next := document.line(row + offset)
		if jskit.Length(next) > maxStatementLength || !strings.HasPrefix(next, indentation) {
			return "", false
		}
		text := next[len(indentation):]
		suffix += "\n" + text
		if filterEnd.Test(text) {
			return suffix, true
		}
	}
	return "", false
}

func existenceRewrite(document *editorDocument, line string, at position) *sourceRewrite {
	column := at.Character
	if previous, found := runeAt(line, column-1); !found || previous != '.' {
		return nil
	}
	start := byteAt(line, column)
	call := findOneCall.Exec(sliceUnits(line, column, column+32))
	if call == nil {
		return nil
	}
	method := call.Groups[1]
	replacement := "exists"
	if method == "findOneBy" {
		replacement = "existsBy"
	}
	prefix := ""
	if found := callReceiver.Exec(sliceUnits(line, max(0, column-42), column-1)); found != nil && jskit.Length(found.Groups[1]) <= 40 {
		prefix = found.Groups[1] + "."
	}
	readableLine := jskit.Length(line) <= maxStatementLength && !strings.ContainsFunc(jskit.Trim(line), func(character rune) bool {
		return unicode.In(character, unicode.Cc, unicode.Zl, unicode.Zp)
	})
	suffix, complete := "", true
	if readableLine && openObjectCall.Test(line) {
		suffix, complete = filterSuffix(document, at.Line, indentOf(line))
	}
	rewrite := &sourceRewrite{
		before: prefix + method + "(…)",
		code:   prefix + replacement + "(…)",
		inline: prefix + method + "(…) → " + prefix + replacement + "(…)",
		note:   "Keep the original filters and condition. The existence query returns a boolean and skips entity hydration. Check whether the entity has load hooks with side effects.",
	}
	if readableLine && complete {
		rewrite.before = jskit.Trim(line) + suffix
		rewrite.code = jskit.Trim(line[:start]+replacement+line[start+len(method):]) + suffix
	}
	return rewrite
}

// simplePathCall limits rewrites to standalone calls with simple, balanced arguments.
func simplePathCall(arguments string) bool {
	masked := stringLiteral.Replace(arguments, func(*jsre.Match) string { return "string" })
	if !simpleCall.Test(masked) {
		return false
	}
	depth := 0
	for index := 0; index < len(masked); index++ {
		if masked[index] == '(' {
			depth++
		}
		if masked[index] == ')' {
			if depth--; depth == 0 {
				return index == len(masked)-1
			}
		}
	}
	return false
}

func filesystemRewrite(line string, finding findingFacts) *sourceRewrite {
	found := syncFSMessage.Exec(finding.message)
	if found == nil || jskit.Length(line) > maxStatementLength {
		return nil
	}
	operation := found.Groups[1]
	start := byteAt(line, finding.at.Start.Character)
	call := syncStatement.Exec(line[start:])
	if call == nil || call.Groups[2] != operation+"Sync" || !simplePathCall(call.Groups[3]) {
		return nil
	}
	prefix := strings.TrimLeftFunc(line[:start], jskit.IsWhitespace)
	if prefix != "" && !syncPrefix.Test(prefix) {
		return nil
	}
	syncCall, asyncCall, importNote := call.Groups[2], operation, "Import "+operation+" from node:fs/promises at module scope, aliasing it if needed. "
	if call.Groups[1] != "" {
		syncCall = call.Groups[1] + "." + call.Groups[2]
		asyncCall = call.Groups[1] + ".promises." + operation
		importNote = ""
	}
	return &sourceRewrite{
		code:   prefix + "await " + asyncCall + call.Groups[3] + ";",
		inline: syncCall + "(…) → await " + asyncCall + "(…)",
		note:   importNote + "This rewrite accepts a path or URL. For an existing numeric file descriptor, use the callback API. Keep the operation inside the original error handler.",
	}
}

func perfSiteRewrite(document *editorDocument, line string, finding findingFacts) *sourceRewrite {
	switch finding.code {
	case "typeorm-existence-materialization":
		return existenceRewrite(document, line, finding.at.Start)
	case "node-sync-fs-in-async":
		return filesystemRewrite(line, finding)
	}
	return nil
}

const (
	maximumSnippetLength      = 200
	maximumBindingDistance    = 12
	maximumAnalyzedLines      = 17
	maximumAnalyzedCharacters = 1500
	identifierPattern         = `[$A-Z_a-z][$\w]*`
	memberPattern             = identifierPattern + `(?:\.` + identifierPattern + `)?`
	fallbackValuePattern      = `(?:new )?` + identifierPattern + `(?:\(\))?|null|true|false|[0-9]+`
)

var (
	guardedAssignment  = jsre.MustCompile(`^if\s*\(!(`+memberPattern+`)\)\s+\1\s*=\s*(`+fallbackValuePattern+`);$`, "")
	simpleGuard        = jsre.MustCompile(`^if\s*\((!?`+identifierPattern+`(?:\.`+identifierPattern+`)*(?:\(\))?)\)\s*\{$`, "")
	constBinding       = jsre.MustCompile(`^const\s+([$A-Z_a-z][$\w]*)\s*=`, "")
	bindingPassThrough = jsre.MustCompile(`^if\s*\([^{};]*\)\s*\{$|^[$\w.]+\s*=\s*[$\w.]+;$`, "")
	branchEnd          = jsre.MustCompile(`^(?:\}|(?:return|throw|continue|break|const|let|if|for|while)\b)`, "")
	guardBody          = jsre.MustCompile("^[^{}`]*;$", "")
)

func trimmedLine(document *editorDocument, index int) string { return jskit.Trim(document.line(index)) }

// stableReceiver: a property getter can change a mutable receiver before the assignment evaluates it a second time.
func stableReceiver(document *editorDocument, row int, target string) bool {
	if !strings.Contains(target, ".") || strings.HasPrefix(target, "this.") {
		return true
	}
	name, _, _ := strings.Cut(target, ".")
	for index := row - 1; index >= max(0, row-maximumBindingDistance); index-- {
		text := trimmedLine(document, index)
		if declaration := constBinding.Exec(text); declaration != nil && declaration.Groups[1] == name {
			return true
		}
		if text != "" && !strings.HasPrefix(text, "//") && !bindingPassThrough.Test(text) {
			break
		}
	}
	return false
}

// endsBranch: do not change which condition owns an else, even when the clause starts on the next line.
func endsBranch(document *editorDocument, lastRow int) bool {
	return lastRow+1 == document.lineCount() || branchEnd.Test(trimmedLine(document, lastRow+1))
}

func mergeGuards(document *editorDocument, row int) *sourceRewrite {
	outer := simpleGuard.Exec(trimmedLine(document, row-1))
	inner := simpleGuard.Exec(trimmedLine(document, row))
	if outer == nil || inner == nil {
		return nil
	}
	body := trimmedLine(document, row+1)
	if !guardBody.Test(body) || jskit.Length(body) > maximumSnippetLength || trimmedLine(document, row+2) != "}" ||
		trimmedLine(document, row+3) != "}" || !endsBranch(document, row+3) {
		return nil
	}
	before := make([]string, 5)
	for offset := range before {
		before[offset] = document.line(row - 1 + offset)
	}
	indent := indentOf(before[0])
	step := sliceUnits(indentOf(before[1]), jskit.Length(indent), jskit.Length(indentOf(before[1])))
	for index, line := range before {
		if !strings.HasPrefix(line, indent) {
			return nil
		}
		before[index] = line[len(indent):]
	}
	if step == "" {
		step = "  "
	}
	combined := "if (" + outer.Groups[1] + " && " + inner.Groups[1] + ") {"
	return &sourceRewrite{
		before: strings.Join(before, "\n"),
		code:   combined + "\n" + step + body + "\n}",
		inline: outer.Groups[0] + " " + inner.Groups[0] + " … } } → " + combined + " … }",
		note:   "Both conditions must pass before this statement runs. The combined guard tests them in the same order.",
	}
}

// controlFlowRewrite gives source-backed replacements only.
func controlFlowRewrite(document *editorDocument, finding findingFacts) *sourceRewrite {
	if finding.source != "loadwise maint" || finding.code != "deep-control-flow" ||
		!slices.Contains(scriptLanguages, document.languageID) || document.isDirty {
		return nil
	}
	at := finding.at.Start
	row := at.Line
	if row < 0 || row >= document.lineCount() {
		return nil
	}
	raw := document.line(row)
	before := jskit.Trim(raw)
	if at.Character != jskit.Length(raw[:strings.Index(raw, before)]) {
		return nil
	}
	if saved := savedExcerpt(document, row, finding.saved); saved != nil {
		return saved
	}
	if jskit.Length(before) > maximumSnippetLength || !strings.HasPrefix(before, "if") {
		return nil
	}
	var result *sourceRewrite
	if match := guardedAssignment.Exec(before); match != nil && stableReceiver(document, row, match.Groups[1]) && endsBranch(document, row) {
		code := match.Groups[1] + " ||= " + match.Groups[2] + ";"
		result = &sourceRewrite{before: before, code: code, inline: before + " → " + code,
			note: "Logical OR assignment preserves the falsy check and evaluates the right-hand side only when needed."}
	} else {
		result = mergeGuards(document, row)
	}
	if result == nil {
		return nil
	}
	if jskit.Length(result.inline) > maximumSnippetLength {
		result.inline = ""
	}
	result.language = scriptLanguage(document.languageID)
	return result
}

func savedExcerpt(document *editorDocument, row int, value any) *sourceRewrite {
	saved, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	line, isLine := safeInteger(saved["line"])
	before, hasBefore := saved["before"].(string)
	code, hasCode := saved["code"].(string)
	inline, hasInline := saved["inline"].(string)
	note, hasNote := saved["note"].(string)
	if !isLine || line < 1 || !hasBefore || jskit.Length(before) > maximumAnalyzedCharacters || !hasCode || !hasInline || !hasNote {
		return nil
	}
	first := line - 1
	lines := strings.Split(before, "\n")
	if len(lines) > maximumAnalyzedLines || row < first || row >= first+len(lines) || first+len(lines) > document.lineCount() {
		return nil
	}
	first0 := document.line(first)
	indent := first0[:len(first0)-len(strings.TrimLeft(first0, " \t"))]
	for index, expected := range lines {
		actual := document.line(first + index)
		if actual != indent+expected && !(expected == "" && actual == "") {
			return nil
		}
	}
	language, _ := saved["language"].(string)
	return &sourceRewrite{before: before, code: code, inline: inline, note: note, language: language}
}
