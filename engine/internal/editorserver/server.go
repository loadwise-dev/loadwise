package editorserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsonrpc"
)

// Usage is printed for --help and for unknown arguments.
const Usage = "Usage: loadwise lsp [--stdio]"

const recommendationsRequest = "loadwise/recommendations"

// Options are what the server is started with.
type Options struct {
	Input  io.Reader
	Output io.Writer
	// Engine is this program, which the scans run.
	Engine      string
	PackageRoot string
}

var parentFlag = regexp.MustCompile(`^--clientProcessId=(\d+)$`)
var digits = regexp.MustCompile(`^\d+$`)

// ParseArguments checks the transport flags editors pass and returns the parent process id, "" when none.
func ParseArguments(args []string) (parent string, err error) {
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--stdio" {
			continue
		}
		if match := parentFlag.FindStringSubmatch(argument); match != nil {
			parent = match[1]
			continue
		}
		if argument == "--clientProcessId" && index+1 < len(args) && digits.MatchString(args[index+1]) {
			parent = args[index+1]
			index++
			continue
		}
		return "", errors.New(Usage)
	}
	return parent, nil
}

type clientCapabilities struct {
	configuration, workspaceFolders, watchRegistration, relativePatterns, configurationRegistration bool
	documentChanges, createFiles, codeLensRefresh, inlayHintRefresh, inlineCompletion, progress     bool
	failureHandling                                                                                 string
}

func member(value any, names ...string) any {
	for _, name := range names {
		object, _ := value.(map[string]any)
		value = object[name]
	}
	return value
}

func capabilitiesFrom(value any) clientCapabilities {
	flag := func(names ...string) bool { return member(value, names...) == true }
	operations, _ := member(value, "workspace", "workspaceEdit", "resourceOperations").([]any)
	handling, _ := member(value, "workspace", "workspaceEdit", "failureHandling").(string)
	return clientCapabilities{
		configuration:             flag("workspace", "configuration"),
		workspaceFolders:          flag("workspace", "workspaceFolders"),
		watchRegistration:         flag("workspace", "didChangeWatchedFiles", "dynamicRegistration"),
		relativePatterns:          flag("workspace", "didChangeWatchedFiles", "relativePatternSupport"),
		configurationRegistration: flag("workspace", "didChangeConfiguration", "dynamicRegistration"),
		documentChanges:           flag("workspace", "workspaceEdit", "documentChanges"),
		createFiles:               slices.Contains(operations, any("create")),
		codeLensRefresh:           flag("workspace", "codeLens", "refreshSupport"),
		inlayHintRefresh:          flag("workspace", "inlayHint", "refreshSupport"),
		inlineCompletion:          member(value, "textDocument", "inlineCompletion") != nil,
		progress:                  flag("window", "workDoneProgress"),
		failureHandling:           handling,
	}
}

type openDocument struct {
	uri, languageID, text string
	version               int
	// An external change can precede the editor's reload, which sends no save.
	diskChanged bool
	reloadText  *string
	// snapshot is the last editorDocument made of it.
	snapshot *editorDocument
}

type settingsRequest struct {
	done     chan struct{}
	complete func()
}

func (r *settingsRequest) resolve() {
	close(r.done)
	r.complete()
}

type server struct {
	options    Options
	loop       *loop
	connection *connection
	fixer      textFixer
	defaultCli string
	version    string

	documents         map[string]*openDocument
	openURIs          map[string][]string
	savedVersions     map[string]int
	pendingDiskChecks map[string]int
	existingOnOpen    map[string]chan bool

	configurationVersion int
	previousScanSettings map[*folderState]string
	folders              []*folderState
	retiring             []<-chan struct{}
	settingsRequests     map[*folderState]*settingsRequest
	inherited            map[*folderState]map[string]*struct{ _ byte }
	watches              projectWatches

	capabilities      clientCapabilities
	clientShowsOutput bool
	notified          map[string]bool
	gapNotified       map[string]bool
	initialSettings   settingsLayer
	pushedSettings    settingsLayer
	initialFolders    []workspaceFolder
	clientName        string

	progressToken      string
	progressStarting   bool
	disposed           bool
	initializeReceived bool
	shutdownReceived   bool
	exitCode           int

	nested         []*nestedStore
	published      map[string]*publication
	publishedOrder []string
	refreshPending bool

	pendingStores []*dismissals
	reloadTimer   *time.Timer
	reloadID      int
	stopReload    context.CancelFunc
	writing       sync.Mutex
	oversized     map[string]bool
}

type workspaceFolder struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

func newServer(options Options) *server {
	s := &server{options: options, loop: newLoop(), fixer: editFixer{},
		defaultCli: filepath.Join(options.PackageRoot, "dist", "bin", "loadwise.js"),
		documents:  map[string]*openDocument{}, openURIs: map[string][]string{}, savedVersions: map[string]int{},
		pendingDiskChecks: map[string]int{}, existingOnOpen: map[string]chan bool{},
		previousScanSettings: map[*folderState]string{}, settingsRequests: map[*folderState]*settingsRequest{},
		inherited: map[*folderState]map[string]*struct{ _ byte }{}, notified: map[string]bool{}, gapNotified: map[string]bool{},
		initialSettings: settingsLayer{}, pushedSettings: settingsLayer{},
		published: map[string]*publication{}, oversized: map[string]bool{}, exitCode: 1}
	s.connection = newConnection(options.Output)
	s.watches = projectWatches{connection: s.connection, logError: s.logError}
	if manifest, err := observed.ReadFile(filepath.Join(options.PackageRoot, "package.json")); err == nil {
		var parsed struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(manifest, &parsed) == nil {
			s.version = parsed.Version
		}
	}
	return s
}

