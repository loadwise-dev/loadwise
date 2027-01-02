package editorserver

// The publication state of one server: the folders, their diagnostics, and what a file change means for them.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// folderState is one workspace folder: its scans, dismissals and the diagnostics last built from them.
type folderState struct {
	root, uri, name string
	session         *scanSession
	dismissals      *dismissals
	entries         []*publishedFinding
	problem         *configProblem

	folderSettings          settingsLayer
	awaitingInitialSettings bool

	built  []*cachedReport
	byFile map[string][]*publishedFinding
}

type cachedReport struct {
	report         *checkerReport
	entries        []*publishedFinding
	sources        map[string]bool
	relatedSources map[string]map[string]bool
}

type nestedStore struct {
	key    string
	folder *folderState
	store  *dismissals
}

type publication struct {
	text string
	sent bool
}

func (s *server) folderByKey(key string) *folderState {
	for _, folder := range s.folders {
		if fileKey(folder.root) == key {
			return folder
		}
	}
	return nil
}

type ownedStore struct {
	folder *folderState
	store  *dismissals
}

func (s *server) dismissalStores() []ownedStore {
	var stores []ownedStore
	for _, folder := range s.folders {
		stores = append(stores, ownedStore{folder, folder.dismissals})
	}
	for _, nested := range s.nested {
		stores = append(stores, ownedStore{nested.folder, nested.store})
	}
	return stores
}

func (s *server) nestedByKey(key string) *nestedStore {
	for _, nested := range s.nested {
		if nested.key == key {
			return nested
		}
	}
	return nil
}

func (s *server) dismissalStoreFor(filename string) *dismissals {
	key := fileKey(filepath.Dir(filepath.Dir(filename)))
	if folder := s.folderByKey(key); folder != nil {
		return folder.dismissals
	}
	if nested := s.nestedByKey(key); nested != nil {
		return nested.store
	}
	return nil
}

func (s *server) deepestFirst() []*folderState {
	sorted := slices.Clone(s.folders)
	slices.SortStableFunc(sorted, func(left, right *folderState) int { return jskit.Length(right.root) - jskit.Length(left.root) })
	return sorted
}

// foldersFor is every folder that contains the file, the deepest first.
func (s *server) foldersFor(filename string) []*folderState {
	return slices.DeleteFunc(s.deepestFirst(), func(folder *folderState) bool { return !insideOrEqual(folder.root, filename) })
}

func (s *server) folderFor(filename string) *folderState {
	var owner *folderState
	for _, folder := range s.folders {
		if owner != nil && len(owner.root) >= len(folder.root) {
			continue
		}
		if insideOrEqual(folder.root, filename) {
			owner = folder
		}
	}
	return owner
}

func (s *server) storesFor(directory string) []*dismissals {
	owners := s.foldersFor(directory)
	if len(owners) == 0 {
		return nil
	}
	outermost := owners[len(owners)-1]
	var stores []*dismissals
	for _, owner := range owners {
		stores = append(stores, owner.dismissals)
	}
	// A nested project may have saved a decision in another editor.
	for current := directory; inside(outermost.root, current); current = filepath.Dir(current) {
		key := fileKey(current)
		if s.folderByKey(key) != nil {
			continue
		}
		nested := s.nestedByKey(key)
		if nested == nil {
			folder := s.folderFor(current)
			if folder == nil {
				folder = outermost
			}
			nested = &nestedStore{key, folder, newDismissals(current, s.logError)}
			s.nested = append(s.nested, nested)
		}
		stores = append(stores, nested.store)
	}
	return stores
}

// A merged view must not change either folder's cached report. Removing the
// parent should also remove locations that only its scan contributed.
func poolCopy(entry *publishedFinding) *publishedFinding {
	view, review := *entry, *entry.pool
	view.pool = &review
	return &view
}

func mergePoolLinks(primary, peer *publishedFinding) *publishedFinding {
	var links []relatedInformation
	if existing := primary.diagnostic.RelatedInformation; existing != nil {
		links = *existing
	}
	result := primary
	add := func(at locationLink) {
		if at.URI != primary.uri || at.Range == primary.diagnostic.Range ||
			slices.ContainsFunc(links, func(link relatedInformation) bool { return link.Location == at }) {
			return
		}
		if result == primary {
			result = poolCopy(primary)
			links = slices.Clone(links)
			result.diagnostic.RelatedInformation = &links
		}
		links = append(links, relatedInformation{at, poolBoundaryLabel})
	}
	add(locationLink{peer.uri, peer.diagnostic.Range})
	if related := peer.diagnostic.RelatedInformation; related != nil {
		for _, link := range *related {
			add(link.Location)
		}
	}
	if result != primary {
		lines := append(slices.Clone(primary.pool.lines), peer.anchor.line)
		result.pool.lines = append(lines, peer.pool.lines...)
	}
	return result
}

