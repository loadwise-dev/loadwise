package checkrun

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

const (
	verdictReasonPrefix = "Reviewed by an agent: "
	verdictLineHashLen  = 12
)

var (
	verdictStoreSuffixes = [...]string{"", ".agent", ".reversal"}
	allHistorySuffixes   = [...]string{"", ".agent", ".reversal", ".pending"}
	reviewFilePattern    = regexp.MustCompile(`^\d{13}-\d{20}-[0-9a-f-]{36}\.review\.json$`)
	whitespaceCollapse   = regexp.MustCompile(`\s+`)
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

type historyReceipt struct {
	Outcomes []reviewOutcome `json:"outcomes"`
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

// verdictGuard replays saved Loadwise review-history verdicts natively,
// falling back to Node (via Detected() -> *Unsupported) only when the state
// directory or a matching store directory is unreadable or symlinked.
type verdictGuard struct {
	historyBase string
	flavor      nodepath.Flavor
	realpathFn  func(string) (string, bool)
	noStore     bool
	detected    atomic.Bool

	mu              sync.Mutex
	hiddenByVerdict map[string]bool
}

func newVerdictGuard(getenv func(string) string, flavor nodepath.Flavor) *verdictGuard {
	guard := &verdictGuard{
		flavor:          flavor,
		realpathFn:      realpath,
		hiddenByVerdict: make(map[string]bool),
	}
	base := stateHome(getenv)
	if base == "" {
		guard.detected.Store(true)
		return guard
	}
	loadwiseDir := filepath.Join(base, "loadwise")
	historyBase := filepath.Join(loadwiseDir, "review-history")
	guard.historyBase = historyBase

	for _, dir := range []string{base, loadwiseDir, historyBase} {
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				guard.noStore = true
				return guard
			}
			guard.detected.Store(true)
			return guard
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			guard.detected.Store(true)
			return guard
		}
	}
	if realBase, ok := guard.realpathFn(historyBase); ok {
		guard.historyBase = realBase
	}
	return guard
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
	normalized := strings.TrimSpace(whitespaceCollapse.ReplaceAllString(text, " "))
	sum := sha1.Sum([]byte(normalized))
	return hex.EncodeToString(sum[:])[:verdictLineHashLen]
}

// Detected reports whether the verdict state directory or a matching store
// could not be safely read in Go and must fall back to Node.
func (g *verdictGuard) Detected() bool {
	return g.detected.Load()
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
	if g.noStore || g.detected.Load() {
		return nil
	}
	storesByProject := make(map[string][]verdictStore)
	projectByDir := make(map[string]string)
	filesByPath := make(map[string]*verdictFileLines)
	contexts := make(map[string]string)
	claimedBy := make(map[*reviewOutcome]string)

	var localMu sync.Mutex

	storesFor := func(dir string) []verdictStore {
		project, ok := projectByDir[dir]
		if !ok {
			project = g.findProjectRoot(dir)
			projectByDir[dir] = project
		}
		stores, ok := storesByProject[project]
		if !ok {
			histories, unsafe := g.readableHistory(project)
			if unsafe {
				g.detected.Store(true)
				return nil
			}
			stores = loadVerdictStores(histories)
			storesByProject[project] = stores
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
		raw, err := os.ReadFile(real)
		if err != nil {
			filesByPath[abs] = nil
			return nil
		}
		parts := lineSplitPattern.Split(string(raw), -1)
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
		if g.detected.Load() {
			return ""
		}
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
			real, ok := g.realpathFn(abs)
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
				if outcome.LineHash == lineHash && claimable(outcome, asker) {
					if !repeated || sameVerdictSite(outcome, contextOf(fl.real, line, column, hasColumn), line) {
						matched = outcome
						break
					}
				}
			}
			if matched == nil {
				ctx := contextOf(fl.real, line, column, hasColumn)
				for _, outcome := range candidates {
					if outcome.ContextHash != nil && fl.hashCounts[outcome.LineHash] == 0 && claimable(outcome, asker) {
						if *outcome.ContextHash == ctx && ctx != "" {
							matched = outcome
							break
						}
					}
				}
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

func sameVerdictSite(outcome *reviewOutcome, contextHash string, line int) bool {
	if outcome.ContextHash != nil {
		return *outcome.ContextHash == contextHash
	}
	return outcome.Line != nil && *outcome.Line == line
}

func (g *verdictGuard) findProjectRoot(start string) string {
	dir := g.flavor.Resolve(start)
	home := ""
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		if r, ok := g.realpathFn(h); ok {
			home = r
		} else {
			home = h
		}
	}
	var configRoot string
	for candidate := dir; ; {
		if real, ok := g.realpathFn(candidate); ok && home != "" && real == home {
			if configRoot != "" {
				return configRoot
			}
			return dir
		}
		if pathExists(filepath.Join(candidate, "package.json")) || pathExists(filepath.Join(candidate, ".git")) {
			return candidate
		}
		if configRoot == "" && (pathExists(filepath.Join(candidate, "tsconfig.json")) || pathExists(filepath.Join(candidate, "jsconfig.json"))) {
			configRoot = candidate
		}
		parent := g.flavor.Dirname(candidate)
		if parent == candidate {
			if configRoot != "" {
				return configRoot
			}
			return dir
		}
		candidate = parent
	}
}

func (g *verdictGuard) historyCandidates(projectRoot string) []string {
	home := ""
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		if r, ok := g.realpathFn(h); ok {
			home = r
		} else {
			home = h
		}
	}
	stateFolder := filepath.Dir(g.historyBase)
	var candidates []string
	for current := projectRoot; ; {
		if (home != "" && current == home) || isWithin(current, stateFolder) {
			return []string{projectRoot}
		}
		candidates = append(candidates, current)
		if pathExists(filepath.Join(current, ".git")) {
			return candidates
		}
		parent := g.flavor.Dirname(current)
		if parent == current {
			return []string{projectRoot}
		}
		current = parent
	}
}

func (g *verdictGuard) storageAt(root, suffix string) (historyStorage, bool, bool) {
	sum := sha256.Sum256([]byte(root))
	dir := filepath.Join(g.historyBase, hex.EncodeToString(sum[:])+suffix)
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return historyStorage{}, false, false
		}
		return historyStorage{}, false, true
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return historyStorage{}, false, true
	}
	return historyStorage{root: root, directory: dir}, true, false
}