// Run serves until the client says exit or goes away, and returns the exit code.
func Run(options Options, parent string) int {
	// The server runs no scan jobs itself, and its reads of a repository may run Git at any time. A read can outlive
	// the server's loop, so Git stays on until the process ends.
	scanservice.EnableGit()
	s := newServer(options)
	defer s.stopOnSignal()()
	go func() {
		reader := jsonrpc.NewReader(options.Input)
		for {
			data, err := reader.Read()
			if err != nil {
				break
			}
			var incoming message
			if err := json.Unmarshal(data, &incoming); err != nil {
				continue
			}
			s.loop.post(func() { s.handle(incoming) })
		}
		// The editor went away; the checkers must not outlive the server.
		s.loop.post(func() { s.close() })
	}()
	s.watchParent(parent)
	s.loop.run()
	return s.exitCode
}

// stopSignals end the server. On Windows, Ctrl+C arrives as SIGINT and a closed console as SIGTERM.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// signalStopLimit is longer than ending a checker takes on any system.
const signalStopLimit = 15 * time.Second

// stopOnSignal closes the server on a stop signal, until release. A checker has a process group of its own, so the
// signal does not reach it.
func (s *server) stopOnSignal() (release func()) {
	received := make(chan os.Signal, 1)
	for _, stop := range stopSignals {
		// Notify would undo nohup.
		if !signal.Ignored(stop) {
			signal.Notify(received, stop)
		}
	}
	// Without this, a write to an editor that is gone ends the server before it ends the checkers.
	brokenPipe := make(chan os.Signal, 1)
	signal.Notify(brokenPipe, syscall.SIGPIPE)
	released := make(chan struct{})
	go func() {
		select {
		case <-received:
		case <-released:
			return
		}
		s.loop.post(s.close)
		select {
		case <-time.After(signalStopLimit):
			// The loop hangs, for example on an editor that stopped reading.
			os.Exit(1)
		case <-released:
		}
	}()
	return func() {
		signal.Stop(received)
		signal.Stop(brokenPipe)
		close(released)
	}
}

// watchParent ends the server when the editor's process is gone, as the protocol asks.
func (s *server) watchParent(parent string) {
	if parent == "" {
		return
	}
	go func() {
		for range time.Tick(3 * time.Second) {
			if !processAlive(parent) {
				s.loop.post(s.close)
				return
			}
		}
	}()
}

// close ends the scans and then the loop.
func (s *server) close() {
	if s.shutdownReceived {
		s.exitCode = 0
	}
	s.watches.stopped, s.watches.closed = true, true
	s.disposeAll(func() { s.loop.stop() })
}

func (s *server) logError(text string) { s.logMessage(messageError, text) }
func (s *server) logInfo(text string)  { s.logMessage(messageInformation, text) }

func (s *server) logMessage(kind int, text string) {
	// A client that is gone cannot be told.
	_ = s.connection.notify("window/logMessage", map[string]any{"type": kind, "message": text})
}

func (s *server) settingsFor(folder *folderState) settings {
	return mergedSettings(s.initialSettings, s.pushedSettings, folder.folderSettings)
}

// readDisk is the saved text of a file, nil when it cannot be read. VS Code keeps the UTF-8 signature outside its
// text model and offsets.
func (s *server) readDisk(filename string) *editorDocument {
	text, ok, tooLarge, err := readBoundedText(filename, maxEditorDocumentBytes)
	if tooLarge && !s.oversized[fileKey(filename)] {
		s.oversized[fileKey(filename)] = true
		s.logInfo("Loadwise did not check " + filename + " because it is larger than 4 MB.")
	}
	// A file deleted since the scan has no text; its findings disappear on the next scan.
	if err != nil || !ok {
		return nil
	}
	return newDocument(filename, strings.TrimPrefix(text, byteOrderMark), "", nil, false)
}

func readDiskDocument(filename string, maximumBytes int) *editorDocument {
	text, ok, _, err := readBoundedText(filename, maximumBytes)
	if err != nil || !ok {
		return nil
	}
	return newDocument(filename, strings.TrimPrefix(text, byteOrderMark), "", nil, false)
}

func (s *server) openFor(filename string) *openDocument {
	uris := s.openURIs[fileKey(filename)]
	if len(uris) == 0 {
		return nil
	}
	return s.documents[uris[len(uris)-1]]
}

func (s *server) savedForOpenBuffer(filename, diskFile string) *editorDocument {
	owner := s.folderFor(filename)
	if owner == nil || !isRealPathInside(owner.root, filename) {
		return nil
	}
	return s.readDisk(diskFile)
}

func (s *server) recheckOpenBuffers(key string) {
	for _, uri := range s.openURIs[key] {
		open := s.documents[uri]
		open.diskChanged = true
		open.reloadText = nil
		s.pendingDiskChecks[uri] = open.version
	}
}

