package editorserver

// Turns checker reports into diagnostics and hovers. Each published diagnostic keeps an anchor with what the code
// actions, code lenses and hovers need: the reported site, the scanner's fix and the dismissal entry.

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
)

// finding is one reported finding. Reports are never mutated, so what was worked out for one is kept on it.
type finding struct {
	raw map[string]any

	// The last resolved fix, for the folder root it was resolved under.
	fixRoot string
	fix     *workspaceFix
	// The snapshot the reported sites of this finding were read from, per reported object.
	sources map[int]*savedSource
}

func (f *finding) text(name string) (string, bool) {
	value, ok := f.raw[name].(string)
	return value, ok
}

func safeInteger(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok || number != math.Trunc(number) || math.Abs(number) > 1<<53-1 {
		return 0, false
	}
	return int(number), true
}

type site struct {
	file         string
	line, column int
}

// locatedSite is a valid 1-based file/line/column location.
func locatedSite(value any) (site, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return site{}, false
	}
	file, hasFile := object["file"].(string)
	line, hasLine := safeInteger(object["line"])
	column, hasColumn := safeInteger(object["column"])
	if !hasFile || file == "" || strings.ContainsRune(file, 0) || !hasLine || line < 1 || !hasColumn || column < 1 {
		return site{}, false
	}
	return site{file, line, column}, true
}

type change struct {
	// raw holds every member the scanner sent, so that the command argument goes back unchanged.
	raw           map[string]any
	File          string
	Filename      string
	Line          int
	Before, After string
	Create        bool
}

func (c change) MarshalJSON() ([]byte, error) {
	members := map[string]any{}
	for name, value := range c.raw {
		members[name] = value
	}
	members["filename"] = c.Filename
	return jsonMarshal(members)
}

type sourceMembership struct {
	Root string `json:"root"`
	Hash string `json:"hash"`
}

type sourceSnapshot struct {
	Files      []string          `json:"files"`
	Hash       string            `json:"hash"`
	Membership *sourceMembership `json:"membership,omitempty"`
}

type workspaceFix struct {
	Changes                   []change          `json:"changes"`
	SourceSnapshot            *sourceSnapshot   `json:"sourceSnapshot,omitempty"`
	SavedHashes               map[string]string `json:"savedHashes,omitempty"`
	Note                      *string           `json:"note,omitempty"`
	RequiresReview            bool              `json:"requiresReview"`
	RequiresExplicitSelection bool              `json:"requiresExplicitSelection,omitempty"`
}

type anchor struct {
	source, ruleID  string
	line, column    int
	message         string
	suggestion      any
	comparison      any
	fix             *workspaceFix
	suggestedRecipe string
	dismissal       dismissalEntry
}

type publishedFinding struct {
	filename, uri string
	diagnostic    diagnostic
	anchor        *anchor
	pool          *poolReview
	// original is the saved text the site was reported for, when the file is open.
	original *savedSource
	// applied is set while the unsaved buffer holds the fix, which hides the finding.
	applied bool
}

const poolBoundaryLabel = "Other boundary of this transaction"

type poolReview struct {
	root, key string
	lines     []int
	showRoot  bool
}

