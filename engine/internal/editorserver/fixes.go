package editorserver

// Workspace edits that apply scanner fixes, and the code actions and code lenses offering them. A fix stores the exact
// original lines, so it applies only where they still exist in the editor's buffer (or the saved file). The edit goes
// through the editor, so undo restores the original code. Nothing here writes a source file.

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// textFixer is the text rules of applying a fix, shared with `loadwise fix`.
type textFixer interface {
	// LocateExact is the row the change's original lines are at when it is the reported one, or -1.
	LocateExact(lines []string, made change) int
	IsApplied(lines []string, row int, made change) bool
	CombineNamedImports(before, first, second string) (string, bool)
	// ApplyExact is text with the change made at its reported line.
	ApplyExact(text string, made change) (string, bool)
}

type editFixer struct{}

func editChange(made change) edit.Change {
	return edit.Change{File: made.File, Line: made.Line, Before: made.Before, After: made.After, Create: made.Create}
}

func (editFixer) LocateExact(lines []string, made change) int {
	return edit.LocateChange(lines, editChange(made), true)
}

func (editFixer) IsApplied(lines []string, row int, made change) bool {
	return edit.IsChangeApplied(lines, row, editChange(made))
}

func (editFixer) CombineNamedImports(before, first, second string) (string, bool) {
	return edit.CombineImportAdditions(before, first, second)
}

func (editFixer) ApplyExact(text string, made change) (string, bool) {
	result, err := edit.ApplyChanges(text, []edit.Change{editChange(made)}, edit.Options{ExactLocation: true})
	return result, err == nil
}

// fixWorkspace is how the server reads files and names them for the editor.
type fixWorkspace struct {
	fixer textFixer
	// rootFor is the workspace folder owning the path, "" when none is open.
	rootFor func(filename string) string
	// documentFor is the open buffer or the saved file, nil when there is none. diskFile is what to read.
	documentFor  func(filename, diskFile string) *editorDocument
	snapshotText func(filename string, maximumBytes int, diskFile string) (string, bool)
	uriFor       func(filename string) string

	canCreateFiles, supportsDocumentChanges bool
	failureHandling                         string
}

const (
	staleFixMessage           = "The code changed since the last scan. Save the file to rescan, then try again."
	noCreateMessage           = "This editor cannot create files through the language server, so the fix was not applied."
	overlappingChangesMessage = "This fix changes the same lines twice, so it was not applied."
	staleSourceSnapshot       = "Project sources changed after the scan; rescan to review this fix"
)

type operation struct {
	filename, diskFile, key, text, before string
	create                                bool
	version                               *int
	firstRow, lastRow                     int
	at                                    textRange
}

type fixEdit struct {
	edit         workspaceEditValue
	createdFiles []string
	targets      []fixTarget
}

type fixTarget struct{ filename, target string }

func targetOf(targets []fixTarget, filename string) string {
	for _, known := range targets {
		if known.filename == filename {
			return known.target
		}
	}
	return ""
}