func (s *server) documentFor(filename, diskFile string) *editorDocument {
	open := s.openFor(filename)
	if open == nil {
		return s.readDisk(diskFile)
	}
	previous := open.snapshot
	initial, pending := s.pendingDiskChecks[open.uri]
	if pending {
		delete(s.pendingDiskChecks, open.uri)
	}
	if pending && (initial == open.version || open.diskChanged) {
		saved := s.savedForOpenBuffer(filename, diskFile)
		if saved != nil && saved.text == strings.TrimPrefix(open.text, byteOrderMark) {
			s.savedVersions[open.uri] = open.version
		} else {
			delete(s.savedVersions, open.uri)
			if open.diskChanged && saved != nil {
				// Keep just the text so unrelated keystrokes need no filesystem reads.
				text := saved.text
				open.reloadText = &text
			}
		}
		open.diskChanged = false
	}
	savedVersion, known := s.savedVersions[open.uri]
	dirty := !known || savedVersion != open.version
	if previous != nil && *previous.version == open.version && previous.isDirty == dirty {
		return previous
	}
	version := open.version
	open.snapshot = newDocument(filename, open.text, open.languageID, &version, dirty)
	return open.snapshot
}

func (s *server) uriFor(filename string) string {
	if uris := s.openURIs[fileKey(filename)]; len(uris) > 0 {
		return uris[len(uris)-1]
	}
	return fileURI(filename)
}

func (s *server) snapshotText(filename string, maximumBytes int, diskFile string) (string, bool) {
	if open := s.openFor(filename); open != nil {
		return open.text, len(open.text) <= maximumBytes
	}
	text, ok, _, err := readBoundedText(diskFile, maximumBytes)
	return text, ok && err == nil
}

func (s *server) fixWorkspace() *fixWorkspace {
	return &fixWorkspace{
		fixer: s.fixer,
		rootFor: func(filename string) string {
			if folder := s.folderFor(filename); folder != nil {
				return folder.root
			}
			return ""
		},
		documentFor:             s.documentFor,
		snapshotText:            s.snapshotText,
		uriFor:                  s.uriFor,
		supportsDocumentChanges: s.capabilities.documentChanges,
		failureHandling:         s.capabilities.failureHandling,
		canCreateFiles:          s.capabilities.documentChanges && s.capabilities.createFiles,
	}
}

func (s *server) updateProgress() {
	if s.disposed {
		return
	}
	s.flushPresentationRefresh()
	scanning := s.anyFolderScanning()
	if !scanning && s.progressToken != "" {
		s.endProgress()
	}
	if !scanning || s.progressToken != "" || s.progressStarting || !s.capabilities.progress {
		return
	}
	s.progressStarting = true
	token := newUUID()
	s.connection.request("window/workDoneProgress/create", map[string]any{"token": token}, func(_ json.RawMessage, failure error) {
		s.progressStarting = false
		if failure != nil || s.disposed || !s.anyFolderScanning() {
			return
		}
		s.progressToken = token
		_ = s.connection.notify("$/progress", map[string]any{"token": token,
			"value": map[string]any{"kind": "begin", "title": "Loadwise", "message": "Scanning"}})
		s.updateProgress()
	})
}

func (s *server) endProgress() {
	if s.progressToken == "" {
		return
	}
	_ = s.connection.notify("$/progress", map[string]any{"token": s.progressToken, "value": map[string]any{"kind": "end"}})
	s.progressToken = ""
}

// Removing or superseding a request must also release any configuration change waiting for it.
func (s *server) pullSettings(folder *folderState, done func()) {
	if !s.capabilities.configuration {
		done()
		return
	}
	previous := s.settingsRequests[folder]
	pending := &settingsRequest{done: make(chan struct{}), complete: done}
	s.settingsRequests[folder] = pending
	if previous != nil {
		previous.resolve()
	}
	s.connection.request("workspace/configuration", map[string]any{"items": []any{map[string]any{"scopeUri": folder.uri, "section": "loadwise"}}},
		func(result json.RawMessage, failure error) {
			if s.settingsRequests[folder] != pending {
				return
			}
			delete(s.settingsRequests, folder)
			var answers []any
			if failure == nil {
				failure = json.Unmarshal(result, &answers)
			}
			if failure != nil {
				s.logError("Could not read the loadwise settings: " + failure.Error())
			} else if len(answers) > 0 {
				folder.folderSettings = settingsFrom(answers[0])
			}
			pending.resolve()
		})
}

// scanWorkspace runs on a command's goroutine. Scans stay serial, but only wait for settings after serving every ready
// folder.
func (s *server) scanWorkspace() {
	var remaining []*folderState
	s.loop.do(func() {
		remaining = slices.Clone(s.folders)
		for _, folder := range remaining {
			folder.dismissals.reload()
		}
		s.republishAll(true)
	})
	for len(remaining) > 0 {
		for _, folder := range slices.Clone(remaining) {
			var scanned <-chan bool
			open := false
			ready := func() bool { return s.settingsRequests[folder] == nil }
			s.loop.do(func() {
				open = slices.Contains(s.folders, folder)
				if open && ready() {
					scanned = folder.session.scanNow(ready)
				}
			})
			if !open || scanned != nil && <-scanned {
				remaining = slices.DeleteFunc(remaining, func(other *folderState) bool { return other == folder })
			}
		}
		if len(remaining) == 0 {
			return
		}
		var waiting []*settingsRequest
		s.loop.do(func() {
			for _, folder := range remaining {
				if pending := s.settingsRequests[folder]; pending != nil {
					waiting = append(waiting, pending)
				}
			}
		})
		if len(waiting) == 0 {
			continue
		}
		first := make(chan struct{}, len(waiting))
		for _, pending := range waiting {
			go func() {
				<-pending.done
				first <- struct{}{}
			}()
		}
		<-first
	}
}

