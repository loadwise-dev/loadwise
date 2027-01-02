package editorserver

// The workspace/executeCommand handlers. Arguments come back from the editor, so each one is checked again before it
// touches a file. A command runs on its own goroutine, as it waits for the editor's answers.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
)

// The protocol's message types.
const (
	messageError = iota + 1
	messageWarning
	messageInformation
)

// ask sends a request from a command's goroutine and waits for the answer.
func (s *server) ask(method string, params any) (json.RawMessage, error) {
	type answer struct {
		result  json.RawMessage
		failure error
	}
	answered := make(chan answer, 1)
	s.loop.post(func() {
		s.connection.request(method, params, func(result json.RawMessage, failure error) { answered <- answer{result, failure} })
	})
	given := <-answered
	return given.result, given.failure
}

// show sends a message without buttons and does not wait.
func (s *server) show(kind int, message string) {
	s.loop.post(func() {
		s.connection.request("window/showMessageRequest", map[string]any{"type": kind, "message": message, "actions": []any{}},
			func(json.RawMessage, error) {})
	})
}

// choose offers buttons and returns the picked title, "" for none.
func (s *server) choose(kind int, message string, titles []string) (string, error) {
	actions := []any{}
	for _, title := range titles {
		actions = append(actions, map[string]any{"title": title})
	}
	result, err := s.ask("window/showMessageRequest", map[string]any{"type": kind, "message": message, "actions": actions})
	if err != nil {
		return "", err
	}
	var picked struct {
		Title string `json:"title"`
	}
	if len(result) > 0 {
		if err := json.Unmarshal(result, &picked); err != nil {
			return "", err
		}
	}
	return picked.Title, nil
}

func (s *server) changeArgument(value any) (change, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return change{}, false
	}
	file, hasFile := object["file"].(string)
	filename, hasName := object["filename"].(string)
	before, hasBefore := object["before"].(string)
	after, hasAfter := object["after"].(string)
	line, hasLine := safeInteger(object["line"])
	if !hasFile || !hasName || !filepath.IsAbs(filename) || !hasBefore || !hasAfter || !hasLine || line < 1 {
		return change{}, false
	}
	folder := s.folderFor(filename)
	if folder == nil || !isRealPathInside(folder.root, filename) {
		return change{}, false
	}
	create := object["create"] == true
	raw := map[string]any{"file": file, "line": line, "before": before, "after": after}
	if create {
		raw["create"] = true
	}
	return change{raw: raw, File: file, Filename: filename, Line: line, Before: before, After: after, Create: create}, true
}

// workspaceSnapshot: a parent folder can own the scan even when a nested folder owns the first edit.
func (s *server) workspaceSnapshot(changes []change, snapshot any) *sourceSnapshot {
	for _, folder := range s.folders {
		inside := realPathChecker(folder.root)
		if slices.ContainsFunc(changes, func(made change) bool { return !inside(made.Filename) }) {
			continue
		}
		if resolved := resolveSourceSnapshot(snapshot, func(file string) (string, bool) {
			return file, filepath.IsAbs(file) && inside(file)
		}); resolved != nil {
			return resolved
		}
	}
	return nil
}

func (s *server) fixArgument(value any) *workspaceFix {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	items, _ := object["changes"].([]any)
	if len(items) == 0 {
		return nil
	}
	fix := &workspaceFix{}
	for _, item := range items {
		made, ok := s.changeArgument(item)
		if !ok {
			return nil
		}
		fix.Changes = append(fix.Changes, made)
	}
	if snapshot, present := object["sourceSnapshot"]; present {
		if fix.SourceSnapshot = s.workspaceSnapshot(fix.Changes, snapshot); fix.SourceSnapshot == nil {
			return nil
		}
	}
	if value, present := object["savedHashes"]; present {
		hashes, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		fix.SavedHashes = map[string]string{}
		for _, made := range fix.Changes {
			if made.Create {
				continue
			}
			key := fileKey(made.Filename)
			hash, ok := hashes[key].(string)
			if !ok {
				return nil
			}
			fix.SavedHashes[key] = hash
		}
	}
	if note, ok := object["note"].(string); ok {
		fix.Note = &note
	}
	fix.RequiresExplicitSelection = object["requiresExplicitSelection"] == true
	fix.RequiresReview = object["requiresReview"] == true || fix.RequiresExplicitSelection
	return fix
}