func (g *verdictGuard) readableHistory(project string) ([]historyStorage, bool) {
	root, ok := g.realpathFn(g.findProjectRoot(project))
	if !ok {
		return nil, true
	}
	candidates := g.historyCandidates(root)
	writeIdx := len(candidates) - 1
	for i := len(candidates) - 1; i >= 0; i-- {
		found := false
		for _, suffix := range allHistorySuffixes {
			_, exists, unsafe := g.storageAt(candidates[i], suffix)
			if unsafe {
				return nil, true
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
		for _, r := range orderedRoots {
			st, exists, unsafe := g.storageAt(r, suffix)
			if unsafe {
				return nil, true
			}
			if exists {
				storages = append(storages, st)
			}
		}
	}
	return storages, false
}

func loadVerdictStores(histories []historyStorage) []verdictStore {
	if len(histories) == 0 {
		return nil
	}
	type namedRecord struct {
		name     string
		outcomes []reviewOutcome
	}
	var records []namedRecord
	for _, h := range histories {
		entries, err := os.ReadDir(h.directory)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !reviewFilePattern.MatchString(name) {
				continue
			}
			file := filepath.Join(h.directory, name)
			info, err := os.Lstat(file)
			if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				continue
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			var receipt historyReceipt
			if err := json.Unmarshal(raw, &receipt); err != nil {
				continue
			}
			records = append(records, namedRecord{name: name, outcomes: receipt.Outcomes})
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].name < records[j].name
	})

	byLine := make(map[string]*reviewOutcome)
	byContext := make(map[string]*reviewOutcome)
	for _, rec := range records {
		for i := range rec.outcomes {
			outcome := rec.outcomes[i]
			if outcome.RuleID == "" || outcome.RootFile == "" {
				continue
			}
			copy := outcome
			if outcome.LineHash != "" {
				byLine[outcome.RuleID+"\x00"+outcome.RootFile+"\x00"+outcome.LineHash] = &copy
			}
			if outcome.ContextHash != nil && *outcome.ContextHash != "" {
				byContext["context\x00"+outcome.RuleID+"\x00"+outcome.RootFile+"\x00"+*outcome.ContextHash] = &copy
			}
		}
	}
	for k, v := range byLine {
		if !rememberedStatuses[v.Status] {
			delete(byLine, k)
		}
	}
	for k, v := range byContext {
		if !rememberedStatuses[v.Status] {
			delete(byContext, k)
		}
	}

	seen := make(map[*reviewOutcome]bool)
	byFile := make(map[string][]*reviewOutcome)
	addOutcome := func(o *reviewOutcome) {
		if o.RuleID == "" || o.RootFile == "" || seen[o] {
			return
		}
		seen[o] = true
		key := o.RuleID + "\x00" + o.RootFile
		byFile[key] = append(byFile[key], o)
	}
	for _, o := range byLine {
		addOutcome(o)
	}
	for _, o := range byContext {
		addOutcome(o)
	}
	if len(byFile) == 0 {
		return nil
	}
	return []verdictStore{{root: histories[0].root, byFile: byFile}}
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