var globCharacters = regexp.MustCompile(`[?*\[\]{}]`)

func escapeGlob(filename string) string {
	return globCharacters.ReplaceAllString(toPosix(filename), "[$0]")
}

func (s *server) updateProjectWatch(folder *folderState) {
	if !s.capabilities.watchRegistration || !slices.Contains(s.folders, folder) {
		return
	}
	project := explicitProject(folder.root, s.settingsFor(folder).project)
	var pattern any
	if project != "" {
		escaped := escapeGlob(project)
		pattern = "**/" + escaped
		if s.capabilities.relativePatterns {
			pattern = map[string]any{"baseUri": folder.uri, "pattern": escaped}
		}
	}
	s.watches.update(folder, project, pattern, func() { folder.session.schedule(scheduleOptions{restart: true}) })
}

func (s *server) updateInheritedPolicyWatches(folder *folderState, filenames []string) {
	if !slices.Contains(s.folders, folder) && len(filenames) > 0 {
		return
	}
	var keys []string
	next := map[string]string{}
	for _, filename := range filenames {
		key := fileKey(filename)
		if _, known := next[key]; !known {
			keys = append(keys, key)
		}
		next[key] = filename
	}
	owners := s.inherited[folder]
	if owners == nil {
		owners = map[string]*struct{ _ byte }{}
	}
	for key, owner := range owners {
		if _, kept := next[key]; !kept {
			s.watches.remove(owner)
			delete(owners, key)
		}
	}
	for _, key := range keys {
		if owners[key] != nil {
			continue
		}
		filename := next[key]
		owner := &struct{ _ byte }{}
		owners[key] = owner
		if !s.capabilities.watchRegistration {
			continue
		}
		var pattern any = escapeGlob(filename)
		if s.capabilities.relativePatterns {
			pattern = map[string]any{"baseUri": fileURI(filepath.Dir(filename)), "pattern": escapeGlob(filepath.Base(filename))}
		}
		s.watches.update(owner, filename, pattern, func() { folder.session.schedule(scheduleOptions{restart: true}) })
	}
	if len(owners) > 0 {
		s.inherited[folder] = owners
	} else {
		delete(s.inherited, folder)
	}
}

func (s *server) addFolder(added workspaceFolder) {
	root, ok := filenameOf(added.URI)
	if !ok || s.folderByKey(fileKey(root)) != nil || s.disposed {
		return
	}
	folder := &folderState{root: root, uri: added.URI, name: added.Name, folderSettings: settingsLayer{},
		byFile: map[string][]*publishedFinding{}}
	folder.dismissals = newDismissals(root, s.logError)
	folder.session = newScanSession(s.loop, sessionOptions{
		root: root, name: added.Name, defaultCli: s.defaultCli, engine: s.options.Engine,
		settings: func() settings { return s.settingsFor(folder) },
		log:      s.logInfo,
		logError: s.logError,
		onFailure: func(coverageGap string, problem *configProblem) {
			if problem != nil {
				folder.problem = problem
				s.republish(folder)
				coverageGap = problem.message
			}
			s.notifyScanFailure(folder, coverageGap)
		},
		onSuccess: func() { s.resetNotice(root) },
		onConfigAccepted: func() {
			if folder.problem == nil {
				return
			}
			folder.problem = nil
			s.republish(folder)
		},
		onPolicyFiles: func(filenames []string) { s.updateInheritedPolicyWatches(folder, filenames) },
		onReports:     func() { s.republish(folder) },
		onStatus:      s.updateProgress,
	})
	// Open buffers can outlive a removed workspace and miss disk changes while it was unwatched.
	for key := range s.openURIs {
		if insideOrEqual(root, key) && s.folderFor(key) == nil {
			s.recheckOpenBuffers(key)
		}
	}
	s.folders = append(s.folders, folder)
	folder.awaitingInitialSettings = true
	s.pullSettings(folder, func() { s.startFolderWhenReady(folder) })
}

// A settings change can supersede the initial request. Only the latest reply starts the folder.
func (s *server) startFolderWhenReady(folder *folderState) {
	if !folder.awaitingInitialSettings || s.settingsRequests[folder] != nil || !slices.Contains(s.folders, folder) {
		return
	}
	folder.awaitingInitialSettings = false
	s.updateProjectWatch(folder)
	// A nested folder takes over settings for its files. Ancestor dismissals still apply.
	s.republishAll(true)
	folder.session.schedule(scheduleOptions{})
}

func (s *server) removeFolder(removed workspaceFolder) {
	root, ok := filenameOf(removed.URI)
	if !ok {
		return
	}
	folder := s.folderByKey(fileKey(root))
	if folder == nil {
		return
	}
	if scan := folder.session.dispose(); scan != nil {
		s.retiring = append(s.retiring, scan)
	}
	s.watches.remove(folder)
	s.updateInheritedPolicyWatches(folder, nil)
	s.folders = slices.DeleteFunc(s.folders, func(other *folderState) bool { return other == folder })
	if pending := s.settingsRequests[folder]; pending != nil {
		delete(s.settingsRequests, folder)
		pending.resolve()
	}
	delete(s.previousScanSettings, folder)
	// The enclosing folders own its files again. Nested dismissal files still apply.
	s.republishAll(true)
	s.updateProgress()
}