type poolKey struct{ uri, source, key string }

func mergeDuplicatePool(visible []*publishedFinding, repairs map[poolKey]int, key poolKey, entry *publishedFinding) bool {
	index, found := repairs[key]
	if !found {
		return false
	}
	if index >= 0 && !entry.applied {
		visible[index] = mergePoolLinks(visible[index], entry)
	}
	return true
}

// visibleFindings keeps one of the findings a parent folder and a nested one both report, from the deepest folder. A
// folder with loadwise.enabled off also hides what an enclosing folder reports for its files.
func (s *server) visibleFindings(entries []*publishedFinding) []*publishedFinding {
	seen := map[string]bool{}
	type poolSite struct {
		uri, source string
		line        int
	}
	repairs := map[poolKey]int{}
	choices := map[poolSite][]int{}
	var visible []*publishedFinding
	for _, entry := range entries {
		var key poolKey
		if entry.pool != nil {
			key = poolKey{entry.uri, entry.diagnostic.Source, entry.pool.key}
			if mergeDuplicatePool(visible, repairs, key, entry) {
				continue
			}
			repairs[key] = -1
		} else {
			encoded, err := jsonMarshal([]any{entry.uri, entry.diagnostic.Source, entry.diagnostic.Code, entry.diagnostic.Range, entry.anchor.message})
			if err != nil || seen[string(encoded)] {
				continue
			}
			seen[string(encoded)] = true
		}
		if entry.applied {
			continue
		}
		owner := s.folderFor(entry.filename)
		if owner != nil && !s.settingsFor(owner).enabled {
			continue
		}
		if entry.pool != nil {
			repairs[key] = len(visible)
			site := poolSite{entry.uri, entry.diagnostic.Source, entry.anchor.fix.Changes[0].Line}
			choices[site] = append(choices[site], len(visible))
		}
		visible = append(visible, entry)
	}
	// A save can race two folder scans. Only compare conflicting reviews,
	// and only when we can identify the current saved version.
	hashes := map[string]string{}
	dropped := false
	for _, group := range choices {
		if len(group) < 2 {
			continue
		}
		key := ensurePoolDiskHash(visible, group, hashes)
		kept := filterStalePoolChoices(visible, group, hashes[key], key, func(uri, source, reviewKey string) bool {
			replacement, exists := repairs[poolKey{uri, source, reviewKey}]
			return exists && replacement >= 0
		})
		if len(kept) < len(group) {
			dropped = true
		}
		markAmbiguousPoolChoices(visible, kept)
	}
	if dropped {
		visible = slices.DeleteFunc(visible, func(entry *publishedFinding) bool { return entry == nil })
	}
	return visible
}

func ensurePoolDiskHash(visible []*publishedFinding, group []int, hashes map[string]string) string {
	filename := visible[group[0]].filename
	key := fileKey(filename)
	if _, known := hashes[key]; known {
		return key
	}
	firstHash := visible[group[0]].anchor.fix.SavedHashes[key]
	hasConflict := slices.ContainsFunc(group[1:], func(index int) bool {
		return visible[index].anchor.fix.SavedHashes[key] != firstHash
	})
	if !hasConflict {
		return key
	}
	// A folder scan can observe a save before the editor reports it.
	hashes[key] = ""
	if saved := readDiskDocument(filename, maxEditorDocumentBytes); saved != nil {
		hashes[key] = documentHash(saved)
	}
	return key
}

func filterStalePoolChoices(visible []*publishedFinding, group []int, diskHash, key string, hasReplacement func(uri, source, reviewKey string) bool) []int {
	kept := group[:0]
	for _, index := range group {
		entry := visible[index]
		fix := entry.anchor.fix
		if diskHash != "" && len(fix.SavedHashes) == 1 && fix.SavedHashes[key] != "" && fix.SavedHashes[key] != diskHash {
			// Only drop the old review if the same edit was actually proposed
			// on the saved snapshot. Keep the original action identities.
			updated := *fix
			updated.SavedHashes = map[string]string{key: diskHash}
			if hasReplacement(entry.uri, entry.diagnostic.Source, poolReviewKey(&updated)) {
				visible[index] = nil
				continue
			}
		}
		kept = append(kept, index)
	}
	return kept
}

