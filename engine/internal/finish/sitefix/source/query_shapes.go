package source

// Fixes index-redundant-prefix.

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	prismaIndexNote  = "Removes the redundant index from the schema; create and apply a migration (`prisma migrate dev`) to drop it from the database."
	drizzleIndexNote = "Removes the redundant index from the table definition; generate and apply a migration (`drizzle-kit generate`) to drop it from the database."
)

var (
	drizzleIndexBuilders = map[string]bool{"index": true, "uniqueIndex": true}
	tableCallName        = regexp.MustCompile(`^(\w*Table|table)$`)
	restOfLine           = regexp.MustCompile(`^[ \t]*(\r?\n)`)
)

func balanced(line string) bool {
	depth := 0
	for _, character := range line {
		switch character {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		}
	}
	return depth == 0
}

// wholeLinesRemoval removes the lines from start (a line start) to end (just past a line break, or the end of the
// text), with the line break before the first line, so no empty line is left behind.
func wholeLinesRemoval(text string, from int, end int) sitefix.Edit {
	if from == 0 {
		return sitefix.Edit{Start: from, End: end}
	}
	lineBreakBefore := func(offset int) int {
		if offset >= 2 && text[offset-2] == '\r' {
			return offset - 2
		}
		return offset - 1
	}
	lastLineEnd := end
	if end >= 1 && text[end-1] == '\n' {
		lastLineEnd = lineBreakBefore(end)
	}
	return sitefix.Edit{Start: lineBreakBefore(from), End: lastLineEnd}
}

// removedIndexComment names the removed index and the one that replaces it.
func removedIndexComment(finding *jsv.Object, ruleID string) string {
	redundant, _ := finding.Get("redundantIndex").(string)
	covering, _ := finding.Get("coveringIndex").(string)
	if redundant == "" || covering == "" {
		return ""
	}
	first := jskit.CharAt(covering, 0)
	replacement := jskit.ToUpperCase(first) + covering[len(first):]
	return sitefix.FormatComment(ruleID, "Removed "+redundant+". "+replacement+" replaces it, since it starts with the same columns.")
}

func commentedLinesRemoval(text string, from int, end int, comment string) sitefix.Edit {
	rest := text[from:]
	indentation := rest[:len(rest)-len(strings.TrimLeft(rest, " \t"))]
	var lines strings.Builder
	for _, line := range strings.Split(comment, "\n") {
		lines.WriteString("\n" + indentation + line)
	}
	edit := wholeLinesRemoval(text, from, end)
	edit.NewText = lines.String()
	return edit
}

// indexLinesFix removes the lines, or puts the removed-index comment in their place when comments are on.
func indexLinesFix(input sitefix.Input, from int, end int, note string) *sitefix.Result {
	if input.File == nil {
		return nil
	}
	text := input.File.Text
	comment := ""
	if input.Comments && from > 0 {
		comment = removedIndexComment(input.Finding, input.Finding.Str("ruleId"))
	}
	if comment == "" {
		return finished([]sitefix.Edit{wholeLinesRemoval(text, from, end)}, note)
	}
	result := finished([]sitefix.Edit{commentedLinesRemoval(text, from, end, comment)}, note)
	result.Comment = comment
	return result
}

// prismaIndexFix removes the flagged `@@index([...])` line of a Prisma schema when the attribute fits on it.
func prismaIndexFix(input sitefix.Input) *sitefix.Result {
	line, ok := input.Finding.Int("line")
	if input.File == nil || !ok {
		return nil
	}
	text := input.File.Text
	from, ok := offsetOfLine(text, line)
	if !ok {
		return nil
	}
	end := len(text)
	if newline := strings.IndexByte(text[from:], '\n'); newline >= 0 {
		end = from + newline + 1
	}
	content := text[from:end]
	if !strings.HasPrefix(content[leadingWhitespace(content):], "@@index(") || !balanced(fixkit.WithoutPrismaComment(content)) {
		return nil
	}
	return indexLinesFix(input, from, end, prismaIndexNote)
}

func isTableCall(call *ast.Node) bool {
	callee := call.Expression()
	name := ""
	switch {
	case ast.IsIdentifier(callee):
		name = callee.Text()
	case ast.IsPropertyAccessExpression(callee):
		name = callee.Name().Text()
	}
	return name != "" && tableCallName.MatchString(name)
}