// A parent and a nested root spell the same edit with different relative paths.
// Hash the resolved change and the exact saved source it was built against.
func poolReviewKey(fix *workspaceFix) string {
	changes := make([]any, 0, len(fix.Changes))
	for _, edit := range fix.Changes {
		changes = append(changes, []any{fileKey(edit.Filename), edit.Line, edit.Create, edit.Before, edit.After})
	}
	encoded, _ := jsonMarshal([]any{changes, fix.SavedHashes})
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func (p *publishedFinding) docsHref() string {
	if p.diagnostic.CodeDescription == nil {
		return ""
	}
	return p.diagnostic.CodeDescription.Href
}

type savedSource struct {
	root     string
	document *editorDocument
}

const rulePagesURL = "https://loadwise.mintlify.app/rules"

func ruleDocURL(ruleID string) string {
	checker := lwconfig.PillarOfRule(ruleID)
	if checker == "" || ruleID == "syntax-error" {
		return ""
	}
	return rulePagesURL + "/" + checker + "/" + ruleID
}

const (
	maintainabilitySource = "loadwise maint"
	problemWidth          = 160
)

var severityNames = map[string]int{"error": severityError, "warning": severityWarning, "information": severityInformation, "hint": severityHint}

var polyglotLanguages = []string{"python", "go", "java", "csharp", "rust", "php", "ruby", "kotlin", "c", "cpp"}

var contractRules = []string{"pg-transaction-on-pool", "folder-boundary", "file-placement", "query-mutates-state", "data-access-boundary"}

var ruleAdvice = map[string]string{
	"dependency-cycle": "Follow the imports in the reported cycle. Move a shared dependency into a module that both sides can import, or pass it to the caller explicitly.",
	"folder-boundary":  "Use an API the importing layer is allowed to call, or move the code that needs this dependency into the layer that owns it.",
	"file-placement":   "Move the file to one of the configured folders and update its imports.",
}

// utf16Column: ast-grep counts Unicode code points; editor positions and TypeScript use UTF-16.
func utf16Column(text string, index indexedLine, codePoints int) int {
	if len(text) > shortLineBytes {
		extra, _ := slices.BinarySearch(index.supplementary, codePoints)
		return min(codePoints+extra, len(index.units))
	}
	column := 0
	for _, character := range text {
		if codePoints == 0 {
			break
		}
		column += utf16.RuneLen(character)
		codePoints--
	}
	return column
}

func sourceRange(line1, column1 int, document *editorDocument) textRange {
	line, column := line1-1, column1-1
	if document == nil {
		return textRange{position{line, column}, position{line, column + 1}}
	}
	var scratch [shortLineBytes]uint16
	last := document.lineCount() - 1
	index := document.lineIndex(max(0, min(line, last)), &scratch)
	units := index.units
	if line > last {
		end := position{last, len(units)}
		return textRange{end, end}
	}
	if line < 0 {
		line, column = 0, -1
	} else if column > 0 && slices.Contains(polyglotLanguages, document.languageID) {
		column = utf16Column(document.line(line), index, column)
	}
	pairAt := func(offset int) bool {
		return offset >= 0 && offset < len(units)-1 && utf16.DecodeRune(rune(units[offset]), rune(units[offset+1])) != utf8.RuneError
	}
	if column > 0 && pairAt(column-1) {
		column--
	}
	width := 1
	if pairAt(column) {
		width = 2
	}
	clamp := func(offset int) position {
		return position{line, max(0, min(offset, len(units)))}
	}
	clamped := textRange{clamp(column), clamp(column + width)}
	if word, found := wordRangeIn(units, clamped.Start); found && word.Start == clamped.Start {
		return word
	}
	return clamped
}

func dedent(text string) string {
	lines := strings.Split(text, "\n")
	width := -1
	for _, line := range lines {
		if jskit.Trim(line) == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if width < 0 || indent < width {
			width = indent
		}
	}
	for index, line := range lines {
		lines[index] = sliceUnits(line, max(width, 0), jskit.Length(line))
	}
	return strings.Join(lines, "\n")
}

// fixComparison is the scanner's rewrite of this exact code; the generic rule example is only a fallback.
func fixComparison(fix *workspaceFix) *comparison {
	shown := 0
	for index, candidate := range fix.Changes {
		if !candidate.Create {
			shown = index
			break
		}
	}
	var created []string
	edited := 0
	for index, other := range fix.Changes {
		switch {
		case index == shown:
		case other.Create:
			created = append(created, other.File)
		default:
			edited++
		}
	}
	more := ""
	if edited > 0 {
		more = " Also changes " + strconv.Itoa(edited) + " more place(s)."
	}
	if len(created) > 0 {
		more += " Also creates " + strings.Join(created, ", ") + "."
	}
	first := fix.Changes[shown]
	before, after := dedent(first.Before), dedent(first.After)
	if first.Create {
		before, after = "(new file "+first.File+")", jskit.TrimEnd(first.After)
	}
	note := ""
	if fix.Note != nil {
		note = *fix.Note
	}
	note += more
	if fix.RequiresReview {
		note += " Review this change and apply it individually."
	}
	return &comparison{kind: "source", before: before, after: after,
		note: jskit.Trim(note + " Use the Apply fix code action or the code lens above the line.")}
}

func examplesFor(document *editorDocument, at textRange, anchored *anchor) (*fixExample, *comparison) {
	// Every source checker but maintainability shares the source examples, which fall back to the security ones.
	lookup := sourceExample
	if anchored.source == maintainabilitySource {
		lookup = maintainabilityExample
	}
	example := lookup(anchored.ruleID, document.languageID, anchored.message)
	if anchored.fix != nil {
		return example, fixComparison(anchored.fix)
	}
	return example, findingComparison(document, findingFacts{source: anchored.source, code: anchored.ruleID,
		message: anchored.message, suggestion: anchored.suggestion, saved: anchored.comparison, at: at}, example)
}

// liveLine is where a saved line is in the live document.
func liveLine(document *editorDocument, line int, original *savedSource, root string) (int, bool) {
	if document == nil || !document.isDirty && (original == nil || original.document == document) {
		return line, true
	}
	if original == nil || original.root != root && !isRealPathInside(root, document.filename) {
		return 0, false
	}
	if document.lineMap == nil || document.lineMap.source != original.document {
		document.lineMap = alignEditorLines(original.document, document)
	}
	if line == document.lineMap.replacedLine {
		return line, true
	}
	return document.lineMap.unchangedLine(line)
}

var loneCarriageReturn = regexp.MustCompile("\r\n?")

func newlinesOnly(text string) string {
	return loneCarriageReturn.ReplaceAllStringFunc(text, func(found string) string {
		if found == "\r" {
			return "\n"
		}
		return found
	})
}

// findingFixIsApplied hides a finding only when the live buffer matches its exact single-file edit to the reported
// snapshot.
func findingFixIsApplied(fixer textFixer, entry *publishedFinding, document *editorDocument) bool {
	if document == nil || entry.original == nil || entry.original.document == document ||
		entry.anchor.fix == nil || len(entry.anchor.fix.Changes) != 1 {
		return false
	}
	original := entry.original.document
	applied := entry.anchor.fix.Changes[0]
	if applied.Create || fileKey(applied.Filename) != fileKey(entry.filename) || applied.Before == applied.After {
		return false
	}
	row := applied.Line - 1
	before, after := jskit.SplitLines(applied.Before), jskit.SplitLines(applied.After)
	if original.lineCount()-len(before)+len(after) != document.lineCount() {
		return false
	}
	for index, line := range after {
		if row+index >= document.lineCount() || document.line(row+index) != line {
			return false
		}
	}
	saved, current := newlinesOnly(original.text), newlinesOnly(document.text)
	// A single-line replacement keeps the original terminator. Compare the untouched text directly.
	if len(before) == 1 && len(after) == 1 {
		if row < 0 || row >= original.lineCount() || original.line(row) != applied.Before ||
			len(saved)-len(applied.Before)+len(applied.After) != len(current) {
			return false
		}
		start := 0
		for range row {
			start = start + strings.IndexByte(saved[start:], '\n') + 1
		}
		return strings.HasPrefix(current, saved[:start]) && strings.HasSuffix(current, saved[start+len(applied.Before):])
	}
	// Use the editor's replacement semantics, including mixed line endings and an unterminated EOF.
	text, ok := fixer.ApplyExact(saved, applied)
	return ok && text == current
}

func mayHaveMovedToLine(entry *publishedFinding, document *editorDocument, editorLine int) bool {
	if entry.original == nil || document == nil {
		return true
	}
	if entry.original.document == document {
		return false
	}
	current, found := liveLine(document, entry.anchor.line, entry.original, entry.original.root)
	return !found || current == editorLine+1
}

func columnAfterIndentChange(column int, originalText, currentText string) (int, bool) {
	if originalText == currentText {
		return column, true
	}
	if jskit.Trim(originalText) != jskit.Trim(currentText) {
		return column, false
	}
	adjusted := column + jskit.Length(indentOf(currentText)) - jskit.Length(indentOf(originalText))
	return adjusted, adjusted >= 1
}

func currentIssueRange(document *editorDocument, entry *publishedFinding, root string, atLine *int) (textRange, bool) {
	original := entry.original
	if !document.isDirty && (original == nil || original.document == document) {
		return entry.diagnostic.Range, true
	}
	if original == nil || entry.anchor.line > original.document.lineCount() {
		return textRange{}, false
	}
	originalText := original.document.line(entry.anchor.line - 1)
	if atLine != nil && jskit.Trim(originalText) != jskit.Trim(document.line(*atLine)) {
		return textRange{}, false
	}
	line, found := liveLine(document, entry.anchor.line, original, root)
	if !found || atLine != nil && line != *atLine+1 {
		return textRange{}, false
	}
	column, matched := columnAfterIndentChange(entry.anchor.column, originalText, document.line(line-1))
	if !matched {
		return textRange{}, false
	}
	return sourceRange(line, column, document), true
}

// hoverFor includes each distinct explanation at the position.
func hoverFor(document *editorDocument, entries []*publishedFinding, at position, root string) (string, textRange, bool) {
	var sections []string
	var around textRange
	word, hasWord := wordRangeAt(document, at)
	for _, entry := range entries {
		if at.Line < 0 || at.Line >= document.lineCount() {
			break
		}
		issue, found := currentIssueRange(document, entry, root, &at.Line)
		if !found {
			continue
		}
		covered := issue
		if hasWord && word.Start == issue.Start {
			covered = word
		}
		if !rangeContains(covered, at) {
			continue
		}
		example, compared := examplesFor(document, issue, entry.anchor)
		section := hoverMarkdown(document.languageID, entry.anchor, entry.docsHref(), example, compared)
		if section == "" {
			continue
		}
		if len(sections) == 0 {
			around = covered
		}
		sections = appendNew(sections, section)
	}
	if len(sections) == 0 {
		return "", textRange{}, false
	}
	return strings.Join(sections, "\n\n---\n\n"), around, true
}

// publisher is what the findings of one checker report share while they are published.
type publisher struct {
	root, source string
	logError     func(string)
	isDismissed  func(dismissalEntry) bool
	severityFor  func(filename string) string
	documentFor  func(filename string) *editorDocument
	// savedDocumentFor reads the current saved text once when assigning new report sites to a dirty buffer.
	savedDocumentFor func(filename string) *editorDocument
	uriFor           func(filename string) string

	// snapshots holds the text each file had when the report was made, read at most once per report.
	snapshots map[string]*editorDocument
	isInside  func(string) bool
}

type fileLocation struct {
	filename, uri string
	at            textRange
	original      *savedSource
}

// location places a site. reported is the finding the site belongs to and index which of its sites it is: 0 for the
// finding itself. synthetic marks a database finding's made-up site.
func (p *publisher) location(value any, reported *finding, index int, synthetic bool) (fileLocation, bool) {
	at, ok := locatedSite(value)
	if !ok {
		return fileLocation{}, false
	}
	filename, ok := insideRoot(p.root, at.file, false)
	if !ok {
		return fileLocation{}, false
	}
	uri := p.uriFor(filename)
	document := p.documentFor(filename)
	// Only database findings have a synthetic site, even in a project without package.json.
	if document == nil && !synthetic {
		return fileLocation{}, false
	}
	if document != nil && !document.isDirty {
		key := fileKey(filename)
		if _, known := p.snapshots[key]; !known {
			p.snapshots[key] = document
		}
	}
	original := reported.sources[index]
	if original == nil && document != nil && document.version != nil && p.isInside(filename) {
		saved := document
		if document.isDirty {
			saved = p.savedDocumentFor(filename)
		}
		if saved != nil {
			original = &savedSource{p.root, saved}
			if reported.sources == nil {
				reported.sources = map[int]*savedSource{}
			}
			reported.sources[index] = original
		}
	}
	line, found := liveLine(document, at.line, original, p.root)
	if !found {
		return fileLocation{}, false
	}
	column := at.column
	if original != nil && document != nil && original.document != document {
		if adjusted, matched := columnAfterIndentChange(column, original.document.line(at.line-1), document.line(line-1)); matched {
			column = adjusted
		}
	}
	return fileLocation{filename, uri, sourceRange(line, column, document), original}, true
}

// resolveWorkspaceFix resolves each change inside the folder; a path outside it, also through a link, drops the whole
// fix.
func (p *publisher) resolveWorkspaceFix(value any) *workspaceFix {
	fix, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	items, _ := fix["changes"].([]any)
	if len(items) == 0 {
		return nil
	}
	changes := make([]change, 0, len(items))
	for _, item := range items {
		made, ok := item.(map[string]any)
		if !ok {
			return nil
		}
		file, hasFile := made["file"].(string)
		before, hasBefore := made["before"].(string)
		after, hasAfter := made["after"].(string)
		line, hasLine := safeInteger(made["line"])
		if !hasFile || strings.ContainsRune(file, 0) || !hasBefore || !hasAfter || !hasLine || line < 1 {
			return nil
		}
		filename, ok := insideRoot(p.root, file, false)
		if !ok || !p.isInside(filename) {
			return nil
		}
		create, _ := made["create"].(bool)
		changes = append(changes, change{raw: made, File: file, Filename: filename, Line: line, Before: before, After: after, Create: create})
	}
	var snapshot *sourceSnapshot
	if value, present := fix["sourceSnapshot"]; present {
		snapshot = resolveSourceSnapshot(value, func(file string) (string, bool) {
			filename, ok := insideRoot(p.root, file, true)
			return filename, ok && p.isInside(filename)
		})
		if snapshot == nil {
			return nil
		}
	}
	explicit := fix["requiresExplicitSelection"] == true || fix["safety"] == "unsafe"
	resolved := &workspaceFix{Changes: changes, SourceSnapshot: snapshot,
		RequiresReview: fix["requiresReview"] == true || explicit, RequiresExplicitSelection: explicit}
	if note, ok := fix["note"].(string); ok {
		resolved.Note = &note
	}
	return resolved
}

const editorSnapshotFileLimit = 512

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func resolveSourceSnapshot(value any, resolve func(string) (string, bool)) *sourceSnapshot {
	snapshot, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	files, _ := snapshot["files"].([]any)
	hash, _ := snapshot["hash"].(string)
	if len(files) == 0 || len(files) > editorSnapshotFileLimit || !sha256Hex.MatchString(hash) {
		return nil
	}
	usable := func(value any) (string, bool) {
		file, ok := value.(string)
		if !ok || file == "" || strings.ContainsRune(file, 0) {
			return "", false
		}
		return resolve(file)
	}
	resolved := &sourceSnapshot{Hash: hash}
	for _, file := range files {
		filename, ok := usable(file)
		if !ok {
			return nil
		}
		resolved.Files = append(resolved.Files, filename)
	}
	membership, present := snapshot["membership"]
	if !present {
		return resolved
	}
	member, ok := membership.(map[string]any)
	if !ok {
		return nil
	}
	root, ok := usable(member["root"])
	memberHash, _ := member["hash"].(string)
	if !ok || !sha256Hex.MatchString(memberHash) {
		return nil
	}
	resolved.Membership = &sourceMembership{root, memberHash}
	return resolved
}

const snapshotByteLimit = 8 * 1024 * 1024

func sourceSnapshotMatches(snapshot *sourceSnapshot, read func(file string, maximumBytes int) (string, bool), resolveRoot func(string) string) bool {
	if snapshot == nil {
		return true
	}
	if membership := snapshot.Membership; membership != nil {
		root := resolveRoot(membership.Root)
		if root == "" {
			return false
		}
		hash, ok := coreresource2.ProjectMembershipHash(engine.NewSession().FS(), root)
		if !ok || hash != membership.Hash {
			return false
		}
	}
	remaining := snapshotByteLimit
	texts := make([]string, 0, len(snapshot.Files))
	for _, file := range snapshot.Files {
		text, ok := read(file, remaining)
		if !ok {
			return false
		}
		if remaining -= len(text); remaining < 0 {
			return false
		}
		texts = append(texts, text)
	}
	return coreresource2.SourceHash(texts) == snapshot.Hash
}

// workspaceFixOf resolves a finding's fix once per folder root: resolving links costs a system call per path.
func (p *publisher) workspaceFixOf(reported *finding) *workspaceFix {
	if reported.fixRoot != p.root {
		reported.fixRoot, reported.fix = p.root, p.anchoredFix(reported)
	}
	return reported.fix
}

// anchoredFix records the saved text a fix was made for: a report can outlive a save.
func (p *publisher) anchoredFix(reported *finding) *workspaceFix {
	if reported.raw["fixable"] == false {
		return nil
	}
	fix := p.resolveWorkspaceFix(reported.raw["fix"])
	if fix == nil {
		return nil
	}
	hashes := map[string]string{}
	for _, made := range fix.Changes {
		if made.Create {
			continue
		}
		key := fileKey(made.Filename)
		if _, done := hashes[key]; done {
			continue
		}
		document := p.savedSnapshot(made.Filename)
		if document == nil {
			return nil
		}
		hashes[key] = documentHash(document)
	}
	if len(hashes) > 0 {
		fix.SavedHashes = hashes
	}
	return fix
}

// severityOf: every finding is an optional suggestion, a warning by default and an error for a declared contract,
// unless the loadwise.severity setting picks one level for all of them.
func severityOf(reported *finding, setting string) int {
	if chosen, known := severityNames[setting]; known {
		return chosen
	}
	level := reported.raw["level"]
	ruleID, _ := reported.text("ruleId")
	if level == "error" || level != "warn" && slices.Contains(contractRules, ruleID) {
		return severityError
	}
	if level != "warn" && jsv.Truthy(reported.raw["contextualReason"]) {
		return severityInformation
	}
	return severityWarning
}

// savedSnapshot is the snapshot kept for the reported sites when there is one, otherwise the clean buffer or file.
func (p *publisher) savedSnapshot(filename string) *editorDocument {
	key := fileKey(filename)
	document, known := p.snapshots[key]
	if !known {
		document = p.documentFor(filename)
		if document == nil || document.isDirty {
			document = p.savedDocumentFor(filename)
		}
		p.snapshots[key] = document
	}
	return document
}

// flaggedLineText identifies a dismissed finding.
func (p *publisher) flaggedLineText(filename string, line int) string {
	snapshot := p.savedSnapshot(filename)
	if snapshot == nil || line < 1 || line > snapshot.lineCount() {
		return ""
	}
	return jskit.Trim(snapshot.line(line - 1))
}

func (p *publisher) relatedInformation(reported *finding, primary *publishedFinding) *[]relatedInformation {
	items, ok := reported.raw["related"].([]any)
	if !ok {
		return nil
	}
	label := "Matching implementation"
	if reported.raw["ruleId"] == "dependency-cycle" {
		label = "Import in this cycle"
	} else if reported.raw["ruleId"] == "pg-transaction-on-pool" {
		label = poolBoundaryLabel
	}
	links := []relatedInformation{}
	for index, item := range items {
		if link, found := p.location(item, reported, index+1, true); found {
			links = append(links, relatedInformation{locationLink{link.uri, link.at}, label})
			if primary.pool != nil && link.uri == primary.uri {
				at, _ := locatedSite(item)
				primary.pool.lines = append(primary.pool.lines, at.line)
			}
		}
	}
	return &links
}

func (p *publisher) publish(reported *finding) *publishedFinding {
	raw := reported.raw
	// A live-database finding names a table, not a file. It is shown on the first line of package.json.
	database := false
	if _, hasFile := raw["file"]; !hasFile {
		target, hasTarget := raw["target"].(string)
		message, hasMessage := raw["message"].(string)
		if hasTarget && hasMessage {
			database = true
			made := map[string]any{}
			for name, value := range raw {
				made[name] = value
			}
			made["file"], made["line"], made["column"], made["message"] = "package.json", 1.0, 1.0, target+": "+message
			raw = made
		}
	}
	at, ok := locatedSite(raw)
	message, hasMessage := raw["message"].(string)
	ruleID, hasRule := raw["ruleId"].(string)
	if !ok || !hasMessage || !hasRule {
		return nil
	}
	found, ok := p.location(raw, reported, 0, database)
	if !ok {
		return nil
	}
	// Line text, neighbours and scopes of repeated findings all come from the same saved text.
	if found.original != nil {
		p.snapshots[fileKey(found.filename)] = found.original.document
	}
	dismissal := dismissalEntry{file: found.filename, ruleID: ruleID}
	if database {
		if target, ok := raw["target"].(string); ok {
			dismissal.lineText = &target
		}
	} else {
		text := p.flaggedLineText(found.filename, at.line)
		dismissal.lineText = &text
	}
	// The engine sees the whole matching group before any report filters run.
	if occurrence, ok := raw["dismissalOccurrence"].(string); ok {
		dismissal.occurrence = &occurrence
	}
	parts := []string{}
	for _, part := range []any{message, ruleAdvice[ruleID], raw["contextualReason"]} {
		if text, ok := part.(string); ok && text != "" {
			parts = append(parts, text)
		}
	}
	recipe, _ := raw["suggestedRecipe"].(string)
	anchored := &anchor{source: p.source, ruleID: ruleID, line: at.line, column: at.column,
		message: readable(strings.Join(parts, "\n")), suggestion: raw["suggestion"], comparison: raw["comparison"],
		fix: p.workspaceFixOf(reported), suggestedRecipe: recipe, dismissal: dismissal}

	summary, _, _ := strings.Cut(anchored.message, "\n")
	if jskit.Length(summary) > problemWidth {
		summary = jskit.TrimEnd(sliceUnits(summary, 0, problemWidth-1)) + "…"
	}
	var lineValue any
	if dismissal.lineText != nil {
		lineValue = *dismissal.lineText
	}
	identity := jsv.MustStringify([]jsv.Value{float64(anchored.line), float64(anchored.column), lineValue, anchored.message}, 0)
	var pool *poolReview
	if ruleID == "pg-transaction-on-pool" && anchored.fix != nil && len(anchored.fix.Changes) > 0 {
		pool = &poolReview{root: p.root, key: poolReviewKey(anchored.fix)}
		identity += pool.key
	}
	digest := sha256.Sum256([]byte(identity))
	result := diagnostic{Range: found.at, Message: summary, Severity: severityOf(reported, p.severityFor(found.filename)),
		Source: anchored.source, Code: ruleID, Data: hex.EncodeToString(digest[:])}
	if documentation := ruleDocURL(ruleID); documentation != "" {
		result.CodeDescription = &codeDescription{documentation}
	}
	entry := &publishedFinding{filename: found.filename, uri: found.uri, diagnostic: result, anchor: anchored, original: found.original, pool: pool}
	entry.diagnostic.RelatedInformation = p.relatedInformation(reported, entry)
	return entry
}

type scopeAt func(line, column int) []string

var (
	scriptFile     = regexp.MustCompile(`(?i)\.[cm]?[jt]sx?$`)
	pythonFile     = regexp.MustCompile(`(?i)\.py$`)
	pythonHeader   = regexp.MustCompile(`^(?:(?:async\s+)?def|class)\s+([^\s(:\[]+)`)
	closingComment = regexp.MustCompile(`^[#)\]}]`)
)

// pythonScopes keeps the enclosing declaration headers of each line.
func pythonScopes(text string) scopeAt {
	type declaration struct {
		indent int
		names  []string
	}
	var declarations []declaration
	var scopes [][]string
	for _, line := range jskit.SplitLines(text) {
		code := strings.TrimLeftFunc(line, jskit.IsWhitespace)
		indent := jskit.Length(line) - jskit.Length(code)
		if code != "" && !closingComment.MatchString(code) {
			for len(declarations) > 0 && declarations[len(declarations)-1].indent >= indent {
				declarations = declarations[:len(declarations)-1]
			}
		}
		current := []string{}
		if len(declarations) > 0 {
			current = declarations[len(declarations)-1].names
		}
		if header := pythonHeader.FindStringSubmatch(code); header != nil {
			current = append(slices.Clone(current), header[1])
			declarations = append(declarations, declaration{indent, current})
		}
		scopes = append(scopes, current)
	}
	return func(line, _ int) []string {
		if line < 1 || line > len(scopes) {
			return []string{}
		}
		return scopes[line-1]
	}
}

func scriptScopes(filename, text string) (lookup scopeAt, ok bool) {
	// Scopes refine dismissal identities. A parser failure must not prevent publication.
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	tree := engine.NewSession().ParseFile(filepath.ToSlash(filename), text)
	if tree == nil {
		return nil, false
	}
	at := finish.ScriptScopes(tree)
	return func(line, column int) []string { return at(line, column) }, true
}

func (p *publisher) identifyOccurrences(matches []*anchor, scopes scopeAt) {
	if len(matches) == 1 {
		occurrence := "1/1"
		matches[0].dismissal.occurrence = &occurrence
		return
	}
	slices.SortStableFunc(matches, func(left, right *anchor) int {
		if left.line != right.line {
			return left.line - right.line
		}
		return left.column - right.column
	})
	file := matches[0].dismissal.file
	snapshot := p.savedSnapshot(file)
	contexts := make([]string, len(matches))
	distinct := map[string]bool{}
	for index, match := range matches {
		var scope jsv.Value
		if scopes != nil {
			names := []jsv.Value{}
			for _, name := range scopes(match.line, match.column) {
				names = append(names, name)
			}
			scope = names
		}
		contexts[index] = jsv.MustStringify([]jsv.Value{scope, p.flaggedLineText(file, match.line-1), float64(match.column),
			p.flaggedLineText(file, match.line+1)}, 0)
		distinct[contexts[index]] = true
	}
	quoted := make([]jsv.Value, len(contexts))
	for index, context := range contexts {
		quoted[index] = context
	}
	digest := sha256.New()
	digest.Write([]byte(jsv.MustStringify(quoted, 0)))
	if len(distinct) < len(matches) {
		// The intervening source distinguishes otherwise identical sites in separate scopes.
		last := 0
		if snapshot != nil {
			last = min(matches[len(matches)-1].line, snapshot.lineCount())
		}
		for line := matches[0].line; line <= last; line++ {
			digest.Write([]byte("\n" + p.flaggedLineText(file, line)))
		}
	}
	group := hex.EncodeToString(digest.Sum(nil))
	for index, match := range matches {
		occurrence := strconv.Itoa(index+1) + "/" + strconv.Itoa(len(matches)) + "#" + group
		match.dismissal.occurrence = &occurrence
	}
}

// build is the diagnostics of one checker report, skipping findings outside the folder or dismissed.
func (p *publisher) build(findings []*finding) []*publishedFinding {
	p.snapshots = map[string]*editorDocument{}
	p.isInside = realPathChecker(p.root)
	var entries []*publishedFinding
	for _, reported := range findings {
		if entry := p.publish(reported); entry != nil {
			entries = append(entries, entry)
		}
	}
	var keys []string
	matching := map[string][]*anchor{}
	for _, entry := range entries {
		dismissal := entry.anchor.dismissal
		// Only older project CLIs need scope lookup. Protected rules never use dismissal identities.
		if dismissal.occurrence != nil || !finish.CanDismiss(dismissal.ruleID) {
			continue
		}
		line := "\x00"
		if dismissal.lineText != nil {
			line = *dismissal.lineText
		}
		key := fileKey(dismissal.file) + "\x00" + dismissal.ruleID + "\x00" + line
		if _, known := matching[key]; !known {
			keys = append(keys, key)
		}
		matching[key] = append(matching[key], entry.anchor)
	}
	scopes := map[string]scopeAt{}
	for _, key := range keys {
		matches := matching[key]
		if len(matches) < 2 {
			p.identifyOccurrences(matches, nil)
			continue
		}
		file := matches[0].dismissal.file
		if _, known := scopes[file]; !known {
			text := ""
			if snapshot := p.savedSnapshot(file); snapshot != nil {
				text = snapshot.text
			}
			switch {
			case pythonFile.MatchString(file):
				scopes[file] = pythonScopes(text)
			case scriptFile.MatchString(file):
				if lookup, ok := scriptScopes(file, text); ok {
					scopes[file] = lookup
				} else {
					p.logError("Could not index diagnostic scopes for " + file)
				}
			}
		}
		p.identifyOccurrences(matches, scopes[file])
	}
	return slices.DeleteFunc(entries, func(entry *publishedFinding) bool { return p.isDismissed(entry.anchor.dismissal) })
}
