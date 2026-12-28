package checkrun

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	verdictReasonPrefix = "Reviewed by an agent: "
	verdictLineHashLen  = 12
)

var (
	verdictStoreSuffixes = [...]string{"", ".agent", ".reversal"}
	allHistorySuffixes   = [...]string{"", ".agent", ".reversal", ".pending"}
	reviewFilePattern    = regexp.MustCompile(`^\d{13}-\d{20}-[0-9a-f-]{36}\.review\.json$`)
	lineSplitPattern     = regexp.MustCompile(`\r\n|\n|\r`)
	rememberedStatuses   = map[string]bool{
		"false-positive": true,
		"intentional":    true,
	}
)

type reviewOutcome struct {
	ID          string  `json:"id"`
	Checker     string  `json:"checker"`
	RuleID      string  `json:"ruleId"`
	RootFile    string  `json:"rootFile"`
	Line        *int    `json:"line"`
	LineHash    string  `json:"lineHash"`
	ContextHash *string `json:"contextHash"`
	Status      string  `json:"status"`
	Evidence    string  `json:"evidence"`
}

type historyStorage struct {
	root      string
	directory string
}

type verdictStore struct {
	root   string
	byFile map[string][]*reviewOutcome
}

type verdictFileLines struct {
	real       string
	hashes     []string
	hashCounts map[string]int
}

type realpathEntry struct {
	path string
	ok   bool
}

// verdictGuard replays saved Loadwise review-history verdicts. As in lib/shared/agent/remembered-verdicts.ts, a
// history that is unreadable or untrusted (history-store.ts) holds nothing back; the scan never fails over it.
type verdictGuard struct {
	historyBase string
	// configuredHistory is historyBase before its links are resolved.
	configuredHistory string
	flavor            nodepath.Flavor
	realpathFn        func(string) (string, bool)
	fs                vfs.FS
	session           *engine.Session
	noStore           bool
	storeDirs         map[string]bool

	mu              sync.Mutex
	hiddenByVerdict map[string]bool

	// temporaryDirectory is os.tmpdir() of Node, where the project root walk stops.
	temporaryDirectory string

	cacheMu           sync.Mutex
	homeResolved      bool
	home              string
	realpathCache     map[string]realpathEntry
	exactProjectByDir map[string]string
	markerRootByDir   map[string]string
	storesByProject   map[string][]verdictStore
	storesByHistory   map[string][]verdictStore
}

func newVerdictGuard(getenv func(string) string, flavor nodepath.Flavor) *verdictGuard {
	guard := &verdictGuard{
		temporaryDirectory: nodeTemporaryDirectory(getenv),
		flavor:             flavor,
		realpathFn:         realpath,
		hiddenByVerdict:    make(map[string]bool),
		realpathCache:      make(map[string]realpathEntry),
		exactProjectByDir:  make(map[string]string),
		markerRootByDir:    make(map[string]string),
		storesByProject:    make(map[string][]verdictStore),
		storesByHistory:    make(map[string][]verdictStore),
	}
	base := stateHome(getenv)
	if base == "" {
		guard.noStore = true
		return guard
	}
	historyBase := filepath.Join(base, "loadwise", "review-history")
	guard.historyBase, guard.configuredHistory = historyBase, historyBase
	if !trustedHistoryFolders(base) {
		guard.noStore = true
		return guard
	}
	if realBase, ok := guard.realpathFn(historyBase); ok {
		guard.historyBase = realBase
	}
	entries, err := observed.ReadDir(guard.historyBase)
	if err != nil || len(entries) == 0 {
		guard.noStore = true
		return guard
	}
	guard.storeDirs = make(map[string]bool, len(entries))
	for _, entry := range entries {
		guard.storeDirs[entry.Name()] = true
	}
	return guard
}

func (g *verdictGuard) cachedRealpath(p string) (string, bool) {
	g.cacheMu.Lock()
	if entry, ok := g.realpathCache[p]; ok {
		g.cacheMu.Unlock()
		return entry.path, entry.ok
	}
	g.cacheMu.Unlock()
	r, ok := g.realpathFn(p)
	g.cacheMu.Lock()
	g.realpathCache[p] = realpathEntry{path: r, ok: ok}
	g.cacheMu.Unlock()
	return r, ok
}