func markAmbiguousPoolChoices(visible []*publishedFinding, kept []int) {
	if len(kept) <= 1 {
		return
	}
	for _, index := range kept {
		visible[index] = poolCopy(visible[index])
		visible[index].pool.showRoot = true
	}
}

func (s *server) entriesFor(uri string) []*publishedFinding {
	filename, ok := filenameOf(uri)
	if !ok {
		return nil
	}
	key := fileKey(filename)
	// Separate buffers can name the same file. Only the one that owns the diagnostics can use its edits.
	if len(s.openURIs[key]) > 0 && s.uriFor(filename) != uri {
		return nil
	}
	var entries []*publishedFinding
	for _, folder := range s.deepestFirst() {
		entries = append(entries, folder.byFile[key]...)
	}
	return s.visibleFindings(entries)
}

func (s *server) anyFolderScanning() bool {
	return slices.ContainsFunc(s.folders, func(folder *folderState) bool { return folder.session.isScanning() })
}

// flushPresentationRefresh sends the refreshes asked for while folders were still scanning, once, after the last one.
func (s *server) flushPresentationRefresh() {
	if !s.refreshPending || s.anyFolderScanning() {
		return
	}
	s.refreshPending = false
	ask := func(method, what string) {
		s.connection.request(method, nil, func(_ json.RawMessage, failure error) {
			if failure != nil {
				s.logError("Could not refresh " + what + ": " + failure.Error())
			}
		})
	}
	if s.capabilities.codeLensRefresh {
		ask("workspace/codeLens/refresh", "code lenses")
	}
	if s.capabilities.inlayHintRefresh {
		ask("workspace/inlayHint/refresh", "inlay hints")
	}
}

func (s *server) publishFile(uri string, diagnostics []diagnostic) {
	if diagnostics == nil {
		diagnostics = []diagnostic{}
	}
	encoded, err := jsonMarshal(diagnostics)
	if err != nil {
		s.logError("Could not publish diagnostics: " + err.Error())
		return
	}
	if previous, known := s.published[uri]; known {
		if previous.sent && previous.text == string(encoded) {
			return
		}
	} else {
		s.publishedOrder = append(s.publishedOrder, uri)
	}
	delivery := &publication{text: string(encoded), sent: true}
	s.published[uri] = delivery
	if err := s.connection.notify("textDocument/publishDiagnostics", map[string]any{"uri": uri, "diagnostics": diagnostics}); err != nil {
		delivery.sent = false
		action := "clear"
		if len(diagnostics) > 0 {
			action = "publish"
		}
		s.logError("Could not " + action + " diagnostics: " + err.Error())
		return
	}
	if len(diagnostics) == 0 {
		delete(s.published, uri)
		s.publishedOrder = slices.DeleteFunc(s.publishedOrder, func(known string) bool { return known == uri })
	}
}

// sendDiagnostics resends nothing unchanged; files whose findings are gone get an empty list.
func (s *server) sendDiagnostics() {
	var order []string
	next := map[string][]diagnostic{}
	add := func(uri string, made diagnostic) {
		if _, known := next[uri]; !known {
			order = append(order, uri)
		}
		next[uri] = append(next[uri], made)
	}
	var entries []*publishedFinding
	for _, folder := range s.deepestFirst() {
		entries = append(entries, folder.entries...)
	}
	for _, entry := range s.visibleFindings(entries) {
		add(entry.uri, entry.diagnostic)
	}
	for _, folder := range s.folders {
		if folder.problem == nil {
			continue
		}
		problem := folder.problem
		start := position{problem.line - 1, problem.column - 1}
		add(s.uriFor(problem.file), diagnostic{Range: textRange{start, position{start.Line, problem.column}}, Source: "loadwise",
			Severity: severityError, Message: problem.message})
	}
	for _, uri := range slices.Clone(s.publishedOrder) {
		if _, still := next[uri]; !still {
			s.publishFile(uri, nil)
		}
	}
	for _, uri := range order {
		s.publishFile(uri, next[uri])
	}
	s.refreshPending = true
	s.flushPresentationRefresh()
}