// disposeAll ends every scan; done runs on the loop once the cancelled checkers are reaped.
func (s *server) disposeAll(done func()) {
	s.cancelReload()
	s.disposed = true
	s.endProgress()
	scans := slices.Clone(s.retiring)
	for _, folder := range s.folders {
		if scan := folder.session.dispose(); scan != nil {
			scans = append(scans, scan)
		}
	}
	// A later call has to wait for these scans too.
	s.folders, s.retiring = nil, scans
	clear(s.inherited)
	clear(s.previousScanSettings)
	for _, pending := range s.settingsRequests {
		pending.resolve()
	}
	clear(s.settingsRequests)
	go func() {
		for _, scan := range scans {
			<-scan
		}
		s.loop.post(done)
	}()
}

// checkExistingFile: only the first save needs this, so it runs off the loop during tab restoration.
func (s *server) checkExistingFile(filename string, owner *folderState) chan bool {
	answer := make(chan bool, 1)
	go func() {
		// New or unreadable files are not known to be in the previous scan.
		root, rootErr := observed.Realpath(owner.root)
		target, err := observed.Realpath(filename)
		existing := false
		if rootErr == nil && err == nil {
			s.loop.do(func() { existing = s.folderFor(filename) == owner && insideOrEqual(root, target) })
		}
		answer <- existing
	}()
	return answer
}

// documentOpened: editors can restore unsaved buffers, so the initial version is checked against disk when a finding
// needs it.
func (s *server) documentOpened(document *openDocument) {
	filename, ok := filenameOf(document.uri)
	if !ok {
		return
	}
	key := fileKey(filename)
	aliases := slices.DeleteFunc(s.openURIs[key], func(uri string) bool { return uri == document.uri })
	s.openURIs[key] = append(aliases, document.uri)
	s.pendingDiskChecks[document.uri] = document.version
	delete(s.existingOnOpen, document.uri)
	delete(s.savedVersions, document.uri)
	s.republishDocument(filename)
	if owner := s.folderFor(filename); owner != nil {
		if _, saved := s.savedVersions[document.uri]; !saved {
			s.existingOnOpen[document.uri] = s.checkExistingFile(filename, owner)
		}
	}
}

func (s *server) documentClosed(uri string) {
	filename, ok := filenameOf(uri)
	if !ok {
		return
	}
	key := fileKey(filename)
	aliases := s.openURIs[key]
	wasLast := len(aliases) > 0 && aliases[len(aliases)-1] == uri
	remaining := slices.DeleteFunc(slices.Clone(aliases), func(open string) bool { return open == uri })
	if len(remaining) > 0 {
		s.openURIs[key] = remaining
	} else {
		delete(s.openURIs, key)
	}
	delete(s.pendingDiskChecks, uri)
	delete(s.existingOnOpen, uri)
	delete(s.savedVersions, uri)
	if wasLast {
		s.republishDocument(filename)
	}
}

func (s *server) contentChanged(uri string) {
	filename, ok := filenameOf(uri)
	if !ok {
		return
	}
	if uris := s.openURIs[fileKey(filename)]; len(uris) == 0 || uris[len(uris)-1] != uri {
		return
	}
	open := s.documents[uri]
	if open.reloadText != nil && strings.TrimPrefix(open.text, byteOrderMark) == *open.reloadText {
		open.reloadText = nil
		s.savedVersions[uri] = open.version
		// The previous buffer may have hidden every finding, including ones with no fix.
		s.republishDocument(filename)
		return
	}
	s.refreshAppliedFixes(filename)
}

func (s *server) documentSaved(document *openDocument) {
	filename, ok := filenameOf(document.uri)
	if !ok {
		return
	}
	// Another alias of the file may hold different text, so its saved record no longer matches disk.
	for _, alias := range s.openURIs[fileKey(filename)] {
		if alias != document.uri {
			delete(s.pendingDiskChecks, alias)
			delete(s.savedVersions, alias)
			s.documents[alias].diskChanged = false
			s.documents[alias].reloadText = nil
		}
	}
	existing := s.existingOnOpen[document.uri]
	delete(s.existingOnOpen, document.uri)
	_, previouslySaved := s.savedVersions[document.uri]
	delete(s.pendingDiskChecks, document.uri)
	s.savedVersions[document.uri] = document.version
	document.diskChanged = false
	document.reloadText = nil
	changed := func(known bool) {
		if !s.disposed {
			s.filesChanged([]fileEvent{{filename, fileChanged}}, &known)
		}
	}
	if previouslySaved || existing == nil {
		changed(previouslySaved)
		return
	}
	go func() {
		known := <-existing
		s.loop.post(func() { changed(known) })
	}()
}

type contentChange struct {
	Range *textRange `json:"range"`
	Text  string     `json:"text"`
}

