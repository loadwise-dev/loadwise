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
	verdictOccurrenceID  = regexp.MustCompile(`^([0-9a-f]{12})(?:-(\d+))?$`)
	lineSplitPattern     = regexp.MustCompile(`\r\n|\n|\r`)
	// Keep the same evidence standard as agent verify, including for older receipts.
	evidenceText       = regexp.MustCompile(`[\p{L}\p{N}]`)
	emptyEvidence      = regexp.MustCompile(`(?i)^(?:n/?a|none|tbd|todo|ok|done|passed|reviewed|fixed|verified|intentional|false[- ]positive|deferred)[.!]?$`)
	rememberedStatuses = map[string]bool{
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
	Column      *int    `json:"column"`
	LineHash    string  `json:"lineHash"`
	ContextHash *string `json:"contextHash"`
	Status      string  `json:"status"`
	Evidence    string  `json:"evidence"`
	receipt     string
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

type verdictSite struct {
	file         string
	line, column int
	hasColumn    bool
}

type verdictOccurrence struct{ hash, ordinal string }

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
func (g *verdictGuard) remembered(fileBase string, findings ...*jsv.Object) func(finding *jsv.Object) string {
	if g.noStore {
		return nil
	}
	filesByPath := make(map[string]*verdictFileLines)
	contexts := make(map[verdictSite]string)
	claimedBy := make(map[*reviewOutcome]string)
	ambiguous := g.ambiguousContexts(fileBase, findings, contexts)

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
		key := verdictSite{real, line, column, hasColumn}
		if h, ok := contexts[key]; ok {
			return h
		}
		h := contextHashOf(real, line, column, hasColumn)
		contexts[key] = h
		return h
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
		id, _ := finding.Get("id").(string)
		abs := g.flavor.Resolve(fileBase, file)
		asker := fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%t", ruleID, abs, line, column, hasColumn)
		claimable := func(outcome *reviewOutcome) bool {
			owner, ok := claimedBy[outcome]
			return !ok || owner == asker
		}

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
			readContext := func() string { return contextOf(fl.real, line, column, hasColumn) }

			var matched *reviewOutcome
			for _, outcome := range candidates {
				if outcome.LineHash == lineHash && sameLineOccurrence(outcome, id, column, hasColumn) &&
					claimable(outcome) &&
					(!needsVerdictSiteCheck(outcome, id, repeated) || sameVerdictSite(outcome, readContext, line)) {
					matched = outcome
					break
				}
			}
			if matched == nil {
				matched = movedVerdict(candidates, fl.hashCounts, readContext, id, claimable)
				if matched != nil && ambiguous(abs, fl, finding, *matched.ContextHash) {
					continue
				}
			}
			if matched == nil {
				continue
			}
			claimedBy[matched] = asker
			g.mu.Lock()
			g.hiddenByVerdict[asker] = true
			g.mu.Unlock()
			return verdictReasonPrefix + matched.Evidence
		}
		return ""
	}
}

// Different calls in one statement may both become the first occurrence on their new line. Index their contexts
// only for a moved verdict, in one parser pass per rule and file.
func (g *verdictGuard) ambiguousContexts(fileBase string, findings []*jsv.Object,
	contexts map[verdictSite]string) func(string, *verdictFileLines, *jsv.Object, string) bool {
	type groupKey struct{ file, rule string }
	var peers map[groupKey][]*jsv.Object
	counts := map[groupKey]map[verdictOccurrence]int{}
	return func(absolute string, file *verdictFileLines, finding *jsv.Object, hash string) bool {
		if len(findings) < 2 {
			return false
		}
		match := verdictOccurrenceID.FindStringSubmatch(finding.Str("id"))
		if match == nil {
			return false
		}
		if peers == nil {
			peers = make(map[groupKey][]*jsv.Object)
			for _, item := range findings {
				if file := item.Str("file"); file != "" {
					key := groupKey{g.flavor.Resolve(fileBase, file), item.Str("ruleId")}
					peers[key] = append(peers[key], item)
				}
			}
		}
		key := groupKey{absolute, finding.Str("ruleId")}
		if group := peers[key]; len(group) > 1 {
			delete(peers, key)
			counts[key] = verdictOccurrenceCounts(file.real, group, contexts)
		}
		return counts[key][verdictOccurrence{hash, match[2]}] > 1
	}
}

func verdictOccurrenceCounts(real string, group []*jsv.Object, contexts map[verdictSite]string) map[verdictOccurrence]int {
	locations := make([]Location, len(group))
	for index, item := range group {
		line, _ := item.Get("line").(float64)
		locations[index] = Location{File: real, Line: int(line)}
		if value, ok := item.Get("column").(float64); ok {
			column := int(value)
			locations[index].Column = &column
		}
	}
	counts := map[verdictOccurrence]int{}
	for index, anchor := range Anchors(locations, nil, true) {
		if anchor.ContextFingerprint == nil {
			continue
		}
		location := locations[index]
		site := verdictSite{file: real, line: location.Line}
		if location.Column != nil {
			site.column, site.hasColumn = *location.Column, true
		}
		hash := *anchor.ContextFingerprint
		contexts[site] = hash
		// An unsuffixed id may have been the only call on a line before multiple lines were joined.
		counts[verdictOccurrence{hash: hash}]++
		if peer := verdictOccurrenceID.FindStringSubmatch(group[index].Str("id")); peer != nil && peer[2] != "" {
			counts[verdictOccurrence{hash, peer[2]}]++
		}
	}
	return counts
}