func sourceKey(root string, reported *finding) string {
	file, ok := reported.text("file")
	if !ok {
		file = "package.json"
	}
	full, _ := insideRoot(root, file, true)
	return fileKey(full)
}

// indexReport indexes the original report, including sites that become visible only when their file is opened.
func indexReport(root string, report *checkerReport) *cachedReport {
	cached := &cachedReport{report: report, sources: map[string]bool{}, relatedSources: map[string]map[string]bool{}}
	for _, reported := range report.findings {
		source := sourceKey(root, reported)
		cached.sources[source] = true
		related, _ := reported.raw["related"].([]any)
		for _, item := range related {
			object, _ := item.(map[string]any)
			file, ok := object["file"].(string)
			if !ok {
				continue
			}
			full, _ := insideRoot(root, file, true)
			key := fileKey(full)
			if cached.relatedSources[key] == nil {
				cached.relatedSources[key] = map[string]bool{}
			}
			cached.relatedSources[key][source] = true
		}
	}
	return cached
}

// filesAffectedBy: a related location can trigger a new publication for its source.
func filesAffectedBy(reports []*cachedReport, changed map[string]bool) map[string]bool {
	affected := map[string]bool{}
	for key := range changed {
		affected[key] = true
	}
	for _, cached := range reports {
		for key := range changed {
			for source := range cached.relatedSources[key] {
				affected[source] = true
			}
		}
	}
	return affected
}

// reportBuilder publishes one folder's reports, reading each file once for the whole rebuild.
func (s *server) reportBuilder(folder *folderState) func(source string, findings []*finding) []*publishedFinding {
	current := s.settingsFor(folder)
	byDirectory := map[string][]*dismissals{}
	read := map[string]*editorDocument{}
	cachedDocumentFor := func(filename string) *editorDocument {
		key := fileKey(filename)
		document, known := read[key]
		if !known {
			document = s.documentFor(filename, filename)
			read[key] = document
		}
		return document
	}
	saved := map[string]*editorDocument{}
	savedDocumentFor := func(filename string) *editorDocument {
		key := fileKey(filename)
		document, known := saved[key]
		if !known {
			document = s.readDisk(filename)
			saved[key] = document
		}
		return document
	}
	return func(source string, findings []*finding) []*publishedFinding {
		made := &publisher{root: folder.root, source: source, logError: s.logError,
			isDismissed: func(entry dismissalEntry) bool {
				directory := filepath.Dir(entry.file)
				stores, known := byDirectory[directory]
				if !known {
					stores = s.storesFor(directory)
					byDirectory[directory] = stores
				}
				return slices.ContainsFunc(stores, func(store *dismissals) bool { return store.has(entry) })
			},
			severityFor: func(filename string) string {
				if owner := s.folderFor(filename); owner != nil {
					return s.settingsFor(owner).severity
				}
				return current.severity
			},
			documentFor: cachedDocumentFor, savedDocumentFor: savedDocumentFor, uriFor: s.uriFor}
		rebuilt := made.build(findings)
		for _, entry := range rebuilt {
			if entry.anchor.fix != nil {
				entry.applied = findingFixIsApplied(s.fixer, entry, cachedDocumentFor(entry.filename))
			}
		}
		return rebuilt
	}
}

type rebuildScope struct {
	changedFile    string
	newReportsOnly bool
}