// realDirectory is realDirectory of lib/shared/project-root.ts.
func (g *verdictGuard) realDirectory(directory string) string {
	if real, ok := g.cachedRealpath(directory); ok {
		return real
	}
	return g.flavor.Resolve(directory)
}

func (g *verdictGuard) homeDir() string {
	g.cacheMu.Lock()
	if g.homeResolved {
		h := g.home
		g.cacheMu.Unlock()
		return h
	}
	g.cacheMu.Unlock()
	home := ""
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		if r, ok := g.cachedRealpath(h); ok {
			home = r
		} else {
			home = h
		}
	}
	g.cacheMu.Lock()
	g.home = home
	g.homeResolved = true
	g.cacheMu.Unlock()
	return home
}

// stateHome mirrors lib/shared/fix/history-store.ts stateHome().
func stateHome(getenv func(string) string) string {
	var configured string
	if runtime.GOOS == "windows" {
		configured = getenv("LOCALAPPDATA")
	} else {
		configured = getenv("XDG_STATE_HOME")
	}
	if configured != "" && filepath.IsAbs(configured) {
		return configured
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(home, ".local", "state")
}

// hashVerdictLine mirrors hashLine() in lib/shared/agent/remembered-verdicts.ts.
func hashVerdictLine(text string) string {
	// `replaceAll(/\s+/g, ' ').trim()`: JavaScript's \s includes a byte order mark and the Unicode spaces.
	normalized := strings.Join(strings.FieldsFunc(text, jskit.IsWhitespace), " ")
	sum := sha1.Sum([]byte(normalized))
	return hex.EncodeToString(sum[:])[:verdictLineHashLen]
}

// HiddenCount returns the number of unique findings hidden by earlier verdicts.
func (g *verdictGuard) HiddenCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.hiddenByVerdict)
}

// Announcement returns the stderr line printed by Node when verdicts hid findings, or "".
func (g *verdictGuard) Announcement() string {
	count := g.HiddenCount()
	if count == 0 {
		return ""
	}
	noun := "findings"
	if count == 1 {
		noun = "finding"
	}
	return fmt.Sprintf("%d %s hidden by earlier review verdicts (loadwise agent verdicts list)\n", count, noun)
}