type folderDismissal struct {
	folder *folderState
	store  *dismissals
	entry  dismissalEntry
}

func (s *server) dismissalArgument(value any) *folderDismissal {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	file, hasFile := object["file"].(string)
	ruleID, hasRule := object["ruleId"].(string)
	if !hasFile || !hasRule || strings.ContainsRune(file, 0) || !filepath.IsAbs(file) {
		return nil
	}
	folder := s.folderFor(file)
	if folder == nil || !inside(folder.root, file) {
		return nil
	}
	entry := dismissalEntry{file: file, ruleID: ruleID}
	if text, ok := object["lineText"].(string); ok {
		entry.lineText = &text
		if occurrence, ok := object["occurrence"].(string); ok {
			entry.occurrence = &occurrence
		}
	}
	return &folderDismissal{folder, folder.dismissals, entry}
}

// makeFolders returns the folders it made, so a rejected edit leaves none behind.
func makeFolders(folders []string) ([]string, error) {
	var made []string
	for _, folder := range folders {
		err := os.Mkdir(folder, 0o777)
		if err == nil {
			made = append(made, folder)
		} else if !errors.Is(err, fs.ErrExist) {
			removeEmptyFolders(made)
			return nil, err
		}
	}
	return made, nil
}

func removeEmptyFolders(folders []string) {
	for index := len(folders) - 1; index >= 0; index-- {
		// The editor may have written into it after all; the folder then stays with its files.
		_ = os.Remove(folders[index])
	}
}

// mayBePartlyApplied: only a transactional editor guarantees a rollback.
func mayBePartlyApplied(failureHandling string, edit workspaceEditValue, failedChange *int) bool {
	operations, createsFiles := len(edit.Changes), false
	if edit.DocumentChanges != nil {
		operations = len(*edit.DocumentChanges)
		createsFiles = slices.ContainsFunc(*edit.DocumentChanges, func(made *documentChange) bool { return made.Kind != "" })
	}
	if operations < 2 || failedChange != nil && *failedChange == 0 || failureHandling == "transactional" {
		return false
	}
	return failureHandling != "textOnlyTransactional" || createsFiles
}

func (s *server) applyEdit(planned *fixEdit, failure string) (bool, error) {
	made, err := makeFolders(missingFolders(planned.createdFiles))
	if err != nil {
		s.show(messageWarning, failure+" "+err.Error())
		return false, nil
	}
	applied := false
	defer func() {
		if !applied {
			removeEmptyFolders(made)
		}
	}()
	problem, handling := "", ""
	s.loop.do(func() {
		workspace := s.fixWorkspace()
		problem, handling = targetError(planned, workspace), workspace.failureHandling
	})
	if problem != "" {
		s.show(messageWarning, problem)
		return false, nil
	}
	result, err := s.ask("workspace/applyEdit", map[string]any{"label": "Loadwise", "edit": planned.edit})
	if err != nil {
		return false, err
	}
	var answer struct {
		Applied      bool `json:"applied"`
		FailedChange *int `json:"failedChange"`
	}
	if err := json.Unmarshal(result, &answer); err != nil {
		return false, err
	}
	if applied = answer.Applied; applied {
		return true, nil
	}
	if mayBePartlyApplied(handling, planned.edit, answer.FailedChange) {
		failure += " The editor may have kept changes made before the failure; undo them or check the files the fix names."
	}
	s.show(messageWarning, failure)
	return false, nil
}