// offsetOf is the byte offset of a position, clamped to its line and to the text.
func offsetOf(text string, at position) int {
	start, line := 0, 0
	for line < at.Line {
		next := strings.IndexAny(text[start:], "\r\n")
		if next < 0 {
			return len(text)
		}
		start += next
		if text[start] == '\r' && start+1 < len(text) && text[start+1] == '\n' {
			start++
		}
		start++
		line++
	}
	if at.Line < 0 {
		return 0
	}
	end := strings.IndexAny(text[start:], "\r\n")
	if end < 0 {
		end = len(text) - start
	}
	return start + byteAt(text[start:start+end], max(0, at.Character))
}

func applyContentChange(text string, made contentChange) string {
	if made.Range == nil {
		return made.Text
	}
	from, to := offsetOf(text, made.Range.Start), offsetOf(text, made.Range.End)
	if from > to {
		from, to = to, from
	}
	return text[:from] + made.Text + text[to:]
}

func (s *server) serverCapabilities() map[string]any {
	capabilities := map[string]any{
		"textDocumentSync":       map[string]any{"openClose": true, "change": 2, "save": map[string]any{"includeText": false}},
		"hoverProvider":          true,
		"codeActionProvider":     map[string]any{"codeActionKinds": []string{quickFixKind, fixAllKind}},
		"codeLensProvider":       map[string]any{"resolveProvider": false},
		"inlayHintProvider":      true,
		"executeCommandProvider": map[string]any{"commands": serverCommands},
		"workspace":              map[string]any{"workspaceFolders": map[string]any{"supported": true, "changeNotifications": true}},
	}
	if s.capabilities.inlineCompletion {
		capabilities["inlineCompletionProvider"] = true
	} else {
		capabilities["completionProvider"] = map[string]any{}
	}
	return capabilities
}

func (s *server) initialize(params json.RawMessage) (any, error) {
	var request struct {
		RootPath         string             `json:"rootPath"`
		RootURI          string             `json:"rootUri"`
		Capabilities     any                `json:"capabilities"`
		Options          any                `json:"initializationOptions"`
		WorkspaceFolders *[]workspaceFolder `json:"workspaceFolders"`
		ProcessID        *int               `json:"processId"`
		ClientInfo       struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, err
	}
	s.capabilities = capabilitiesFrom(request.Capabilities)
	s.initialSettings = settingsFrom(request.Options)
	s.clientShowsOutput = member(request.Options, "showOutput") == true
	s.clientName = request.ClientInfo.Name
	rootURI := request.RootURI
	if rootURI == "" && request.RootPath != "" && filepath.IsAbs(request.RootPath) {
		rootURI = fileURI(request.RootPath)
	}
	if request.WorkspaceFolders != nil {
		s.initialFolders = *request.WorkspaceFolders
	} else if filename, ok := filenameOf(rootURI); ok {
		s.initialFolders = []workspaceFolder{{rootURI, filepath.Base(filename)}}
	}
	if request.ProcessID != nil && *request.ProcessID > 0 {
		s.watchParent(jsonNumber(*request.ProcessID))
	}
	s.initializeReceived = true
	return map[string]any{"capabilities": s.serverCapabilities(),
		"serverInfo": map[string]any{"name": "loadwise", "version": s.version}}, nil
}

func (s *server) register(id, method string, options any, what string) {
	s.connection.request("client/registerCapability",
		map[string]any{"registrations": []any{map[string]any{"id": id, "method": method, "registerOptions": options}}},
		func(_ json.RawMessage, failure error) {
			if failure != nil {
				s.logError("Could not " + what + ": " + failure.Error())
			}
		})
}

func (s *server) initialized() {
	// A client that advertises dynamic registration can still refuse it; the folders are scanned either way.
	if s.capabilities.watchRegistration {
		const watchCreate, watchChange, watchDelete = 1, 2, 4
		watchers := []any{}
		for _, pattern := range watchPatternsFor(s.clientName) {
			watchers = append(watchers, map[string]any{"globPattern": pattern, "kind": watchChange})
		}
		// Moving a directory between folders can produce just one delete and one create.
		watchers = append(watchers, map[string]any{"globPattern": "**/*", "kind": watchCreate | watchDelete})
		s.register(newUUID(), watchMethod, map[string]any{"watchers": watchers}, "watch files")
	}
	if s.capabilities.configurationRegistration {
		s.register(newUUID(), "workspace/didChangeConfiguration", map[string]any{"section": "loadwise"}, "watch the loadwise settings")
	}
	for _, folder := range s.initialFolders {
		s.addFolder(folder)
	}
}

func (s *server) configurationChanged(pushed any) {
	s.configurationVersion++
	version := s.configurationVersion
	// Changes can overlap while the client resolves folder settings. Compare with the last applied configuration.
	for _, folder := range s.folders {
		if _, known := s.previousScanSettings[folder]; !known && !folder.awaitingInitialSettings {
			s.previousScanSettings[folder] = s.settingsFor(folder).scanKey()
		}
	}
	if pushed != nil {
		s.pushedSettings = settingsFrom(pushed)
	}
	finish := func() {
		if s.disposed || version != s.configurationVersion {
			return
		}
		s.republishAll(false)
		for _, folder := range s.folders {
			s.updateProjectWatch(folder)
			// A folder added while the settings were read scans on its own.
			if previous, known := s.previousScanSettings[folder]; known && previous != s.settingsFor(folder).scanKey() {
				folder.session.schedule(scheduleOptions{restart: true})
			}
		}
		clear(s.previousScanSettings)
	}
	waiting := len(s.folders)
	if waiting == 0 {
		finish()
		return
	}
	for _, folder := range slices.Clone(s.folders) {
		s.pullSettings(folder, func() {
			s.startFolderWhenReady(folder)
			if waiting--; waiting == 0 {
				finish()
			}
		})
	}
}

