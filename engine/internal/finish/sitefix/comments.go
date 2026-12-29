package sitefix

import (
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// commentLineWidth is the width the why-comment is wrapped to, with its `// ` prefix.
const commentLineWidth = 80

// FormatComment is fix-presentation-comments formatComment: text as `//` lines joined by \n, the first starting
// `// Loadwise <rule-id>:`.
func FormatComment(ruleID string, text string) string {
	lines := WrapWords("Loadwise "+ruleID+": "+text, commentLineWidth-len("// "))
	for index, line := range lines {
		lines[index] = "// " + line
	}
	return strings.Join(lines, "\n")
}

// WrapWords is fix-terminal wrapWords: text broken into lines of at most width UTF-16 units at whitespace; a longer
// word keeps its own line.
func WrapWords(text string, width int) []string {
	var lines []string
	line, lineLength := "", 0
	for _, word := range strings.FieldsFunc(text, jskit.IsWhitespace) {
		wordLength := jskit.Length(word)
		switch {
		case line != "" && lineLength+1+wordLength > width:
			lines = append(lines, line)
			line, lineLength = word, wordLength
		case line != "":
			line, lineLength = line+" "+word, lineLength+1+wordLength
		default:
			line, lineLength = word, wordLength
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// WithoutComment is fix-presentation-comments withoutComment: the hunk text without the why-comment. Only a whole run
// of the comment's lines is removed, so a project comment that matches one wrapped line stays.
func WithoutComment(text string, comment string) string {
	if comment == "" {
		return text
	}
	mark := ""
	if strings.HasPrefix(text, bom) {
		mark = bom
	}
	commentLines := strings.Split(comment, "\n")
	lines := strings.Split(text[len(mark):], "\n")
	kept := make([]string, 0, len(lines))
	for index := 0; index < len(lines); index++ {
		isComment := true
		for offset, commentLine := range commentLines {
			if index+offset >= len(lines) || jskit.Trim(lines[index+offset]) != commentLine {
				isComment = false
				break
			}
		}
		if isComment {
			index += len(commentLines) - 1
		} else {
			kept = append(kept, lines[index])
		}
	}
	return mark + strings.Join(kept, "\n")
}

func isTemplateOrJsx(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindTemplateExpression, ast.KindTaggedTemplateExpression, ast.KindJsxElement, ast.KindJsxFragment,
		ast.KindJsxSelfClosingElement:
		return true
	}
	return false
}

// holdingStatement is the statement, class member or interface member that holds the node; nil inside a template or
// JSX, and in a catch block, where any comment counts as handling the error.
func holdingStatement(node *ast.Node) *ast.Node {
	statement := node
	for statement != nil && statement.Kind != ast.KindSourceFile {
		parent := tsx.Parent(statement)
		if parent == nil {
			return nil
		}
		if parent.Kind == ast.KindSourceFile || parent.Kind == ast.KindBlock || parent.Kind == ast.KindModuleBlock ||
			parent.Kind == ast.KindCaseClause || parent.Kind == ast.KindDefaultClause ||
			(ast.IsClassElement(statement) && ast.IsClassLike(parent)) ||
			(ast.IsTypeElement(statement) && parent.Kind == ast.KindInterfaceDeclaration) {
			break
		}
		statement = parent
	}
	if statement == nil || statement.Kind == ast.KindSourceFile {
		return nil
	}
	if parent := tsx.Parent(statement); parent.Kind == ast.KindBlock && tsx.Parent(parent) != nil && tsx.Parent(parent).Kind == ast.KindCatchClause {
		return nil
	}
	for ancestor := tsx.Parent(statement); ancestor != nil; ancestor = tsx.Parent(ancestor) {
		if isTemplateOrJsx(ancestor) {
			return nil
		}
	}
	return statement
}

func isContainer(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindSourceFile, ast.KindBlock, ast.KindModuleBlock, ast.KindCaseBlock:
		return true
	}
	return ast.IsClassLike(node)
}

func leadingWhitespaceLength(text string) int {
	return len(text) - len(strings.TrimLeftFunc(text, jskit.IsWhitespace))
}

func hasNonWhitespace(text string) bool {
	return strings.IndexFunc(text, func(character rune) bool { return !jskit.IsWhitespace(character) }) >= 0
}

// candidateStatements are the statements that hold the fixed site, most direct first: the finding's own statement when
// the fix edits it, then the statement at each edit nearest the finding.
func candidateStatements(file *File, edits []HunkEdit, findingOffset int) []*ast.Node {
	source, text := file.Source, file.Text
	var candidates []*ast.Node
	findingStatement := holdingStatement(InnermostNodeAt(source, findingOffset))
	touches := func(edit HunkEdit, node *ast.Node) bool {
		return edit.Start <= node.End() && edit.End >= Start(source, node)
	}
	if findingStatement != nil && slices.ContainsFunc(edits, func(edit HunkEdit) bool { return touches(edit, findingStatement) }) {
		candidates = append(candidates, findingStatement)
	}
	distance := func(edit HunkEdit) int { return max(0, edit.Start-findingOffset, findingOffset-edit.End) }
	ordered := slices.Clone(edits)
	slices.SortStableFunc(ordered, func(left, right HunkEdit) int { return distance(left) - distance(right) })
	for _, edit := range ordered {
		if edit.NewText == "" {
			continue
		}
		codeStart := edit.Start + leadingWhitespaceLength(text[edit.Start:max(edit.Start, edit.End)])
		node := InnermostNodeAt(source, codeStart)
		if node == nil || isContainer(node) {
			continue
		}
		if statement := holdingStatement(node); statement != nil && !slices.Contains(candidates, statement) {
			candidates = append(candidates, statement)
		}
	}
	return candidates
}

// commentBlockTop is the first row of the standalone comments directly above the statement, which stay attached to
// it; present when that block already holds this rule's comment.
func commentBlockTop(file *File, statement *ast.Node, row int, comment string) (top int, present bool) {
	text, lineStarts := file.Text, file.LineStarts
	colon := strings.IndexByte(comment, ':')
	if colon < 0 {
		return row, false
	}
	rulePrefix := comment[:colon+1]
	top = row
	var ranges []ast.CommentRange
	for commentRange := range scanner.GetLeadingCommentRanges(nil, text, statement.Pos()) {
		ranges = append(ranges, commentRange)
	}
	for index := len(ranges) - 1; index >= 0; index-- {
		commentRange := ranges[index]
		firstRow := LineOf(lineStarts, commentRange.Pos())
		if LineOf(lineStarts, commentRange.End()-1) != top-1 || hasNonWhitespace(text[lineStarts[firstRow]:commentRange.Pos()]) {
			break
		}
		if strings.HasPrefix(text[commentRange.Pos():commentRange.End()], rulePrefix) {
			return 0, true
		}
		top = firstRow
	}
	return top, false
}

type commentPlacement int

const (
	commentPlaced commentPlacement = iota
	commentPresent
	commentImpossible
)

// commentedEdits inserts the comment above the statement: placed with the edits and row, present when the comment is
// already there, or impossible when the statement has no row of its own or an edit spans the insertion point.
func commentedEdits(file *File, edits []HunkEdit, statement *ast.Node, comment string, separateEdits bool) ([]HunkEdit, int, commentPlacement) {
	text, lineStarts := file.Text, file.LineStarts
	start := Start(file.Source, statement)
	row := LineOf(lineStarts, start)
	indentationStart := lineStarts[row]
	if row == 0 && strings.HasPrefix(text, bom) {
		indentationStart = len(bom)
	}
	indentation := ""
	if indentationStart < start {
		indentation = text[indentationStart:start]
	}
	if hasNonWhitespace(indentation) {
		return nil, 0, commentImpossible
	}
	top, present := commentBlockTop(file, statement, row, comment)
	if present {
		return nil, 0, commentPresent
	}
	offset := lineStarts[top]
	if top == 0 && strings.HasPrefix(text, bom) {
		offset = len(bom)
	}
	lineBreak := "\n"
	if strings.Contains(text, "\r\n") {
		lineBreak = "\r\n"
	}
	var line strings.Builder
	for _, commentLine := range strings.Split(comment, "\n") {
		line.WriteString(indentation + commentLine + lineBreak)
	}
	var atOffset []int
	for index, edit := range edits {
		if edit.Start < offset && offset < edit.End {
			return nil, 0, commentImpossible
		}
		if edit.Start == offset {
			atOffset = append(atOffset, index)
		}
	}
	if len(atOffset) == 0 {
		withComment := append(slices.Clone(edits), HunkEdit{Edit: Edit{Start: offset, End: offset, NewText: line.String()}, Comment: true})
		return withComment, top, commentPlaced
	}
	// A shared insertion must stay identical across the fixes that make it, so it takes no comment.
	if len(atOffset) > 1 || (separateEdits && edits[atOffset[0]].End == offset) {
		return nil, 0, commentImpossible
	}
	withComment := slices.Clone(edits)
	withComment[atOffset[0]].NewText = line.String() + withComment[atOffset[0]].NewText
	return withComment, top, commentPlaced
}

// Commented is what WithWhyComment returns: the edits, and when a comment was added, its text and the original row it
// goes above.
type Commented struct {
	Edits   []HunkEdit
	Comment string
	Row     int
}

// WithWhyComment is fix-presentation withWhyComment: the edits with the rule's why-comment above the statement that
// holds the primary fixed site, or unchanged with no comment when it is already there or has no safe place.
func WithWhyComment(ruleID string, file *File, edits []Edit, findingOffset int, separateEdits bool) Commented {
	hunkEdits := HunkEdits(edits)
	comment := WhyComment(ruleID)
	if comment == "" || file == nil || file.Source == nil || len(edits) == 0 {
		return Commented{Edits: hunkEdits}
	}
	for _, statement := range candidateStatements(file, hunkEdits, findingOffset) {
		commented, row, placement := commentedEdits(file, hunkEdits, statement, comment, separateEdits)
		if placement == commentPresent {
			break
		}
		if placement == commentPlaced {
			return Commented{Edits: commented, Comment: comment, Row: row}
		}
	}
	return Commented{Edits: hunkEdits}
}

// fixComment is `fix.comment ?? whyComment(ruleId)`.
func fixComment(fix *jsv.Object, ruleID string) string {
	if comment, ok := fix.Get("comment").(string); ok {
		return comment
	}
	return WhyComment(ruleID)
}

func changeObjects(fix *jsv.Object) []*jsv.Object {
	items, _ := fix.Array("changes")
	objects := make([]*jsv.Object, 0, len(items))
	for _, item := range items {
		if object, ok := item.(*jsv.Object); ok {
			objects = append(objects, object)
		}
	}
	return objects
}

// WithoutWhyComment is fix-presentation withoutWhyComment (`--no-comments`): the fix as it would be built without its
// why-comment, a new object; the fix itself when the rule has no comment.
func WithoutWhyComment(fix *jsv.Object, ruleID string) *jsv.Object {
	if fix == nil {
		return nil
	}
	comment := fixComment(fix, ruleID)
	if comment == "" {
		return fix
	}
	changes := []any{}
	for _, change := range changeObjects(fix) {
		create, _ := change.Bool("create")
		before := change.Str("before")
		if create || WithoutComment(before, comment) != before {
			changes = append(changes, change)
			continue
		}
		if after := WithoutComment(change.Str("after"), comment); after != before {
			stripped := change.Clone()
			stripped.Set("after", after)
			changes = append(changes, stripped)
		}
	}
	copied := fix.Clone()
	copied.Set("changes", changes)
	return copied
}

type commentAnchor struct {
	file string
	row  int
}

// Comments remembers the file and original row each built fix's why-comment goes above, so fixes that share it can be
// found (the JavaScript commentAnchors WeakMap). One value serves one attach run; it is safe for concurrent use.
type Comments struct {
	mutex   sync.Mutex
	anchors map[*jsv.Object][]commentAnchor
}

// NewComments returns an empty comment-row record.
func NewComments() *Comments { return &Comments{anchors: map[*jsv.Object][]commentAnchor{}} }

// Remember is fix-presentation rememberCommentRow.
func (c *Comments) Remember(fix *jsv.Object, file string, row int) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.anchors[fix] = append(c.anchors[fix], commentAnchor{file: file, row: row})
}

type changedRowRange struct {
	file       string
	start, end int
}

// Distinct changes count once, even when multiple findings propose the same edit.
// A row is covered by ranges starting at or before it minus the ones already ended.
type changedRows struct {
	starts, ends []int
}

type indexedFix struct {
	stripped *jsv.Object
	own      []changedRowRange
}

func indexFixes(findings []*jsv.Object) ([]indexedFix, map[string]*changedRows) {
	fixes := make([]indexedFix, len(findings))
	files := map[string]*changedRows{}
	seen := map[string]int{}
	for index, finding := range findings {
		fix := finding.Object("fix")
		if fix == nil {
			continue
		}
		current := &fixes[index]
		current.stripped = WithoutWhyComment(fix, finding.Str("ruleId"))
		for _, change := range changeObjects(current.stripped) {
			if create, _ := change.Bool("create"); create {
				continue
			}
			key := jsv.MustStringify(change, 0)
			previous, exists := seen[key]
			if exists && previous == index {
				continue
			}
			seen[key] = index
			line, _ := change.Int("line")
			file := change.Str("file")
			span := changedRowRange{file: file, start: line - 1, end: line + strings.Count(change.Str("before"), "\n")}
			current.own = append(current.own, span)
			if exists {
				continue
			}
			rows := files[file]
			if rows == nil {
				rows = &changedRows{}
				files[file] = rows
			}
			rows.starts = append(rows.starts, span.start)
			rows.ends = append(rows.ends, span.end)
		}
	}
	for _, rows := range files {
		slices.Sort(rows.starts)
		slices.Sort(rows.ends)
	}
	return fixes, files
}

func (rows *changedRows) overlapsOther(anchor commentAnchor, own []changedRowRange) bool {
	if rows == nil {
		return false
	}
	firstAfter := func(points []int) int {
		return sort.Search(len(points), func(index int) bool { return points[index] > anchor.row })
	}
	count := firstAfter(rows.starts) - firstAfter(rows.ends)
	for _, span := range own {
		if span.file == anchor.file && span.start <= anchor.row && anchor.row < span.end {
			count--
		}
	}
	return count > 0
}

func keySet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, key := range keys {
		set[key] = true
	}
	return set
}