// rebuildEntries rebuilds every report, only the files a document change affects, or the reports that are new.
// Diagnostics follow open buffers only when rebuilt, so with new reports the open files' findings are rebuilt too.
func (s *server) rebuildEntries(folder *folderState, scope rebuildScope) bool {
	previous := map[*checkerReport]*cachedReport{}
	for _, cached := range folder.built {
		previous[cached.report] = cached
	}
	var next []*cachedReport
	for _, report := range folder.session.reportList {
		cached := previous[report]
		if cached == nil {
			cached = indexReport(folder.root, report)
		}
		next = append(next, cached)
	}
	var changedKeys map[string]bool
	if scope.changedFile != "" {
		changedKeys = map[string]bool{fileKey(scope.changedFile): true}
	} else if scope.newReportsOnly {
		changedKeys = map[string]bool{}
		for key := range s.openURIs {
			changedKeys[key] = true
		}
	}
	var affected map[string]bool
	if changedKeys != nil {
		affected = filesAffectedBy(next, changedKeys)
	}
	var build func(string, []*finding) []*publishedFinding
	changed := affected == nil || len(folder.built) != len(next)
	for index, cached := range next {
		var changedSources map[string]bool
		if previous[cached.report] != nil {
			changedSources = affected
		}
		if changedSources != nil {
			hit := false
			for source := range changedSources {
				hit = hit || cached.sources[source]
			}
			if !hit {
				continue
			}
		}
		findings := cached.report.findings
		if changedSources != nil {
			findings = slices.DeleteFunc(slices.Clone(findings), func(reported *finding) bool {
				return !changedSources[sourceKey(folder.root, reported)]
			})
		}
		if build == nil {
			build = s.reportBuilder(folder)
		}
		entries := build(cached.report.source, findings)
		if changedSources != nil {
			retained := slices.DeleteFunc(slices.Clone(cached.entries), func(entry *publishedFinding) bool {
				return changedSources[fileKey(entry.filename)]
			})
			entries = append(retained, entries...)
		}
		rebuilt := *cached
		rebuilt.entries = entries
		next[index] = &rebuilt
		changed = true
	}
	if !changed {
		return false
	}
	folder.built = next
	folder.entries, folder.byFile = nil, map[string][]*publishedFinding{}
	for _, cached := range next {
		for _, entry := range cached.entries {
			folder.entries = append(folder.entries, entry)
			key := fileKey(entry.filename)
			folder.byFile[key] = append(folder.byFile[key], entry)
		}
	}
	return true
}

// republish rebuilds only the reports a checker just sent.
func (s *server) republish(folder *folderState) {
	s.rebuildEntries(folder, rebuildScope{newReportsOnly: true})
	s.sendDiagnostics()
}

func (s *server) republishAll(reloadNestedStores bool) {
	// A settings change or a write through a live store needs no disk reads for other stores.
	if reloadNestedStores {
		s.nested = nil
	}
	for _, folder := range s.folders {
		s.rebuildEntries(folder, rebuildScope{})
	}
	s.sendDiagnostics()
}

func (s *server) republishDocument(filename string) {
	changed := false
	for _, folder := range s.foldersFor(filename) {
		if s.rebuildEntries(folder, rebuildScope{changedFile: filename}) {
			changed = true
		}
		// A config error can be the only diagnostic when the editor opens a different spelling of its URI.
		if folder.problem != nil && fileKey(folder.problem.file) == fileKey(filename) {
			changed = true
		}
	}
	if changed {
		s.sendDiagnostics()
	}
}

func (s *server) refreshAppliedFixes(filename string) {
	key := fileKey(filename)
	var candidates []*publishedFinding
	for _, folder := range s.foldersFor(filename) {
		for _, entry := range folder.byFile[key] {
			if entry.anchor.fix != nil {
				candidates = append(candidates, entry)
			}
		}
	}
	if len(candidates) == 0 {
		return
	}
	snapshot := s.documentFor(filename, filename)
	changed := false
	for _, entry := range candidates {
		applied := findingFixIsApplied(s.fixer, entry, snapshot)
		if applied == entry.applied {
			continue
		}
		entry.applied = applied
		changed = true
	}
	if changed {
		s.sendDiagnostics()
	}
}

// The protocol's file change types.
const (
	fileCreated = iota + 1
	fileChanged
	fileDeleted
)

type fileEvent struct {
	filename string
	kind     int
}

var tsFile = []string{".ts", ".tsx", ".js", ".jsx", ".mts", ".mjs", ".cts", ".cjs"}

func recordChange(options *scheduleOptions, event fileEvent, kind changeKind, saved *bool) {
	// A restored tree can replace the project configuration without a separate file event.
	options.restart = options.restart || kind == changeConfig || kind == changeDirectory && event.kind == fileCreated
	options.filesAddedOrRemoved = options.filesAddedOrRemoved || event.kind != fileChanged
	// A directory can bring in an entire tree. The incremental path only records individual files.
	if event.kind == fileDeleted || kind == changeDirectory {
		options.createdFiles, options.hasCreatedFiles = nil, false
	} else if event.kind == fileCreated && options.hasCreatedFiles {
		options.createdFiles = append(options.createdFiles, event.filename)
	}
	if saved != nil && kind == changeSource {
		options.savedSource = event.filename
	}
	lower := strings.ToLower(event.filename)
	options.sourceEditsOnly = options.sourceEditsOnly && (saved == nil || *saved) && event.kind == fileChanged && kind == changeSource &&
		slices.ContainsFunc(tsFile, func(suffix string) bool { return strings.HasSuffix(lower, suffix) })
}