type positionParams struct {
	TextDocument struct {
		URI string `json:"uri"`
	} `json:"textDocument"`
	Position position  `json:"position"`
	Range    textRange `json:"range"`
	Context  struct {
		Selected any `json:"selectedCompletionInfo"`
	} `json:"context"`
}

// flagged is a document's findings with the folder and text that describe them.
func (s *server) flagged(uri string) ([]*publishedFinding, *folderState, *editorDocument) {
	findings := s.entriesFor(uri)
	if len(findings) == 0 {
		return nil, nil, nil
	}
	folder := s.folderFor(findings[0].filename)
	if folder == nil {
		return nil, nil, nil
	}
	return findings, folder, s.documentFor(findings[0].filename, findings[0].filename)
}

func (s *server) completionFix(params *positionParams) *inlineFix {
	open := s.documents[params.TextDocument.URI]
	if open == nil {
		return nil
	}
	saved, isSaved := s.savedVersions[open.uri]
	pending, isPending := s.pendingDiskChecks[open.uri]
	if !open.diskChanged && !(isSaved && saved == open.version) && !(isPending && pending == open.version) {
		return nil
	}
	findings := s.entriesFor(params.TextDocument.URI)
	if len(findings) == 0 {
		return nil
	}
	folder := s.folderFor(findings[0].filename)
	if folder == nil || !s.settingsFor(folder).inlineRecommendations {
		return nil
	}
	document := s.documentFor(findings[0].filename, findings[0].filename)
	if document == nil {
		return nil
	}
	return inlineFixAt(document, findings, params.Position)
}

func (s *server) request(method string, raw json.RawMessage) (any, *responseError) {
	params := &positionParams{}
	invalid := func(err error) *responseError {
		return &responseError{internalError, "Request " + method + " failed with message: " + err.Error()}
	}
	decode := func(into any) *responseError {
		if err := json.Unmarshal(raw, into); err != nil {
			return invalid(err)
		}
		return nil
	}
	switch method {
	case "initialize":
		result, err := s.initialize(raw)
		if err != nil {
			return nil, invalid(err)
		}
		return result, nil
	case "textDocument/hover":
		if failure := decode(params); failure != nil {
			return nil, failure
		}
		findings := s.entriesFor(params.TextDocument.URI)
		filename, ok := filenameOf(params.TextDocument.URI)
		if len(findings) == 0 || !ok {
			return nil, nil
		}
		document := s.documentFor(filename, filename)
		if document == nil {
			return nil, nil
		}
		folder := s.folderFor(document.filename)
		if folder == nil {
			return nil, nil
		}
		text, around, found := hoverFor(document, findings, params.Position, folder.root)
		if !found {
			return nil, nil
		}
		return map[string]any{"contents": markup{"markdown", text}, "range": around}, nil
	case "textDocument/codeAction":
		request := &codeActionParams{}
		if failure := decode(request); failure != nil {
			return nil, failure
		}
		findings := s.entriesFor(request.TextDocument.URI)
		if len(findings) == 0 {
			return []codeAction{}, nil
		}
		folder := s.folderFor(findings[0].filename)
		if folder == nil {
			return []codeAction{}, nil
		}
		return codeActions(findings, request, s.fixWorkspace(), folder.root), nil
	case "textDocument/inlayHint", recommendationsRequest:
		if err := json.Unmarshal(raw, params); err != nil {
			if method == recommendationsRequest {
				return []any{}, nil
			}
			return nil, invalid(err)
		}
		findings, folder, document := s.flagged(params.TextDocument.URI)
		if document == nil || !s.settingsFor(folder).inlineRecommendations {
			return []any{}, nil
		}
		tabAutofix := !document.isDirty && s.settingsFor(folder).tabAutofix
		if method == recommendationsRequest {
			return recommendationRows(document, findings, folder.root, tabAutofix), nil
		}
		return inlayHints(document, findings, params.Range, folder.root, tabAutofix), nil
	case "textDocument/inlineCompletion":
		if failure := decode(params); failure != nil {
			return nil, failure
		}
		if params.Context.Selected == nil {
			if fix := s.completionFix(params); fix != nil {
				return []any{fix}, nil
			}
		}
		return []any{}, nil
	case "textDocument/completion":
		if failure := decode(params); failure != nil {
			return nil, failure
		}
		if !s.capabilities.inlineCompletion {
			if fix := s.completionFix(params); fix != nil {
				return []any{suggestFix(fix)}, nil
			}
		}
		return []any{}, nil
	case "textDocument/codeLens":
		if failure := decode(params); failure != nil {
			return nil, failure
		}
		filename, ok := filenameOf(params.TextDocument.URI)
		if !ok {
			return []any{}, nil
		}
		folder := s.folderFor(filename)
		if folder == nil || !s.settingsFor(folder).codeLens {
			return []any{}, nil
		}
		findings := s.entriesFor(params.TextDocument.URI)
		if len(findings) == 0 {
			return []any{}, nil
		}
		document := s.documentFor(filename, filename)
		if document == nil {
			return []any{}, nil
		}
		return codeLenses(findings, params.TextDocument.URI, document, folder.root), nil
	}
	return nil, &responseError{methodNotFound, "Unhandled method " + method}
}