// remembered implements finish.Env.Remembered, matching lib/shared/agent/remembered-verdicts.ts.
func (g *verdictGuard) remembered(fileBase string) func(finding *jsv.Object) string {
	if g.noStore {
		return nil
	}
	filesByPath := make(map[string]*verdictFileLines)
	contexts := make(map[string]string)
	claimedBy := make(map[*reviewOutcome]string)

	var localMu sync.Mutex

	storesFor := func(dir string) []verdictStore {
		project := g.findProjectRoot(dir)
		g.cacheMu.Lock()
		stores, ok := g.storesByProject[project]
		g.cacheMu.Unlock()
		if !ok {
			histories := g.readableHistory(project)
			key := historyStoresKey(histories)
			g.cacheMu.Lock()
			cachedStores, cached := g.storesByHistory[key]
			g.cacheMu.Unlock()
			if !cached {
				cachedStores = loadVerdictStores(histories)
				g.cacheMu.Lock()
				if existing, exists := g.storesByHistory[key]; exists {
					cachedStores = existing
				} else {
					g.storesByHistory[key] = cachedStores
				}
				g.cacheMu.Unlock()
			}
			stores = cachedStores
			g.cacheMu.Lock()
			if existing, exists := g.storesByProject[project]; exists {
				stores = existing
			} else {
				g.storesByProject[project] = stores
			}
			g.cacheMu.Unlock()
		}
		return stores
	}

	linesOf := func(abs string) *verdictFileLines {
		if fl, ok := filesByPath[abs]; ok {
			return fl
		}
		real, ok := g.realpathFn(abs)
		if !ok {
			filesByPath[abs] = nil
			return nil
		}
		var text string
		if g.session != nil {
			var readable bool
			text, readable = g.session.ReadRawUTF8(real)
			if !readable {
				filesByPath[abs] = nil
				return nil
			}
		} else {
			raw, err := observed.ReadFile(real)
			if err != nil {
				filesByPath[abs] = nil
				return nil
			}
			text = string(raw)
		}
		parts := lineSplitPattern.Split(text, -1)
		hashes := make([]string, len(parts))
		counts := make(map[string]int, len(parts))
		for i, p := range parts {
			h := hashVerdictLine(p)
			hashes[i] = h
			counts[h]++
		}
		fl := &verdictFileLines{real: real, hashes: hashes, hashCounts: counts}
		filesByPath[abs] = fl
		return fl
	}

	contextOf := func(real string, line, column int, hasColumn bool) string {
		key := fmt.Sprintf("%s\x00%d\x00%d\x00%t", real, line, column, hasColumn)
		if h, ok := contexts[key]; ok {
			return h
		}
		h := contextHashOf(real, line, column, hasColumn)
		contexts[key] = h
		return h
	}

	claimable := func(outcome *reviewOutcome, asker string) bool {
		owner, ok := claimedBy[outcome]
		return !ok || owner == asker
	}

	return func(finding *jsv.Object) string {
		file, ok := finding.Get("file").(string)
		if !ok || file == "" {
			return ""
		}
		lineFloat, ok := finding.Get("line").(float64)
		if !ok || lineFloat == 0 {
			return ""
		}
		line := int(lineFloat)
		var column int
		var hasColumn bool
		if colFloat, ok := finding.Get("column").(float64); ok {
			column = int(colFloat)
			hasColumn = true
		}
		ruleID, _ := finding.Get("ruleId").(string)
		abs := g.flavor.Resolve(fileBase, file)
		asker := fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%t", ruleID, abs, line, column, hasColumn)

		localMu.Lock()
		defer localMu.Unlock()

		for _, store := range storesFor(g.flavor.Dirname(abs)) {
			real, ok := g.cachedRealpath(abs)
			if !ok {
				continue
			}
			rel := g.flavor.RelativePosix(g.flavor.Resolve(fileBase), store.root, real)
			candidates := store.byFile[ruleID+"\x00"+rel]
			if len(candidates) == 0 {
				continue
			}
			fl := linesOf(abs)
			if fl == nil || line < 1 || line > len(fl.hashes) {
				continue
			}
			lineHash := fl.hashes[line-1]
			repeated := fl.hashCounts[lineHash] > 1

			var matched *reviewOutcome
			for _, outcome := range candidates {
				if outcome.LineHash == lineHash && claimable(outcome, asker) &&
					(!repeated || sameVerdictSite(outcome, contextOf(fl.real, line, column, hasColumn), line)) {
					matched = outcome
					break
				}
			}
			if matched == nil {
				ctx := contextOf(fl.real, line, column, hasColumn)
				matched = movedVerdict(candidates, fl.hashCounts, ctx, asker, claimable)
			}
			if matched == nil {
				continue
			}
			claimedBy[matched] = asker
			g.mu.Lock()
			g.hiddenByVerdict[fmt.Sprintf("%s\x00%s\x00%d", ruleID, abs, line)] = true
			g.mu.Unlock()
			return verdictReasonPrefix + matched.Evidence
		}
		return ""
	}
}

// movedVerdict is the outcome asker may claim whose line is gone from the file and whose context is still there.
func movedVerdict(candidates []*reviewOutcome, hashCounts map[string]int, contextHash, asker string,
	claimable func(*reviewOutcome, string) bool) *reviewOutcome {
	for _, outcome := range candidates {
		if outcome.ContextHash != nil && hashCounts[outcome.LineHash] == 0 && claimable(outcome, asker) &&
			*outcome.ContextHash == contextHash && contextHash != "" {
			return outcome
		}
	}
	return nil
}

func sameVerdictSite(outcome *reviewOutcome, contextHash string, line int) bool {
	if outcome.ContextHash != nil {
		return *outcome.ContextHash == contextHash
	}
	return outcome.Line != nil && *outcome.Line == line
}