// A directory move may be the only event for all the inputs below it.
func directoryChange(folder *folderState, event fileEvent) bool {
	if event.kind == fileCreated {
		return createdInputDirectory(folder.root, event.filename)
	}
	return event.kind == fileDeleted && (folder.session.hasInputDirectory(event.filename) ||
		slices.ContainsFunc(folder.entries, func(entry *publishedFinding) bool { return inside(event.filename, entry.filename) }))
}

const dismissalDebounce = 50 * time.Millisecond

func (s *server) cancelReload() {
	if s.reloadTimer != nil {
		s.reloadTimer.Stop()
	}
	s.reloadID++
	if s.stopReload != nil {
		s.stopReload()
		s.stopReload = nil
	}
}

// readStoredDismissals is the watcher's read; a test holds it back.
var readStoredDismissals = readDismissalFile

// reloadPending reads the changed dismissal files one at a time, off the loop.
func (s *server) reloadPending() {
	ctx, cancel := context.WithCancel(context.Background())
	s.stopReload = cancel
	stores := slices.Clone(s.pendingStores)
	go func() {
		for _, store := range stores {
			var generation int
			s.loop.do(func() { generation = store.generation })
			stored := readStoredDismissals(store.filename, store.root)
			if ctx.Err() != nil {
				return
			}
			s.loop.do(func() {
				// A local write or explicit reload supersedes a watcher read already in flight.
				if ctx.Err() == nil && generation == store.generation {
					store.apply(stored)
				}
			})
		}
		s.loop.post(func() {
			if ctx.Err() != nil {
				return
			}
			s.stopReload = nil
			s.pendingStores = nil
			s.republishAll(false)
		})
	}()
}

// flushDismissals: an explicit command must see earlier watcher events even during the debounce interval.
func (s *server) flushDismissals() {
	if len(s.pendingStores) == 0 {
		return
	}
	s.cancelReload()
	for _, store := range s.pendingStores {
		store.reload()
	}
	s.pendingStores = nil
	s.republishAll(false)
}

func (s *server) affectedFolders(filename, key string) []*folderState {
	affected := s.foldersFor(filename)
	for _, folder := range s.folders {
		if s.inherited[folder][key] != nil && !slices.Contains(affected, folder) {
			affected = append(affected, folder)
		}
	}
	return affected
}

// queueDismissalStore marks the store of a dismissals file for reload, and reports whether there is one.
func (s *server) queueDismissalStore(filename string) bool {
	store := s.dismissalStoreFor(filename)
	if store == nil {
		return false
	}
	if !slices.Contains(s.pendingStores, store) {
		s.pendingStores = append(s.pendingStores, store)
	}
	return true
}

// filesChanged schedules each folder a notification touches once. saved is set for a save: whether the file existed.
func (s *server) filesChanged(events []fileEvent, saved *bool) {
	var order []*folderState
	touched := map[*folderState]*scheduleOptions{}
	changedDismissals := false
	for _, event := range events {
		key := fileKey(event.filename)
		for _, folder := range s.affectedFolders(event.filename, key) {
			kind := changeConfig
			if s.inherited[folder][key] == nil {
				kind = classifyChange(folder.root, event.filename, s.settingsFor(folder).project, event.kind == fileDeleted)
			}
			if kind == changeIgnored && !directoryChange(folder, event) {
				continue
			}
			if kind == changeIgnored {
				kind = changeDirectory
			}
			if kind == changeDismissals {
				changedDismissals = s.queueDismissalStore(event.filename) || changedDismissals
				continue
			}
			options := touched[folder]
			if options == nil {
				options = &scheduleOptions{createdFiles: []string{}, hasCreatedFiles: true, sourceEditsOnly: true}
				touched[folder] = options
				order = append(order, folder)
			}
			recordChange(options, event, kind, saved)
		}
	}
	// A nested folder's dismissals also hide its files' findings from the parent folder.
	if changedDismissals {
		s.cancelReload()
		id := s.reloadID
		s.reloadTimer = time.AfterFunc(dismissalDebounce, func() {
			s.loop.post(func() {
				if id == s.reloadID {
					s.reloadPending()
				}
			})
		})
	}
	for _, folder := range order {
		folder.session.schedule(*touched[folder])
	}
}