// DropConflicting is fix-presentation dropConflictingComments: when a fix's comment would go above a row that an
// earlier fix already comments with a different change, or whose code another fix changes differently, the later fix
// keeps its edits without the comment. Identical commented changes stay, as they apply once.
func (c *Comments) DropConflicting(findings []*jsv.Object) {
	c.mutex.Lock()
	hasComments := len(c.anchors) > 0
	c.mutex.Unlock()
	if !hasComments {
		return
	}
	fixes, files := indexFixes(findings)
	commentedChanges := map[commentAnchor]map[string]bool{}
	for index, finding := range findings {
		fix := finding.Object("fix")
		if fix == nil {
			continue
		}
		c.mutex.Lock()
		anchors := c.anchors[fix]
		c.mutex.Unlock()
		if len(anchors) == 0 {
			continue
		}
		ruleID := finding.Str("ruleId")
		comment := fixComment(fix, ruleID)
		var withComment []string
		for _, change := range changeObjects(fix) {
			if after := change.Str("after"); WithoutComment(after, comment) != after {
				withComment = append(withComment, jsv.MustStringify(change, 0))
			}
		}
		conflict := false
		for _, anchor := range anchors {
			overlapsOther := files[anchor.file].overlapsOther(anchor, fixes[index].own)
			earlier, seen := commentedChanges[anchor]
			if overlapsOther || (seen && !allIn(withComment, earlier)) {
				conflict = true
				break
			}
		}
		if conflict {
			finding.Set("fix", fixes[index].stripped)
			continue
		}
		for _, anchor := range anchors {
			if _, seen := commentedChanges[anchor]; !seen {
				commentedChanges[anchor] = keySet(withComment)
			}
		}
	}
}

func allIn(keys []string, set map[string]bool) bool {
	for _, key := range keys {
		if !set[key] {
			return false
		}
	}
	return true
}