type documentParams struct {
	TextDocument struct {
		URI        string `json:"uri"`
		LanguageID string `json:"languageId"`
		Version    int    `json:"version"`
		Text       string `json:"text"`
	} `json:"textDocument"`
	Changes []contentChange `json:"contentChanges"`
}

func (s *server) notification(method string, raw json.RawMessage) {
	var document documentParams
	switch method {
	case "initialized":
		s.initialized()
	case "exit":
		s.close()
	case "textDocument/didOpen", "textDocument/didChange", "textDocument/didClose", "textDocument/didSave":
		if json.Unmarshal(raw, &document) != nil {
			return
		}
		uri := document.TextDocument.URI
		open := s.documents[uri]
		switch {
		case method == "textDocument/didOpen":
			open = &openDocument{uri: uri, languageID: document.TextDocument.LanguageID, version: document.TextDocument.Version, text: document.TextDocument.Text}
			s.documents[uri] = open
			s.documentOpened(open)
			s.contentChanged(uri)
		case open == nil:
		case method == "textDocument/didChange":
			// Replaying an incremental edit would change the buffer behind a cached document version.
			if len(document.Changes) == 0 || document.TextDocument.Version <= open.version {
				return
			}
			for _, made := range document.Changes {
				open.text = applyContentChange(open.text, made)
			}
			open.version = document.TextDocument.Version
			s.contentChanged(uri)
		case method == "textDocument/didClose":
			delete(s.documents, uri)
			s.documentClosed(uri)
		default:
			s.documentSaved(open)
		}
	case "workspace/didChangeWatchedFiles":
		var params struct {
			Changes []struct {
				URI  string `json:"uri"`
				Type int    `json:"type"`
			} `json:"changes"`
		}
		if json.Unmarshal(raw, &params) != nil {
			return
		}
		var events []fileEvent
		for _, made := range params.Changes {
			if filename, ok := filenameOf(made.URI); ok {
				events = append(events, fileEvent{filename, made.Type})
				s.recheckOpenBuffers(fileKey(filename))
			}
		}
		s.filesChanged(events, nil)
	case "workspace/didChangeConfiguration":
		var params struct {
			Settings any `json:"settings"`
		}
		if json.Unmarshal(raw, &params) == nil {
			s.configurationChanged(params.Settings)
		}
	case "workspace/didChangeWorkspaceFolders":
		var params struct {
			Event struct {
				Added   []workspaceFolder `json:"added"`
				Removed []workspaceFolder `json:"removed"`
			} `json:"event"`
		}
		if !s.capabilities.workspaceFolders || json.Unmarshal(raw, &params) != nil {
			return
		}
		for _, folder := range params.Event.Removed {
			s.removeFolder(folder)
		}
		for _, folder := range params.Event.Added {
			s.addFolder(folder)
		}
	}
}

// handle runs one message on the loop. A panic answers the request and keeps the server running, as a thrown error
// in a handler does.
func (s *server) handle(incoming message) {
	defer func() {
		if panicked := recover(); panicked != nil {
			s.logError("Loadwise failed to handle " + incoming.Method + ": " + panicText(panicked))
			if incoming.ID != nil && incoming.Method != "" {
				s.connection.answer(*incoming.ID, nil, &responseError{internalError, "Request " + incoming.Method + " failed"})
			}
		}
	}()
	switch {
	case incoming.Method == "" && incoming.ID != nil:
		s.connection.resolve(incoming)
	case incoming.ID == nil:
		if incoming.Method == "exit" || s.initializeReceived && !s.shutdownReceived {
			s.notification(incoming.Method, incoming.Params)
		}
	case s.shutdownReceived:
		s.connection.answer(*incoming.ID, nil, &responseError{invalidRequest, "Server is shutting down"})
	case !s.initializeReceived && incoming.Method != "initialize":
		s.connection.answer(*incoming.ID, nil, &responseError{serverNotInitialized, "Server is not initialized"})
	case s.initializeReceived && incoming.Method == "initialize":
		s.connection.answer(*incoming.ID, nil, &responseError{invalidRequest, "Server is already initialized"})
	case incoming.Method == "shutdown":
		id := *incoming.ID
		s.shutdownReceived = true
		// The protocol is still open here, so unregister watches before dropping their handles.
		s.watches.stop()
		// Reap cancelled checkers before acknowledging: the client can send exit immediately.
		s.disposeAll(func() { s.connection.answer(id, nil, nil) })
	case incoming.Method == "workspace/executeCommand":
		var params struct {
			Command   string `json:"command"`
			Arguments []any  `json:"arguments"`
		}
		id := *incoming.ID
		if err := json.Unmarshal(incoming.Params, &params); err != nil {
			s.connection.answer(id, nil, &responseError{internalError, err.Error()})
			return
		}
		s.flushDismissals()
		go func() {
			err := s.runCommand(params.Command, params.Arguments)
			s.loop.post(func() {
				var failure *responseError
				if err != nil {
					failure = &responseError{internalError, "Request workspace/executeCommand failed with message: " + err.Error()}
				}
				s.connection.answer(id, nil, failure)
			})
		}()
	default:
		result, failure := s.request(incoming.Method, incoming.Params)
		s.connection.answer(*incoming.ID, result, failure)
	}
}