func (s *server) applyFix(value any) error {
	var fix *workspaceFix
	s.loop.do(func() { fix = s.fixArgument(value) })
	if fix == nil {
		s.show(messageWarning, "Loadwise could not read this fix.")
		return nil
	}
	if fix.RequiresExplicitSelection {
		note := "Review this Loadwise edit before applying it."
		if fix.Note != nil {
			note = *fix.Note
		}
		choice, err := s.choose(messageWarning, note, []string{"Apply fix"})
		if err != nil || choice != "Apply fix" {
			return err
		}
	}
	var planned *fixEdit
	problem := ""
	s.loop.do(func() { planned, problem = fixEditOf(fix, s.fixWorkspace(), -1) })
	if planned == nil {
		s.show(messageWarning, problem)
		return nil
	}
	_, err := s.applyEdit(planned, "Loadwise could not apply the fix.")
	return err
}

func (s *server) applyAllFixes(value any) error {
	var eligible []*workspaceFix
	var reviews, applied, skipped int
	var planned *fixEdit
	problem := ""
	s.loop.do(func() {
		var entries []*publishedFinding
		if uri, ok := value.(string); ok {
			entries = s.entriesFor(uri)
		}
		eligible, reviews = bulkFixesFor(entries)
		if len(eligible) > 0 || reviews > 0 {
			planned, applied, skipped, problem = fixAllEdit(eligible, s.fixWorkspace())
		}
	})
	if planned == nil {
		s.show(messageInformation, "Loadwise has no fixes for this file.")
		return nil
	}
	if problem != "" {
		s.show(messageWarning, problem)
		return nil
	}
	if applied > 0 {
		done, err := s.applyEdit(planned, "Loadwise could not apply the selected fixes.")
		if err != nil || !done {
			return err
		}
	}
	summary := "Loadwise applied " + strconv.Itoa(applied) + " fix(es)"
	note := ""
	if reviews > 0 {
		note = " " + strconv.Itoa(reviews) + " fix(es) require individual review."
	}
	if skipped == 0 {
		s.show(messageInformation, summary+"."+note)
	} else {
		s.show(messageWarning, summary+"; skipped "+strconv.Itoa(skipped)+" stale, overlapping or existing-file fix(es)."+note)
	}
	return nil
}

// saveDismissals writes off the loop; a file that cannot be read or written is left alone, and the editor says why.
func (s *server) saveDismissals(store *dismissals, transform func([]dismissalEntry) []dismissalEntry) bool {
	s.writing.Lock()
	defer s.writing.Unlock()
	entries, err := store.write(transform)
	if err != nil {
		s.show(messageError, "Loadwise could not update the dismissed findings: "+err.Error())
		return false
	}
	s.loop.do(func() {
		// A rescan or folder change can replace a nested store while the restore picker is open.
		if current := s.dismissalStoreFor(store.filename); current != nil {
			current.replace(entries)
		}
	})
	return true
}

func (s *server) dismiss(value any) {
	var target *folderDismissal
	s.loop.do(func() { target = s.dismissalArgument(value) })
	if target == nil {
		return
	}
	entry := target.entry
	if finish.CanDismiss(entry.ruleID) && inside(target.folder.root, entry.file) && !s.saveDismissals(target.store, addDismissal(entry)) {
		return
	}
	s.loop.do(func() { s.republishAll(false) })
}

func (s *server) allDismissed() []folderDismissal {
	var all []folderDismissal
	for _, owned := range s.dismissalStores() {
		for _, entry := range owned.store.current {
			all = append(all, folderDismissal{owned.folder, owned.store, entry})
		}
	}
	return all
}

func (s *server) restore(restored []folderDismissal) {
	changed := false
	var stores []*dismissals
	byStore := map[*dismissals][]folderDismissal{}
	for _, item := range restored {
		if byStore[item.store] == nil {
			stores = append(stores, item.store)
		}
		byStore[item.store] = append(byStore[item.store], item)
	}
	for _, store := range stores {
		items := byStore[store]
		open := false
		s.loop.do(func() { open = slices.Contains(s.folders, items[0].folder) })
		if !open {
			continue
		}
		entries := make([]dismissalEntry, len(items))
		for index, item := range items {
			entries[index] = item.entry
		}
		if s.saveDismissals(store, removeDismissals(entries)) {
			changed = true
		}
	}
	if changed {
		s.loop.do(func() { s.republishAll(false) })
	}
}