func normalizeNewlines(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

// planCreate returns the operation, whether the file is already there as wanted, or why it cannot be made.
func planCreate(made change, workspace *fixWorkspace, diskFile string) (*operation, bool, string) {
	existing := workspace.documentFor(made.Filename, diskFile)
	// Never overwrite: the file may hold work written since the scan. The same content means already applied.
	if existing == nil {
		if !workspace.canCreateFiles {
			return nil, false, noCreateMessage
		}
		return &operation{filename: made.Filename, diskFile: diskFile, key: fileKey(made.Filename), create: true, text: made.After}, false, ""
	}
	if normalizeNewlines(existing.text) != normalizeNewlines(made.After) {
		return nil, false, made.File + " already exists, so the fix was not applied."
	}
	return nil, true, ""
}

type replacementSource struct {
	lines       []string
	visibleMark bool
	version     *int
	eol         string
	mapLine     func(int) (int, bool)
	savedHash   string
}

func replacementSourceOf(workspace *fixWorkspace, filename, diskFile string) *replacementSource {
	document := workspace.documentFor(filename, diskFile)
	if document == nil {
		return nil
	}
	// Some clients expose the signature. Match scanner text without it but leave it outside the edit.
	source := &replacementSource{lines: splitDocumentLines(strings.TrimPrefix(document.text, byteOrderMark)),
		visibleMark: strings.HasPrefix(document.text, byteOrderMark), version: document.version, eol: document.eol}
	if !document.isDirty {
		source.savedHash = documentHash(document)
		return source
	}
	saved := readDiskDocument(diskFile, maxEditorDocumentBytes)
	if saved == nil {
		return nil
	}
	source.mapLine = alignEditorLines(saved, document).unchangedLine
	source.savedHash = documentHash(saved)
	return source
}

func planReplace(made change, workspace *fixWorkspace, diskFile string, sources map[string]*replacementSource, expectedHash *string) (*operation, bool, string) {
	key := fileKey(made.Filename)
	source, known := sources[key]
	if !known {
		source = replacementSourceOf(workspace, made.Filename, diskFile)
		sources[key] = source
	}
	if source == nil || expectedHash != nil && source.savedHash != *expectedHash {
		return nil, false, staleFixMessage
	}
	if made.Line == 1 {
		made.Before = strings.TrimPrefix(made.Before, byteOrderMark)
		made.After = strings.TrimPrefix(made.After, byteOrderMark)
	}
	lineCount := len(jskit.SplitLines(made.Before))
	targetLine := made.Line
	if source.mapLine != nil {
		mapped, found := source.mapLine(made.Line)
		if !found {
			return nil, false, staleFixMessage
		}
		targetLine = mapped
		// A repeated line at either edge of a multi-line replacement can belong to the user's insertion.
		for offset := 1; offset < lineCount; offset++ {
			if next, found := source.mapLine(made.Line + offset); !found || next != targetLine+offset {
				return nil, false, staleFixMessage
			}
		}
	}
	moved := made
	moved.Line = targetLine
	// The code moved or changed since the scan; applying the stored rewrite could clobber the new code.
	row := workspace.fixer.LocateExact(source.lines, moved)
	if row == -1 {
		return nil, false, staleFixMessage
	}
	if workspace.fixer.IsApplied(source.lines, row, moved) {
		return nil, true, ""
	}
	lastRow := row + lineCount - 1
	start, end := 0, jskit.Length(source.lines[lastRow])
	if source.visibleMark && row == 0 {
		start = 1
	}
	if source.visibleMark && lastRow == 0 {
		end++
	}
	return &operation{filename: made.Filename, key: key, version: source.version, firstRow: row, lastRow: lastRow,
		at:   textRange{position{row, start}, position{lastRow, end}},
		text: strings.Join(jskit.SplitLines(made.After), source.eol), before: made.Before}, false, ""
}

// claimedFile is the rows a fix already claimed in one file.
type claimedFile struct {
	created bool
	rows    []*operation
}

func overlaps(claimed map[string]*claimedFile, made *operation) bool {
	taken := claimed[made.key]
	if taken == nil {
		return false
	}
	return made.create || taken.created || slices.ContainsFunc(taken.rows, func(previous *operation) bool {
		return made.firstRow <= previous.lastRow && previous.firstRow <= made.lastRow
	})
}

func claim(claimed map[string]*claimedFile, made *operation) {
	taken := claimed[made.key]
	if taken == nil {
		taken = &claimedFile{}
		claimed[made.key] = taken
	}
	if made.create {
		taken.created = true
	} else {
		taken.rows = append(taken.rows, made)
	}
}

// planFix resolves every change of one fix against the current files. Any stale change rejects the whole fix, so a
// multi-file fix applies all-or-nothing.
func planFix(fix *workspaceFix, workspace *fixWorkspace, targets []fixTarget, sources map[string]*replacementSource) ([]*operation, string) {
	snapshotPath := func(filename string) string {
		root := workspace.rootFor(filename)
		if root == "" {
			return ""
		}
		return resolvedPathInside(root, filename)
	}
	read := func(filename string, maximumBytes int) (string, bool) {
		diskFile := targetOf(targets, filename)
		if diskFile == "" {
			diskFile = snapshotPath(filename)
		}
		if diskFile == "" {
			return "", false
		}
		return workspace.snapshotText(filename, maximumBytes, diskFile)
	}
	if !sourceSnapshotMatches(fix.SourceSnapshot, read, snapshotPath) {
		return nil, staleSourceSnapshot
	}
	var operations []*operation
	claimed := map[string]*claimedFile{}
	alreadyApplied := 0
	for _, made := range fix.Changes {
		diskFile := targetOf(targets, made.Filename)
		if diskFile == "" {
			return nil, staleFixMessage
		}
		var planned *operation
		var applied bool
		var problem string
		if made.Create {
			planned, applied, problem = planCreate(made, workspace, diskFile)
		} else {
			var expected *string
			if hash, known := fix.SavedHashes[fileKey(made.Filename)]; known {
				expected = &hash
			}
			planned, applied, problem = planReplace(made, workspace, diskFile, sources, expected)
		}
		if applied {
			alreadyApplied++
			continue
		}
		if planned == nil {
			return nil, problem
		}
		// Each change is planned against the unchanged file, so two of them on one line would both apply.
		if overlaps(claimed, planned) {
			return nil, overlappingChangesMessage
		}
		claim(claimed, planned)
		operations = append(operations, planned)
	}
	if len(operations) == 0 && alreadyApplied > 0 {
		return nil, "This fix is already applied."
	}
	return operations, ""
}

// documentChanges puts new files first: an editor that aborts on a failed operation keeps the ones before it.
func documentChanges(operations []*operation, workspace *fixWorkspace) []*documentChange {
	changes := []*documentChange{}
	byFile := map[string]*documentChange{}
	ordered := slices.Clone(operations)
	slices.SortStableFunc(ordered, func(left, right *operation) int {
		switch {
		case left.create == right.create:
			return 0
		case left.create:
			return -1
		}
		return 1
	})
	for _, made := range ordered {
		uri := workspace.uriFor(made.filename)
		if made.create {
			changes = append(changes,
				&documentChange{Kind: "create", URI: uri, Options: &createOptions{}},
				&documentChange{TextDocument: &versionedDocument{URI: uri}, Edits: []textEdit{{NewText: made.text}}})
			continue
		}
		replacement := textEdit{made.at, made.text}
		if known := byFile[made.key]; known != nil {
			known.Edits = append(known.Edits, replacement)
			continue
		}
		entry := &documentChange{TextDocument: &versionedDocument{uri, made.version}, Edits: []textEdit{replacement}}
		byFile[made.key] = entry
		changes = append(changes, entry)
	}
	return changes
}

func editOf(operations []*operation, workspace *fixWorkspace, targets []fixTarget) *fixEdit {
	result := &fixEdit{targets: targets}
	for _, made := range operations {
		if made.create {
			result.createdFiles = append(result.createdFiles, made.diskFile)
		}
	}
	if workspace.supportsDocumentChanges {
		changes := documentChanges(operations, workspace)
		result.edit.DocumentChanges = &changes
		return result
	}
	result.edit.Changes = map[string][]textEdit{}
	for _, made := range operations {
		if !made.create {
			uri := workspace.uriFor(made.filename)
			result.edit.Changes[uri] = append(result.edit.Changes[uri], textEdit{made.at, made.text})
		}
	}
	return result
}

// currentText fails for text the editor could not save back as UTF-8.
func currentText(filename string) error {
	contents, err := observed.ReadFile(filename)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !utf8.Valid(contents) {
		return errors.New("Invalid UTF-8 in fix target: " + filename + ". Save the file as UTF-8 before applying fixes.")
	}
	return nil
}

func resolveTargets(fixes []*workspaceFix, workspace *fixWorkspace) ([]fixTarget, string) {
	var targets []fixTarget
	for _, fix := range fixes {
		for _, made := range fix.Changes {
			if targetOf(targets, made.Filename) != "" {
				continue
			}
			// A report can outlive a folder or a symlink target. Check each distinct path again before reading it.
			target := ""
			if root := workspace.rootFor(made.Filename); root != "" {
				target = resolvedPathInside(root, made.Filename)
			}
			if target == "" {
				return nil, "The fix target is outside the workspace. Rescan before applying the fix."
			}
			if err := currentText(target); err != nil {
				return nil, err.Error()
			}
			targets = append(targets, fixTarget{made.Filename, target})
		}
	}
	return targets, ""
}

// targetError rejects links that moved while planning.
func targetError(planned *fixEdit, workspace *fixWorkspace) string {
	for _, known := range planned.targets {
		root := workspace.rootFor(known.filename)
		if root == "" || resolvedPathInside(root, known.filename) != known.target {
			return "The fix target changed. Rescan before applying the fix."
		}
	}
	return ""
}

// fixEditOf is the edit applying one fix, or why it cannot apply. expectedRow is -1 when any row is acceptable.
func fixEditOf(fix *workspaceFix, workspace *fixWorkspace, expectedRow int) (*fixEdit, string) {
	targets, problem := resolveTargets([]*workspaceFix{fix}, workspace)
	if problem != "" {
		return nil, problem
	}
	operations, problem := planFix(fix, workspace, targets, map[string]*replacementSource{})
	if problem != "" {
		return nil, problem
	}
	if expectedRow >= 0 && (len(operations) != 1 || operations[0].create || operations[0].firstRow != expectedRow) {
		return nil, staleFixMessage
	}
	result := editOf(operations, workspace, targets)
	if problem = targetError(result, workspace); problem != "" {
		return nil, problem
	}
	return result, ""
}

func sharedImport(claimed map[string]*claimedFile, made *operation, fixer textFixer) (*operation, string, bool) {
	taken := claimed[made.key]
	if made.create || made.firstRow != made.lastRow || taken == nil {
		return nil, "", false
	}
	for _, previous := range taken.rows {
		if previous.firstRow != made.firstRow || previous.lastRow != made.lastRow || previous.before != made.before {
			continue
		}
		text, ok := fixer.CombineNamedImports(made.before, previous.text, made.text)
		return previous, text, ok
	}
	return nil, "", false
}

// bulkFixesFor: identical rewrites can come from several findings. Any request for review applies to the shared one.
func bulkFixesFor(entries []*publishedFinding) (eligible []*workspaceFix, reviewCount int) {
	var keys []string
	unique := map[string]*workspaceFix{}
	for _, entry := range entries {
		fix := entry.anchor.fix
		if fix == nil {
			continue
		}
		encoded, err := jsonMarshal(fix.Changes)
		if err != nil {
			continue
		}
		key := string(encoded)
		if _, known := unique[key]; !known {
			keys = append(keys, key)
			unique[key] = fix
		} else if fix.RequiresReview {
			unique[key] = fix
		}
	}
	for _, key := range keys {
		if unique[key].RequiresReview {
			reviewCount++
		} else {
			eligible = append(eligible, unique[key])
		}
	}
	return eligible, reviewCount
}

// fixAllEdit is every applicable fix in one edit, so one undo reverts them all. Stale and overlapping fixes are
// skipped whole.
func fixAllEdit(fixes []*workspaceFix, workspace *fixWorkspace) (result *fixEdit, applied, skipped int, problem string) {
	rejected := func(reason string) (*fixEdit, int, int, string) {
		return editOf(nil, workspace, nil), 0, len(fixes), reason
	}
	targets, reason := resolveTargets(fixes, workspace)
	if reason != "" {
		return rejected(reason)
	}
	claimed := map[string]*claimedFile{}
	var operations []*operation
	sources := map[string]*replacementSource{}
	for _, fix := range fixes {
		planned, reason := planFix(fix, workspace, targets, sources)
		if reason != "" {
			continue
		}
		var additions []*operation
		merged := map[*operation]string{}
		for _, made := range planned {
			if !overlaps(claimed, made) {
				additions = append(additions, made)
				continue
			}
			previous, text, ok := sharedImport(claimed, made, workspace.fixer)
			if !ok {
				break
			}
			merged[previous] = text
		}
		// A later statement conflict must also discard the tentative import addition.
		if len(additions)+len(merged) != len(planned) {
			continue
		}
		for previous, text := range merged {
			previous.text = text
		}
		for _, made := range additions {
			claim(claimed, made)
		}
		operations = append(operations, additions...)
		applied++
	}
	result = editOf(operations, workspace, targets)
	if reason = targetError(result, workspace); reason != "" {
		return rejected(reason)
	}
	return result, applied, len(fixes) - applied, ""
}

// missingFolders is the folders of the new files that do not exist yet, outermost first. A workspace edit can create a
// file but not a folder, so the server makes them before it sends such an edit.
func missingFolders(createdFiles []string) []string {
	var missing []string
	for _, filename := range createdFiles {
		for folder := filepath.Dir(filename); ; folder = filepath.Dir(folder) {
			if _, err := observed.Stat(folder); err == nil || filepath.Dir(folder) == folder {
				break
			}
			missing = appendNew(missing, folder)
		}
	}
	slices.SortStableFunc(missing, func(left, right string) int { return jskit.Length(left) - jskit.Length(right) })
	return missing
}

const (
	commandScan             = "loadwise.scan"
	commandApplyFix         = "loadwise.applyFix"
	commandApplyAllFixes    = "loadwise.applyAllFixes"
	commandDismiss          = "loadwise.dismiss"
	commandShowDismissed    = "loadwise.showDismissed"
	commandRestoreDismissed = "loadwise.restoreDismissed"

	quickFixKind    = "quickfix"
	fixAllKind      = "source.fixAll.loadwise"
	applyAllTitle   = "Apply all Loadwise fixes in this file"
	movedFixMessage = "Save and rescan to verify the edit target for this moved finding."
)

var serverCommands = []string{commandScan, commandApplyFix, commandApplyAllFixes, commandDismiss, commandShowDismissed, commandRestoreDismissed}

// kindRequested: `only` asks for a kind and everything below it, except that Loadwise fix-all answers only when named.
func kindRequested(only *[]string, kind string) bool {
	if kind == fixAllKind {
		return only != nil && slices.Contains(*only, kind)
	}
	return only == nil || slices.ContainsFunc(*only, func(requested string) bool {
		return kind == requested || strings.HasPrefix(kind, requested+".")
	})
}

// onLines: the lightbulb appears with the cursor anywhere on a flagged line.
func onLines(flagged, selected textRange) bool {
	last := selected.End.Line
	if selected.End.Character == 0 && selected.End.Line > selected.Start.Line {
		last--
	}
	return flagged.Start.Line <= last && flagged.End.Line >= selected.Start.Line
}

func newCommand(title, name string, argument any) *command {
	return &command{title, name, []any{argument}}
}

func individualFixTitle(entry *publishedFinding) string {
	if entry.anchor.fix.RequiresExplicitSelection {
		title := "Review fix: " + entry.anchor.ruleID
		if entry.pool != nil && entry.pool.showRoot {
			title += " (" + entry.pool.root + ")"
		}
		return title
	}
	return "Apply fix: " + entry.anchor.ruleID
}

func applyFixAction(entry *publishedFinding, fix *workspaceFix, workspace *fixWorkspace) codeAction {
	title := individualFixTitle(entry)
	preferred := !fix.RequiresReview
	action := codeAction{Title: title, Kind: quickFixKind, Diagnostics: []diagnostic{entry.diagnostic}, IsPreferred: &preferred}
	// Snapshot-bearing fixes read the project only when the user invokes the command.
	if fix.SourceSnapshot != nil {
		action.Command = newCommand(title, commandApplyFix, fix)
		return action
	}
	shiftedLine := entry.diagnostic.Range.Start.Line
	expectedRow := -1
	if shiftedLine != entry.anchor.line-1 {
		first := fix.Changes[0]
		relative := entry.anchor.line - first.Line
		if len(fix.Changes) != 1 || first.Create || fileKey(first.Filename) != fileKey(entry.filename) || relative < 0 ||
			relative >= len(jskit.SplitLines(first.Before)) {
			action.Disabled = &disabled{movedFixMessage}
			return action
		}
		expectedRow = shiftedLine - relative
	}
	result, problem := fixEditOf(fix, workspace, expectedRow)
	switch {
	case result == nil:
		if expectedRow >= 0 {
			problem = movedFixMessage
		}
		action.Disabled = &disabled{problem}
	// The command handles individual confirmation and creates any missing parent folders.
	case fix.RequiresExplicitSelection || len(missingFolders(result.createdFiles)) > 0:
		action.Command = newCommand(title, commandApplyFix, fix)
	default:
		action.Edit = &result.edit
	}
	return action
}

func dismissAction(entry *publishedFinding, title string, dismissal dismissalEntry) codeAction {
	return codeAction{Title: title, Kind: quickFixKind, Diagnostics: []diagnostic{entry.diagnostic},
		Command: newCommand(title, commandDismiss, dismissal)}
}

func quickFixes(entries, selected []*publishedFinding, uri string, workspace *fixWorkspace) []codeAction {
	var actions []codeAction
	fileWide := map[string]bool{}
	for _, entry := range selected {
		ruleID, dismissal := entry.anchor.ruleID, entry.anchor.dismissal
		if entry.anchor.fix != nil {
			actions = append(actions, applyFixAction(entry, entry.anchor.fix, workspace))
		}
		if !finish.CanDismiss(ruleID) {
			continue
		}
		actions = append(actions, dismissAction(entry, "Dismiss this finding ("+ruleID+")", dismissal))
		if fileWide[ruleID] {
			continue
		}
		fileWide[ruleID] = true
		actions = append(actions, dismissAction(entry, "Dismiss "+ruleID+" in this file",
			dismissalEntry{file: dismissal.file, ruleID: dismissal.ruleID}))
	}
	// A transaction review alone should not offer unrelated file-wide edits.
	if len(actions) > 0 && slices.ContainsFunc(selected, func(entry *publishedFinding) bool { return entry.pool == nil }) &&
		!slices.ContainsFunc(actions, func(action codeAction) bool { return action.Disabled != nil }) {
		if eligible, _ := bulkFixesFor(entries); len(eligible) > 1 {
			actions = append(actions, codeAction{Title: applyAllTitle, Kind: quickFixKind,
				Command: newCommand(applyAllTitle, commandApplyAllFixes, uri)})
		}
	}
	return actions
}

// fixAllActions runs for "Fix All" and code actions on save, so it carries the edit itself instead of a command.
func fixAllActions(entries []*publishedFinding, uri string, workspace *fixWorkspace) []codeAction {
	eligible, _ := bulkFixesFor(entries)
	if len(eligible) == 0 {
		return nil
	}
	result, applied, _, _ := fixAllEdit(eligible, workspace)
	if applied == 0 {
		return nil
	}
	if len(missingFolders(result.createdFiles)) > 0 {
		return []codeAction{{Title: applyAllTitle, Kind: fixAllKind, Command: newCommand(applyAllTitle, commandApplyAllFixes, uri)}}
	}
	return []codeAction{{Title: applyAllTitle, Kind: fixAllKind, Edit: &result.edit}}
}

// entriesOnLines offers a finding that unsaved edits moved on its current line.
func entriesOnLines(entries []*publishedFinding, selected textRange, workspace *fixWorkspace, root string) []*publishedFinding {
	var document *editorDocument
	if len(entries) > 0 {
		document = workspace.documentFor(entries[0].filename, entries[0].filename)
	}
	var found []*publishedFinding
	for _, entry := range entries {
		current := entry.diagnostic.Range
		if document != nil {
			if moved, ok := currentIssueRange(document, entry, root, nil); ok {
				current = moved
			}
		}
		// Resolve the sibling against the saved text, but keep the primary
		// position for validating a shifted checkout edit.
		if !onLines(current, selected) && (entry.pool == nil || !slices.ContainsFunc(entry.pool.lines, func(line int) bool {
			mapped, ok := liveLine(document, line, entry.original, root)
			return ok && onLines(textRange{Start: position{Line: mapped - 1}, End: position{Line: mapped - 1}}, selected)
		})) {
			continue
		}
		if current != entry.diagnostic.Range {
			moved := *entry
			moved.diagnostic.Range = current
			entry = &moved
		}
		found = append(found, entry)
	}
	return found
}

type clientDiagnostic struct {
	Range   textRange `json:"range"`
	Source  any       `json:"source"`
	Code    any       `json:"code"`
	Message any       `json:"message"`
	Data    any       `json:"data"`
}

func unchangedActionRange(entry *publishedFinding, document *editorDocument, root string) bool {
	if document == nil || entry.original == nil {
		return false
	}
	// Publication may already have adjusted the range for an unsaved indentation change.
	current, found := currentIssueRange(document, entry, root, nil)
	return found && current == entry.diagnostic.Range
}

func findingsForAction(entries []*publishedFinding, selected textRange, diagnostics []clientDiagnostic, workspace *fixWorkspace, root string) []*publishedFinding {
	if len(diagnostics) == 0 {
		return entriesOnLines(entries, selected, workspace, root)
	}
	var order []*publishedFinding
	chosen := map[*publishedFinding]textRange{}
	unresolvedPool := 0
	considerLinks := false
	for _, reported := range diagnostics {
		inRange := onLines(reported.Range, selected)
		pool := reported.Code == "pg-transaction-on-pool"
		if pool {
			// Even a diagnostic just outside the selection can be a stale
			// primary for a linked boundary inside it.
			unresolvedPool++
		} else if !inRange {
			continue
		}
		considerLinks = true
		var matches, candidates []*publishedFinding
		for _, entry := range entries {
			saved := entry.diagnostic
			if any(saved.Source) != reported.Source || saved.Code != reported.Code {
				continue
			}
			if reported.Data != nil && reported.Data == saved.Data || reported.Data == nil && any(saved.Message) == reported.Message {
				matches = append(matches, entry)
			}
		}
		for _, entry := range matches {
			if reported.Data != nil || entry.diagnostic.Range == reported.Range {
				candidates = append(candidates, entry)
			}
		}
		if len(candidates) != 1 {
			continue
		}
		entry := candidates[0]
		// An edit can move one occurrence onto another's published range, even after the buffer is saved.
		if len(matches) > 1 {
			document := workspace.documentFor(entry.filename, entry.filename)
			if slices.ContainsFunc(matches, func(other *publishedFinding) bool {
				if other == entry {
					return false
				}
				// A client can retain the original published range after a line shift.
				if other.diagnostic.Range.Start.Line != reported.Range.Start.Line {
					return mayHaveMovedToLine(other, document, reported.Range.Start.Line)
				}
				// Distinguishing two occurrences by column requires both ranges to remain current.
				return !unchangedActionRange(entry, document, root) || !unchangedActionRange(other, document, root)
			}) {
				continue
			}
		}
		if pool {
			unresolvedPool--
			if !inRange {
				continue
			}
		}
		if _, known := chosen[entry]; !known {
			order = append(order, entry)
		}
		chosen[entry] = reported.Range
	}
	found := make([]*publishedFinding, len(order))
	for index, entry := range order {
		moved := *entry
		moved.diagnostic.Range = chosen[entry]
		found[index] = &moved
	}
	// A range can cover one transaction's COMMIT and another's BEGIN.
	// Keep their independent reviews only when every supplied pool identity resolved.
	if considerLinks && unresolvedPool == 0 {
		var linked []*publishedFinding
		for _, entry := range entries {
			if entry.pool == nil || len(entry.pool.lines) == 0 || !entry.anchor.fix.RequiresExplicitSelection {
				continue
			}
			if _, selectedDirectly := chosen[entry]; !selectedDirectly {
				linked = append(linked, entry)
			}
		}
		for _, entry := range entriesOnLines(linked, selected, workspace, root) {
			if !onLines(entry.diagnostic.Range, selected) {
				found = append(found, entry)
			}
		}
	}
	return found
}

type codeActionParams struct {
	TextDocument struct {
		URI string `json:"uri"`
	} `json:"textDocument"`
	Range   textRange `json:"range"`
	Context struct {
		Only        *[]string          `json:"only"`
		Diagnostics []clientDiagnostic `json:"diagnostics"`
	} `json:"context"`
}

func codeActions(entries []*publishedFinding, params *codeActionParams, workspace *fixWorkspace, root string) []codeAction {
	actions := []codeAction{}
	if kindRequested(params.Context.Only, quickFixKind) {
		selected := findingsForAction(entries, params.Range, params.Context.Diagnostics, workspace, root)
		actions = append(actions, quickFixes(entries, selected, params.TextDocument.URI, workspace)...)
	}
	// Building the fix-all edit reads files, so it runs only when the editor asks for that kind.
	if kindRequested(params.Context.Only, fixAllKind) {
		actions = append(actions, fixAllActions(entries, params.TextDocument.URI, workspace)...)
	}
	return actions
}

// codeLenses puts buttons above each fixable line. In an unsaved buffer they follow the flagged line.
func codeLenses(entries []*publishedFinding, uri string, document *editorDocument, root string) []codeLens {
	lenses := []codeLens{}
	hasStaleFix := false
	for _, entry := range entries {
		anchored := entry.anchor
		if anchored.fix == nil {
			continue
		}
		current, found := currentIssueRange(document, entry, root, nil)
		expected, hashed := anchored.fix.SavedHashes[fileKey(entry.filename)]
		if !found || !document.isDirty && hashed && expected != documentHash(document) {
			hasStaleFix = true
			continue
		}
		at := textRange{position{current.Start.Line, 0}, position{current.Start.Line, 0}}
		lenses = append(lenses, codeLens{at, newCommand(individualFixTitle(entry), commandApplyFix, anchored.fix)})
		if finish.CanDismiss(anchored.ruleID) {
			lenses = append(lenses, codeLens{at, newCommand("Dismiss", commandDismiss, anchored.dismissal)})
		}
	}
	// The command takes a URI, so it cannot be restricted to just the still-visible fixes.
	if eligible, _ := bulkFixesFor(entries); !hasStaleFix && len(eligible) > 1 {
		title := "Apply all " + jsv.MustStringify(float64(len(eligible)), 0) + " Loadwise fixes in this file"
		lenses = append([]codeLens{{textRange{}, newCommand(title, commandApplyAllFixes, uri)}}, lenses...)
	}
	return lenses
}