func (g *verdictGuard) findProjectRoot(start string) string {
	dir := g.flavor.Resolve(start)
	g.cacheMu.Lock()
	if cached, ok := g.exactProjectByDir[dir]; ok {
		g.cacheMu.Unlock()
		return cached
	}
	g.cacheMu.Unlock()

	home := g.homeDir()
	var configRoot string
	configIdx := -1
	visited := make([]string, 0, 8)
	for candidate := dir; ; {
		g.cacheMu.Lock()
		if root, ok := g.markerRootByDir[candidate]; ok {
			for _, d := range visited {
				g.markerRootByDir[d] = root
				g.exactProjectByDir[d] = root
			}
			g.cacheMu.Unlock()
			return root
		}
		g.cacheMu.Unlock()

		visited = append(visited, candidate)
		// Neither the temporary folder nor the home folder, or anything above them, is a project.
		real := g.realDirectory(candidate)
		if real == g.realDirectory(g.temporaryDirectory) || real == home {
			g.cacheMu.Lock()
			defer g.cacheMu.Unlock()
			return g.cacheUnmarkedRoot(dir, configRoot, visited[:configIdx+1])
		}
		if g.pathExists(filepath.Join(candidate, "package.json")) || g.pathExists(filepath.Join(candidate, ".git")) {
			g.cacheMu.Lock()
			for _, d := range visited {
				g.markerRootByDir[d] = candidate
				g.exactProjectByDir[d] = candidate
			}
			g.cacheMu.Unlock()
			return candidate
		}
		if configRoot == "" && (g.pathExists(filepath.Join(candidate, "tsconfig.json")) || g.pathExists(filepath.Join(candidate, "jsconfig.json"))) {
			configRoot = candidate
			configIdx = len(visited) - 1
		}
		parent := g.flavor.Dirname(candidate)
		if parent == candidate {
			g.cacheMu.Lock()
			defer g.cacheMu.Unlock()
			return g.cacheUnmarkedRoot(dir, configRoot, visited[:configIdx+1])
		}
		candidate = parent
	}
}

// cacheUnmarkedRoot records and returns the project of a folder with no package.json or .git above it: the closest
// folder with a compiler config, for the folders up to that one, else the folder itself. The caller holds cacheMu.
func (g *verdictGuard) cacheUnmarkedRoot(dir, configRoot string, upToConfig []string) string {
	if configRoot == "" {
		g.exactProjectByDir[dir] = dir
		return dir
	}
	for _, below := range upToConfig {
		g.exactProjectByDir[below] = configRoot
	}
	return configRoot
}

func (g *verdictGuard) historyCandidates(projectRoot string) []string {
	home := g.homeDir()
	stateFolder := filepath.Dir(g.historyBase)
	var candidates []string
	for current := projectRoot; ; {
		if (home != "" && current == home) || isWithin(current, stateFolder) {
			return []string{projectRoot}
		}
		candidates = append(candidates, current)
		if g.pathExists(filepath.Join(current, ".git")) {
			return candidates
		}
		parent := g.flavor.Dirname(current)
		if parent == current {
			return []string{projectRoot}
		}
		current = parent
	}
}

// storageAt is storageAt(root, false, suffix) of history-store.ts; unsafe is true where it throws.
func (g *verdictGuard) storageAt(root, suffix string) (storage historyStorage, exists, unsafe bool) {
	sum := sha256.Sum256([]byte(root))
	name := hex.EncodeToString(sum[:]) + suffix
	directory := filepath.Join(g.historyBase, name)
	// History inside the project it describes is refused.
	if isWithin(root, filepath.Join(g.configuredHistory, name)) || isWithin(root, directory) {
		return historyStorage{}, false, true
	}
	if g.storeDirs != nil && !g.storeDirs[name] {
		return historyStorage{}, false, false
	}
	info, err := observed.Lstat(directory)
	if err != nil {
		return historyStorage{}, false, !errors.Is(err, os.ErrNotExist)
	}
	if !info.IsDir() || !privateEntry(info) {
		return historyStorage{}, false, true
	}
	return historyStorage{root: root, directory: directory}, true, false
}