func describeDismissal(item folderDismissal, index int) string {
	line := "Whole file"
	if item.entry.lineText != nil {
		if line = *item.entry.lineText; line == "" {
			line = "(blank line)"
		}
	}
	text := strconv.Itoa(index+1) + ". " + item.entry.ruleID + " — " + relativePosix(item.folder.root, item.entry.file) + " — " + line
	if occurrence := item.entry.occurrence; occurrence != nil && *occurrence != "" && *occurrence != "1/1" {
		position, _, _ := strings.Cut(*occurrence, "#")
		text += " (" + position + ")"
	}
	return text
}

// A message request shows one button per entry, so long lists offer Restore all and the first few.
const maxRestoreButtons = 10

func (s *server) showDismissed() error {
	var dismissed []folderDismissal
	s.loop.do(func() { dismissed = s.allDismissed() })
	if len(dismissed) == 0 {
		s.show(messageInformation, "No Loadwise findings are dismissed.")
		return nil
	}
	restoreAll := "Restore all (" + strconv.Itoa(len(dismissed)) + ")"
	offset := 0
	for {
		page := dismissed[offset:min(offset+maxRestoreButtons, len(dismissed))]
		// Editors truncate long notifications, so each page lists only the entries its buttons restore.
		lines := []string{"Dismissed Loadwise findings:"}
		var restoreOne []string
		for index, item := range page {
			lines = append(lines, describeDismissal(item, offset+index))
			restoreOne = append(restoreOne, "Restore "+strconv.Itoa(offset+index+1))
		}
		titles := append([]string{restoreAll}, restoreOne...)
		if offset > 0 {
			titles = append(titles, "Previous")
		}
		if offset+maxRestoreButtons < len(dismissed) {
			titles = append(titles, "Next")
		}
		picked, err := s.choose(messageInformation, strings.Join(lines, "\n"), titles)
		switch {
		case err != nil || picked == "":
			return err
		case picked == restoreAll:
			s.restore(dismissed)
			return nil
		case picked == "Next":
			offset += maxRestoreButtons
		case picked == "Previous":
			offset = max(0, offset-maxRestoreButtons)
		default:
			if index := slices.Index(restoreOne, picked); index >= 0 {
				s.restore([]folderDismissal{dismissed[offset+index]})
			}
			return nil
		}
	}
}

func sameOptional(left, right *string) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

// restoreDismissed restores the entry given, or every dismissal without one.
func (s *server) restoreDismissed(value any, given bool) {
	var matching []folderDismissal
	s.loop.do(func() {
		if !given {
			matching = s.allDismissed()
			return
		}
		target := s.dismissalArgument(value)
		if target == nil {
			return
		}
		for _, item := range s.allDismissed() {
			if item.entry.ruleID == target.entry.ruleID && sameOptional(item.entry.lineText, target.entry.lineText) &&
				sameOptional(item.entry.occurrence, target.entry.occurrence) && samePathSpelling(item.entry.file, target.entry.file) {
				matching = append(matching, item)
			}
		}
	})
	if len(matching) > 0 {
		s.restore(matching)
	}
}

func (s *server) runCommand(name string, arguments []any) error {
	var argument any
	if len(arguments) > 0 {
		argument = arguments[0]
	}
	switch name {
	case commandScan:
		s.scanWorkspace()
	case commandApplyFix:
		return s.applyFix(argument)
	case commandApplyAllFixes:
		return s.applyAllFixes(argument)
	case commandDismiss:
		s.dismiss(argument)
	case commandShowDismissed:
		return s.showDismissed()
	case commandRestoreDismissed:
		s.restoreDismissed(argument, len(arguments) > 0)
	default:
		return errors.New("Unknown Loadwise command: " + name)
	}
	return nil
}