// movedVerdict finds a claimable outcome whose line is gone but whose context is still present.
func movedVerdict(candidates []*reviewOutcome, hashCounts map[string]int, readContext func() string, id string,
	claimable func(*reviewOutcome) bool) *reviewOutcome {
	var contextHash string
	for _, outcome := range candidates {
		if outcome.ContextHash == nil || hashCounts[outcome.LineHash] != 0 ||
			differentVerdictOccurrences(outcome.ID, id, false) || !claimable(outcome) {
			continue
		}
		// Computing a context parses the entire source. Only a claimable verdict with a missing line needs it.
		if contextHash == "" {
			contextHash = readContext()
			if contextHash == "" {
				return nil
			}
		}
		if *outcome.ContextHash == contextHash {
			return outcome
		}
	}
	return nil
}

// Reindentation keeps the id. A changed scan root can change the id, so a matching column still counts
// unless the ids explicitly name different occurrences of one finding.
func sameLineOccurrence(outcome *reviewOutcome, id string, column int, hasColumn bool) bool {
	if id == "" || outcome.ID == "" || id == outcome.ID {
		return true
	}
	if hasColumn && outcome.Column != nil && *outcome.Column != column {
		return false
	}
	return !differentVerdictOccurrences(outcome.ID, id, false)
}

func differentVerdictOccurrences(left, right string, sameBase bool) bool {
	if left == "" || right == "" || left == right {
		return false
	}
	stored := verdictOccurrenceID.FindStringSubmatch(left)
	current := verdictOccurrenceID.FindStringSubmatch(right)
	return stored != nil && current != nil && (!sameBase || stored[1] == current[1]) && stored[2] != current[2]
}

// Removing one declaration can leave its unreviewed twin unique, with a different id but identical coordinates.
func needsVerdictSiteCheck(outcome *reviewOutcome, id string, repeated bool) bool {
	return repeated || (outcome.ContextHash != nil && outcome.ID != "" && id != "" && outcome.ID != id)
}

func sameVerdictSite(outcome *reviewOutcome, readContext func() string, line int) bool {
	if outcome.ContextHash != nil {
		return *outcome.ContextHash == readContext()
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

// orderedVerdicts keeps keys in first-set order, as in the JavaScript Map. A receipt may judge multiple
// occurrences on one line, and a later receipt only writes the decisions that changed.
type orderedVerdicts struct {
	keys   []string
	latest map[string][]*reviewOutcome
}

func (index *orderedVerdicts) set(key string, outcome *reviewOutcome) {
	if index.latest == nil {
		index.latest = map[string][]*reviewOutcome{}
	}
	previous := index.latest[key]
	if len(previous) == 0 {
		index.keys = append(index.keys, key)
	} else if previous[0].receipt != outcome.receipt {
		updatesKnownID := outcome.ID != "" && slices.ContainsFunc(previous, func(item *reviewOutcome) bool {
			return item.ID == outcome.ID
		})
		previous = slices.DeleteFunc(previous, func(item *reviewOutcome) bool {
			if item.receipt == outcome.receipt {
				return false
			}
			if updatesKnownID {
				return item.ID == outcome.ID
			}
			return !differentVerdictOccurrences(item.ID, outcome.ID, true)
		})
	}
	index.latest[key] = append(previous, outcome)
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
	lineIdentity := func(outcome *reviewOutcome) [4]string {
		return [4]string{outcome.RuleID, outcome.RootFile, outcome.LineHash, outcome.ID}
	}
	latestReceipt := make(map[[4]string]string)
	indexRecord := func(rec reviewRecord) {
		for _, outcome := range rec.outcomes() {
			if outcome.RuleID == "" || outcome.RootFile == "" {
				continue
			}
			// Older releases wrote package-local receipts. Merge them under the current store's root.
			if rec.root != histories[0].root {
				relative, err := filepath.Rel(histories[0].root, filepath.Join(rec.root, outcome.RootFile))
				if err != nil {
					continue
				}
				outcome.RootFile = filepath.ToSlash(relative)
			}
			indexed := outcome
			indexed.receipt = rec.name
			site := outcome.RuleID + "\x00" + outcome.RootFile + "\x00"
			if outcome.LineHash != "" {
				key := site + outcome.LineHash
				if outcome.ID != "" && len(byLine.latest[key]) != 0 {
					latestReceipt[lineIdentity(&indexed)] = rec.name
				}
				byLine.set(key, &indexed)
			}
			if outcome.ContextHash != nil && *outcome.ContextHash != "" {
				byContext.set(site+*outcome.ContextHash, &indexed)
			}
		}
	}
	for _, record := range records {
		indexRecord(record)
	}
	byFile := make(map[string][]*reviewOutcome)
	addGroups := func(index orderedVerdicts, contextual bool) {
		for _, key := range index.keys {
			for _, outcome := range index.latest[key] {
				hasContext := outcome.ContextHash != nil && *outcome.ContextHash != ""
				if hasContext != contextual || !rememberedStatuses[outcome.Status] {
					continue
				}
				// Check evidence after replacement so an older verdict cannot come back.
				if !evidenceText.MatchString(outcome.Evidence) || emptyEvidence.MatchString(strings.TrimSpace(outcome.Evidence)) {
					continue
				}
				// A function rename can change the context while the same line keeps its finding id.
				if newer, ok := latestReceipt[lineIdentity(outcome)]; ok && newer != outcome.receipt {
					continue
				}
				file := outcome.RuleID + "\x00" + outcome.RootFile
				byFile[file] = append(byFile[file], outcome)
			}
		}
	}
	// Never revive a superseded context verdict through its old line hash after rewrapping.
	addGroups(byLine, false)
	addGroups(byContext, true)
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
