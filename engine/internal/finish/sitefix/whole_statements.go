package sitefix

import (
	"slices"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

// ValidFix asks whether the edited file has more syntax errors than the original. Parsing the whole edited file
// answers that for any edit, and costs the size of the file for every fix. For a file without syntax errors, an edit
// that leaves whole top-level statements behind is answered here by parsing only the statements it touches: the
// parser reads the statements of a file one after the other and carries nothing from one to the next, so the edited
// file has no error when the touched statements have none on their own and nothing outside them can read differently.
// Three things outside a statement can change how it reads, and each is ruled out before the answer is given:
// the statement before it running on into it, the statement after it being run into, and a top-level `await`, which
// the parser reads a second time for the whole file. Whenever a rule cannot be shown to hold the answer is "unknown"
// and ValidFix parses the whole file as before.

// statementTable is where the top-level statements of an error-free file start and how each of them ends.
type statementTable struct {
	// starts[k] is where statement k begins, leading comments and blank lines included: where statement k-1 ended.
	starts []int
	// end is where the last statement ends. Only comments, blank space and the end of the file follow.
	end int
	// closed[k]: statement k ends the same way whatever follows it.
	closed []bool
}

// awaitName is the identifier whose presence makes the parser read top-level statements a second time.
const awaitName = "await"

// newStatementTable is the table of a parsed text, or nil when whole statements prove nothing for it: a file with
// syntax errors, JavaScript with JSDoc, ambient declarations, an `await`
// used as a name, or statements that are not laid out one after the other.
func newStatementTable(source *ast.SourceFile, text string, kind core.ScriptKind) *statementTable {
	switch kind {
	case core.ScriptKindTS, core.ScriptKindTSX:
	case core.ScriptKindJS, core.ScriptKindJSX:
		// The JS parser can synthesize nodes from JSDoc. Check both the original file and edited regions.
		if strings.Contains(text, "/**") {
			return nil
		}
	default:
		return nil
	}
	if source.ScriptKind != kind || source.IsDeclarationFile || len(source.Diagnostics()) != 0 || source.Text() != text {
		return nil
	}
	if _, named := source.Identifiers[awaitName]; named {
		return nil
	}
	statements := source.Statements.Nodes
	if len(statements) == 0 {
		return nil
	}
	table := &statementTable{starts: make([]int, len(statements)), closed: make([]bool, len(statements))}
	end := 0
	for index, statement := range statements {
		if statement.Pos() != end || statement.End() <= end || statement.End() > len(text) || statement.LoadFlags()&ast.NodeFlagsReparsed != 0 {
			return nil
		}
		table.starts[index] = statement.Pos()
		end = statement.End()
		table.closed[index] = endsWhateverFollows(statement, text[end-1])
	}
	table.end = end
	return table
}

// endsWhateverFollows: the parser leaves the statement at its last token without asking what the next one is. That
// holds after a semicolon and after the closing brace of a declaration or block; any other statement ends by
// automatic semicolon insertion, which depends on the token that follows.
func endsWhateverFollows(statement *ast.Node, lastByte byte) bool {
	if lastByte == ';' {
		return true
	}
	if lastByte != '}' {
		return false
	}
	switch statement.Kind {
	case ast.KindFunctionDeclaration:
		// An overload signature whose return type ends in a brace takes a following block as its body.
		return statement.Body() != nil
	case ast.KindClassDeclaration, ast.KindEnumDeclaration, ast.KindInterfaceDeclaration, ast.KindModuleDeclaration, ast.KindBlock:
		return true
	}
	return false
}

// statementAt is the statement that holds offset: the last one starting at or before it.
func (table *statementTable) statementAt(offset int) int {
	return sort.SearchInts(table.starts, offset+1) - 1
}

func (table *statementTable) endOf(statement int) int {
	if statement+1 < len(table.starts) {
		return table.starts[statement+1]
	}
	return table.end
}

// statementsOf is the file's table, built on first use; nil when whole statements prove nothing for the file.
func (file *File) statementsOf() *statementTable {
	file.statementsOnce.Do(func() {
		file.statements = newStatementTable(file.Source, file.Text, file.ScriptKind)
	})
	return file.statements
}

// editedRegion is a run of neighbouring statements and the edits inside it.
type editedRegion struct {
	first, last int
	edits       []Edit
}

// keepsWholeStatements reports that the edited file is known to have no syntax error. False means unknown, not
// invalid. The edits are in bounds and do not overlap.
func keepsWholeStatements(file *File, edits []Edit) bool {
	table := file.statementsOf()
	if table == nil {
		return false
	}
	edited := len(file.Text)
	for _, edit := range edits {
		edited += len(edit.NewText) - (edit.End - edit.Start)
	}
	// The parser refuses a larger file, which the whole parse reports.
	if edited > parser.MaxSourceBytes {
		return false
	}
	regions, ok := table.regionsOf(edits)
	if !ok {
		return false
	}
	for _, region := range regions {
		if !table.staysWhole(file, region) {
			return false
		}
	}
	return true
}

// regionsOf groups the edits by the statements they touch, joining neighbours; false when an edit reaches past the
// last statement, into the comments that end the file.
func (table *statementTable) regionsOf(edits []Edit) ([]editedRegion, bool) {
	// Stable, so insertions at one offset keep the order ApplyEdits gives them.
	ordered := slices.Clone(edits)
	slices.SortStableFunc(ordered, func(left, right Edit) int { return left.Start - right.Start })
	var regions []editedRegion
	for _, edit := range ordered {
		if edit.End > table.end {
			return nil, false
		}
		first := table.statementAt(edit.Start)
		last := first
		if edit.End > edit.Start {
			last = table.statementAt(edit.End - 1)
		}
		if count := len(regions); count > 0 && first <= regions[count-1].last+1 {
			regions[count-1].last = max(regions[count-1].last, last)
			regions[count-1].edits = append(regions[count-1].edits, edit)
			continue
		}
		regions = append(regions, editedRegion{first: first, last: last, edits: []Edit{edit}})
	}
	return regions, true
}

// staysWhole: the edited statements of the region parse without error on their own, and the unchanged statements
// around them still end and start where they did.
func (table *statementTable) staysWhole(file *File, region editedRegion) bool {
	from, to := table.starts[region.first], table.endOf(region.last)
	local := make([]Edit, len(region.edits))
	for index, edit := range region.edits {
		local[index] = Edit{Start: edit.Start - from, End: edit.End - from, NewText: edit.NewText}
	}
	fragment := ApplyEdits(file.Text[from:to], local)
	// What the statement before the region is followed by, and whether it may run on into it.
	open := region.first > 0 && !table.closed[region.first-1]
	next := region.last + 1
	if blank(fragment) {
		// The comments of the statement that follows would open the file, where a `///` line is read as a directive.
		if region.first == 0 {
			return false
		}
		if !open || next == len(table.starts) {
			return true
		}
		return table.startsApart(file.Text, next, fragment)
	}
	// A `#!` line is a comment only at the start of a file.
	if region.first > 0 && strings.HasPrefix(fragment, "#!") {
		return false
	}
	parsed := newStatementTable(Parse(file.Absolute, fragment, file.ScriptKind), fragment, file.ScriptKind)
	if parsed == nil {
		return false
	}
	firstToken := scanner.SkipTrivia(fragment, 0)
	if open && !(startsDeclaration(fragment, firstToken) && hasLineBreak(fragment[:firstToken])) {
		return false
	}
	// A comment after the last statement would belong to the statement that follows, or swallow the start of it.
	trailing := fragment[parsed.end:]
	if !blank(trailing) {
		return false
	}
	if next == len(table.starts) || parsed.closed[len(parsed.closed)-1] {
		return true
	}
	return table.startsApart(file.Text, next, trailing)
}

// startsApart: the unchanged statement next cannot be read as the rest of an open statement before it, where between
// is the edited text that separates the two. It starts a declaration on a line of its own.
func (table *statementTable) startsApart(text string, next int, between string) bool {
	token := scanner.SkipTrivia(text, table.starts[next])
	return startsDeclaration(text, token) && (hasLineBreak(between) || hasLineBreak(text[table.starts[next]:token]))
}

// declarationStarts are keywords that begin a statement and never continue an expression, a type or an import.
var declarationStarts = []string{"import", "export", "const", "var", "function", "class"}

func startsDeclaration(text string, token int) bool {
	rest := text[token:]
	for _, keyword := range declarationStarts {
		if strings.HasPrefix(rest, keyword) && (len(rest) == len(keyword) || !identifierByte(rest[len(keyword)])) {
			return true
		}
	}
	return false
}

// identifierByte: the byte continues an identifier, so the keyword before it is only the start of a longer name. A
// byte of a multi-byte character counts, as does a backslash, which starts an escaped identifier character.
func identifierByte(value byte) bool {
	return value == '_' || value == '$' || value == '\\' || value >= 0x80 ||
		value >= '0' && value <= '9' || value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z'
}

func hasLineBreak(text string) bool { return strings.ContainsAny(text, "\r\n") }

// blank: only spaces, tabs and line breaks.
func blank(text string) bool { return strings.Trim(text, " \t\r\n") == "" }