// readableHistory is readableHistory of history-store.ts; one untrusted store leaves the project without history.
func (g *verdictGuard) readableHistory(project string) []historyStorage {
	root, ok := g.cachedRealpath(g.findProjectRoot(project))
	if !ok {
		return nil
	}
	candidates := g.historyCandidates(root)
	writeIdx := len(candidates) - 1
	for i := len(candidates) - 1; i >= 0; i-- {
		found := false
		for _, suffix := range allHistorySuffixes {
			_, exists, unsafe := g.storageAt(candidates[i], suffix)
			if unsafe {
				return nil
			}
			if exists {
				found = true
				break
			}
		}
		if found {
			writeIdx = i
			break
		}
	}
	orderedRoots := make([]string, 0, len(candidates))
	orderedRoots = append(orderedRoots, candidates[writeIdx])
	for i := len(candidates) - 1; i >= 0; i-- {
		if i != writeIdx {
			orderedRoots = append(orderedRoots, candidates[i])
		}
	}
	var storages []historyStorage
	for _, suffix := range verdictStoreSuffixes {
		for _, candidate := range orderedRoots {
			storage, exists, unsafe := g.storageAt(candidate, suffix)
			if unsafe {
				return nil
			}
			if exists {
				storages = append(storages, storage)
			}
		}
	}
	return storages
}

func historyStoresKey(histories []historyStorage) string {
	if len(histories) == 0 {
		return ""
	}
	var b strings.Builder
	for i, h := range histories {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(h.directory)
	}
	return b.String()
}

var (
	verdictFalsePositiveBytes = []byte("false-positive")
	verdictIntentionalBytes   = []byte("intentional")
	verdictUnicodeEscapeBytes = []byte(`\u`)
)

func mayContainRememberedVerdict(raw []byte) bool {
	return bytes.Contains(raw, verdictFalsePositiveBytes) ||
		bytes.Contains(raw, verdictIntentionalBytes) ||
		bytes.Contains(raw, verdictUnicodeEscapeBytes)
}

// orderedVerdicts is a JavaScript Map of verdicts: the latest one of each key, keys in first-set order.
type orderedVerdicts struct {
	keys   []string
	latest map[string]*reviewOutcome
}

func (index *orderedVerdicts) set(key string, outcome *reviewOutcome) {
	if index.latest == nil {
		index.latest = map[string]*reviewOutcome{}
	}
	if _, known := index.latest[key]; !known {
		index.keys = append(index.keys, key)
	}
	index.latest[key] = outcome
}

func loadVerdictStores(histories []historyStorage) []verdictStore {
	if len(histories) == 0 {
		return nil
	}
	records := readReviewRecords(histories)
	if !slices.ContainsFunc(records, func(record reviewRecord) bool { return mayContainRememberedVerdict(record.raw) }) {
		return nil
	}

	// The candidates of a file are tried in the order of the JavaScript Maps: by when a key was first set.
	var byLine, byContext orderedVerdicts
	for _, rec := range records {
		for _, outcome := range rec.outcomes() {
			if outcome.RuleID == "" || outcome.RootFile == "" {
				continue
			}
			copy := outcome
			if outcome.LineHash != "" {
				byLine.set(outcome.RuleID+"\x00"+outcome.RootFile+"\x00"+outcome.LineHash, &copy)
			}
			if outcome.ContextHash != nil && *outcome.ContextHash != "" {
				byContext.set("context\x00"+outcome.RuleID+"\x00"+outcome.RootFile+"\x00"+*outcome.ContextHash, &copy)
			}
		}
	}
	seen := make(map[*reviewOutcome]bool)
	byFile := make(map[string][]*reviewOutcome)
	addOutcome := func(o *reviewOutcome) {
		if !rememberedStatuses[o.Status] || seen[o] {
			return
		}
		seen[o] = true
		key := o.RuleID + "\x00" + o.RootFile
		byFile[key] = append(byFile[key], o)
	}
	for _, index := range []orderedVerdicts{byLine, byContext} {
		for _, key := range index.keys {
			addOutcome(index.latest[key])
		}
	}
	if len(byFile) == 0 {
		return nil
	}
	return []verdictStore{{root: histories[0].root, byFile: byFile}}
}

func (g *verdictGuard) pathExists(p string) bool {
	if g.fs != nil {
		norm := tspath.NormalizePath(p)
		return g.fs.FileExists(norm) || g.fs.DirectoryExists(norm)
	}
	return pathExists(p)
}

func pathExists(p string) bool {
	_, err := observed.Stat(p)
	return err == nil
}

func isWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