// isExtraConfigList is whether the array or object is what the third `pgTable(...)` argument returns.
func isExtraConfigList(list *ast.Node) bool {
	returned := list
	for tsx.Parent(returned) != nil && ast.IsParenthesizedExpression(tsx.Parent(returned)) {
		returned = tsx.Parent(returned)
	}
	owner := tsx.Parent(returned)
	if owner != nil && ast.IsReturnStatement(owner) {
		owner = fixkit.Ancestor(owner, ast.IsFunctionLike)
	}
	if owner == nil || !(ast.IsArrowFunction(owner) || ast.IsFunctionExpression(owner)) {
		return false
	}
	if ast.IsArrowFunction(owner) && !ast.IsBlock(owner.Body()) && owner.Body() != returned {
		return false
	}
	call := owner.Parent
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	arguments := call.Arguments()
	return len(arguments) > 2 && arguments[2] == owner && isTableCall(call)
}

// indexBuilderName is the root builder of `index('a_idx').on(...)`, optionally chained further.
func indexBuilderName(expression *ast.Node) string {
	current := skipOuter(expression)
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(current.Expression()) {
		current = skipOuter(current.Expression().Expression())
	}
	if ast.IsCallExpression(current) && ast.IsIdentifier(current.Expression()) {
		return current.Expression().Text()
	}
	return ""
}

// entryEnd is the end of a list entry including its comma.
func entryEnd(entry *ast.Node, text string) int {
	rest := text[entry.End():]
	skipped := leadingWhitespace(rest)
	if strings.HasPrefix(rest[skipped:], ",") {
		return entry.End() + skipped + 1
	}
	return entry.End()
}

// ownLines are the whole lines a list entry fills, through its comma and line break, when it stands alone on them.
func ownLines(input sitefix.Input, entry *ast.Node, text string) (int, int, bool) {
	entryStart := start(input, entry)
	afterEntry := entryEnd(entry, text)
	rest := restOfLine.FindString(text[afterEntry:])
	if isBlank(text[lineStart(text, entryStart):entryStart]) && rest != "" {
		return lineStart(text, entryStart), afterEntry + len(rest), true
	}
	return 0, 0, false
}

// removeInlineEntry removes a list entry that shares its line with others: the entry and one separator.
func removeInlineEntry(input sitefix.Input, entry *ast.Node, entries []*ast.Node, text string) sitefix.Edit {
	entryStart := start(input, entry)
	position := slices.Index(entries, entry)
	if position < len(entries)-1 {
		return sitefix.Edit{Start: entryStart, End: start(input, entries[position+1])}
	}
	if position > 0 {
		return sitefix.Edit{Start: entries[position-1].End(), End: entry.End()}
	}
	return sitefix.Edit{Start: entryStart, End: entryEnd(entry, text)}
}

func drizzleIndexFix(input sitefix.Input) *sitefix.Result {
	note := drizzleIndexNote
	plan, _ := input.Finding.GetSymbol(schemadrizzle.IndexFixPlan)
	switch plan {
	case schemadrizzle.PreserveConstraint:
		// A named import can alias a constraint builder as index().
		return nil
	case schemadrizzle.ReviewIndex:
		note = "Removes only the index declaration. Check query plans, preserve required constraints and follow the project's database change process."
	}
	node := input.Node
	if node == nil || input.File == nil {
		return nil
	}
	text := input.File.Text
	entry := fixkit.Ancestor(node, func(current *ast.Node) bool {
		parent := current.Parent
		if parent == nil {
			// ts.isArrayLiteralExpression(sourceFile.parent) throws, which the builder reports as a failure.
			panic("TypeError: Cannot read properties of undefined (reading 'kind')")
		}
		if ast.IsArrayLiteralExpression(parent) && slices.Contains(parent.Elements(), current) {
			return true
		}
		return ast.IsPropertyAssignment(current) && ast.IsObjectLiteralExpression(parent)
	})
	if entry == nil || !isExtraConfigList(entry.Parent) {
		return nil
	}
	expression := entry
	if ast.IsPropertyAssignment(entry) {
		expression = entry.Initializer()
	}
	if expression == nil || !ast.IsExpression(expression) {
		return nil
	}
	if !drizzleIndexBuilders[indexBuilderName(expression)] {
		return nil
	}
	container := entry.Parent
	var entries []*ast.Node
	switch {
	case ast.IsArrayLiteralExpression(container):
		entries = container.Elements()
	case ast.IsObjectLiteralExpression(container):
		entries = container.Properties()
	}
	if from, end, ok := ownLines(input, entry, text); ok {
		return indexLinesFix(input, from, end, note)
	}
	return finished([]sitefix.Edit{removeInlineEntry(input, entry, entries, text)}, note)
}

func redundantPrefixFix(input sitefix.Input) *sitefix.Result {
	if file, ok := input.Finding.Get("file").(string); ok && strings.HasSuffix(file, ".prisma") {
		return prismaIndexFix(input)
	}
	if input.Node != nil {
		return drizzleIndexFix(input)
	}
	return nil
}
