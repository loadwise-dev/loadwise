package checkrun

// --baseline and --write-baseline: applyBaselineOptions of lib/shared/reporting/baseline.ts. The file is shared with
// the Node CLI, so its fingerprints, its JSON text and its claim file are the ones that code writes.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	iofs "io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	baselineVersion         = 1
	defaultBaselineFileName = "loadwise-baseline.json"
)

// baselineLockDelays is lockRetryDelaysMs.
var baselineLockDelays = []time.Duration{10, 20, 40, 80, 160, 320}

// baselineError is an expected Error the Node checker prints as its failure.
type baselineError struct{ message string }

func (e *baselineError) Error() string { return e.message }

// baselineMessage is the message of a failure the Node checker prints; another error is returned.
func baselineMessage(err error) (string, error) {
	var failure *baselineError
	if errors.As(err, &failure) {
		return failure.message, nil
	}
	return "", err
}

// baselineScan is one pillar's report as applyBaselineOptions reads it.
type baselineScan struct {
	// checker names the pillar's run (perf, rel, maint, sec or a11y); pillar is its report name.
	checker, pillar string
	// projectRoot holds the default baseline file; idRoot is the folder the finding ids were computed against.
	projectRoot, idRoot string
	absoluteFileOf      func(file string) string
	// scannedPaths are the files or folders the scan was limited to, if any.
	scannedPaths []string
	workspaces   []string
	ignoredRules []string
	minImpact    string
	partial      bool
	projectRules []lwconfig.DeclarativeImportRule
}

// pendingBaseline is a section --write-baseline still has to publish: the checkers write one at a time, in report
// order, once nothing can hand the check over to Node any more.
type pendingBaseline struct {
	file    string
	written int
	update  func(document *jsv.Object) *jsv.Object
}

// baselineFor is the step a report applies under --baseline or --write-baseline; nil without them.
func (c *Context) baselineFor(scan baselineScan) finish.ApplyBaseline {
	options := c.check.Baseline
	option := options.WriteBaseline
	if option == nil {
		option = options.Baseline
	}
	if option == nil {
		return nil
	}
	file := filepath.Join(c.Env.Resolve(scan.projectRoot), defaultBaselineFileName)
	if option.File != nil {
		file = c.Env.Resolve(*option.File)
	}
	return func(report *jsv.Object, findings []*jsv.Object) finish.BaselineResult {
		if options.WriteBaseline != nil {
			if err := c.holdBaselineWrite(file, scan, report, findings); err != nil {
				return finish.BaselineResult{Err: err}
			}
			return finish.BaselineResult{Written: true}
		}
		document, err := readBaseline(file)
		if err == nil && document == nil {
			err = &baselineError{"Baseline not found: " + file + ". Create it with --write-baseline."}
		}
		if err != nil {
			return finish.BaselineResult{Err: err}
		}
		fresh, remaining := matchBaseline(document, scan.pillar, findings, c.findingKeys(file, scan, findings))
		note := &text.Baseline{Hidden: len(findings) - len(fresh)}
		skipped, _ := report.Get("skippedFiles").([]any)
		if !scan.partial && len(skipped) == 0 && !c.limitedToPaths(file, scan.scannedPaths) {
			stale := 0
			for _, count := range remaining {
				stale += int(count)
			}
			note.Stale = &stale
		}
		return finish.BaselineResult{Findings: fresh, Note: note}
	}
}

func (c *Context) holdBaselineWrite(file string, scan baselineScan, report *jsv.Object, findings []*jsv.Object) error {
	if skipped, _ := report.Get("skippedFiles").([]any); len(skipped) > 0 {
		return unsupported("--write-baseline over a scan that skipped files")
	}
	// A damaged file is Node's to report, before any checker writes.
	if _, err := readBaseline(file); err != nil {
		return err
	}
	isOutsideScan, err := c.outsideScan(file, scan)
	if err != nil {
		return err
	}
	keys := c.findingKeys(file, scan, findings)
	c.baselineMutex.Lock()
	defer c.baselineMutex.Unlock()
	if c.pendingBaselines == nil {
		c.pendingBaselines = map[string]*pendingBaseline{}
	}
	c.pendingBaselines[scan.checker] = &pendingBaseline{file: file, written: len(findings),
		update: func(document *jsv.Object) *jsv.Object {
			return updatedBaseline(document, scan.pillar, keys, isOutsideScan)
		}}
	return nil
}

// writeBaselines publishes the held sections in report order and gives each run the line its checker prints.
func (c *Context) writeBaselines(runs []*text.ChildRun) error {
	if c.check.Baseline.WriteBaseline == nil {
		return nil
	}
	for _, run := range runs {
		// A source checker without a source configuration has its own note when Node runs the checkers one by one.
		if run == nil {
			return unsupported("--write-baseline with a skipped checker")
		}
	}
	for _, pending := range c.pendingBaselines {
		// Node reclaims a claim a dead process left behind.
		if _, claim, err := baselineClaim(pending.file); err != nil {
			return unsupported("a baseline file that cannot be resolved (%v)", err)
		} else if _, err := os.Lstat(claim); !errors.Is(err, iofs.ErrNotExist) {
			return unsupported("a claimed baseline file")
		}
	}
	for index, checker := range c.check.Selected {
		pending := c.pendingBaselines[checker]
		if pending == nil {
			continue
		}
		if err := refreshBaseline(pending.file, pending.update); err != nil {
			return unsupported("a baseline that cannot be written (%v)", err)
		}
		shown := c.Env.Path.Relative(c.Env.Cwd, c.Env.Cwd, pending.file)
		if shown == "" {
			shown = pending.file
		}
		line := "Wrote " + jskit.NumberToString(float64(pending.written)) + " finding(s) to " + shown + ".\n"
		if c.check.Format == "text" {
			runs[index].Stdout = line
		} else {
			runs[index].Stderr += line
		}
	}
	return nil
}

// readBaseline is readDocument: nil for a missing file.
func readBaseline(target string) (*jsv.Object, error) {
	raw, err := os.ReadFile(target)
	if errors.Is(err, iofs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unsupported("a baseline file that cannot be read (%v)", err)
	}
	// Node decodes invalid UTF-8 to replacement characters and writes them back.
	contents := strings.TrimPrefix(system.DecodeUTF8(raw), "\uFEFF")
	parsed, err := jsv.Parse(contents)
	if err != nil {
		// Node reports a damaged file as an unexpected error, with its crash-report line.
		return nil, unsupported("a baseline file with invalid JSON")
	}
	if document, ok := parsed.(*jsv.Object); ok && isBaselineDocument(document) {
		return document, nil
	}
	return nil, unsupported("a baseline file of another shape")
}

func isBaselineDocument(document *jsv.Object) bool {
	if version, ok := document.Number("version"); !ok || version != baselineVersion {
		return false
	}
	pillars := document.Object("pillars")
	if pillars == nil {
		return false
	}
	for _, member := range pillars.Members() {
		section, ok := member.Value.(*jsv.Object)
		if !ok {
			return false
		}
		if !section.Has("findings") {
			continue
		}
		entries, ok := section.Array("findings")
		if !ok || slices.ContainsFunc(entries, func(entry any) bool { return !isBaselineCount(entry) }) {
			return false
		}
	}
	return true
}

func isBaselineCount(value any) bool {
	entry, ok := value.(*jsv.Object)
	if !ok {
		return false
	}
	for _, field := range []string{"ruleId", "file", "fingerprint"} {
		if _, ok := entry.String(field); !ok {
			return false
		}
	}
	_, ok = entry.Number("count")
	return ok
}

func sectionEntries(document *jsv.Object, section string) []*jsv.Object {
	found := document.Object("pillars").Object(section)
	if found == nil {
		return nil
	}
	items, _ := found.Array("findings")
	entries := make([]*jsv.Object, len(items))
	for index, item := range items {
		entries[index], _ = item.(*jsv.Object)
	}
	return entries
}

// recordedEntries are the entries that judge a pillar's findings, with those of rules that moved to it from another
// pillar while it has no section of its own, or always when the pillar's section is refreshed.
func recordedEntries(document *jsv.Object, pillar string, refresh bool) []*jsv.Object {
	var entries []*jsv.Object
	for _, entry := range sectionEntries(document, pillar) {
		if owner := lwconfig.PillarOfRule(entry.Str("ruleId")); owner == "" || owner == pillar {
			entries = append(entries, entry)
		}
	}
	pillars := document.Object("pillars")
	if !refresh && pillars.Has(pillar) {
		return entries
	}
	for _, section := range pillars.Keys() {
		if section == pillar {
			continue
		}
		for _, entry := range sectionEntries(document, section) {
			if lwconfig.PillarOfRule(entry.Str("ruleId")) == pillar {
				entries = append(entries, entry)
			}
		}
	}
	return entries
}

// baselineKey is BaselineEntry.
type baselineKey struct{ ruleID, file, fingerprint string }

func (key baselineKey) text() string {
	return key.ruleID + "\x00" + key.file + "\x00" + key.fingerprint
}

func entryKey(entry *jsv.Object) baselineKey {
	return baselineKey{entry.Str("ruleId"), entry.Str("file"), entry.Str("fingerprint")}
}

func contextKeyText(ruleID, file, context string) string {
	return ruleID + "\x00" + file + "\x00context\x00" + context
}

func recordedContexts(entry *jsv.Object) []string {
	var contexts []string
	list, _ := entry.Array("contexts")
	for _, item := range list {
		if context, ok := item.(string); ok {
			contexts = append(contexts, context)
		}
	}
	if single, ok := entry.String("context"); ok && !slices.Contains(contexts, single) {
		contexts = append(contexts, single)
	}
	return contexts
}

func stringValues(values []string) []any {
	list := make([]any, len(values))
	for index, value := range values {
		list[index] = value
	}
	return list
}

// currentShape is a kept row with an older single `context` moved into `contexts`.
func currentShape(entry *jsv.Object) *jsv.Object {
	row := entry.Clone()
	row.Delete("context")
	if contexts := recordedContexts(entry); len(contexts) > 0 {
		slices.SortFunc(contexts, jskit.CompareStrings)
		row.Set("contexts", stringValues(contexts))
	}
	return row
}

// findingKey is FindingKey.
type findingKey struct {
	key     baselineKey
	legacy  []baselineKey
	context string
}

func withoutSuffix(id string) string {
	cut := strings.LastIndexByte(id, '-')
	if cut < 0 || cut == len(id)-1 || strings.Trim(id[cut+1:], "0123456789") != "" {
		return id
	}
	return id[:cut]
}

// findingKeys is createFindingKeys applied to findings.
func (c *Context) findingKeys(baselineFile string, scan baselineScan, findings []*jsv.Object) []findingKey {
	baseDirectory := c.Env.Path.Dirname(baselineFile)
	legacyRoot := ""
	if resolved := c.Env.Resolve(scan.idRoot); resolved != baseDirectory {
		legacyRoot = resolved
	}
	located := make([]*jsv.Object, len(findings))
	for index, finding := range findings {
		entry := jsv.NewObject()
		for _, name := range []string{"ruleId", "line", "target", "file"} {
			entry.Set(name, finding.Get(name))
		}
		if file, ok := finding.String("file"); ok {
			entry.Set("file", scan.absoluteFileOf(file))
		}
		located[index] = entry
	}
	// Source-independent findings use their reported ids.
	baseIDs := func(root string, normalizedLine func(string, jsv.Value) (string, bool)) []string {
		ids := c.Env.FindingBaseIDs(located, root, normalizedLine)
		for index, finding := range findings {
			if _, ok := finding.String("file"); !ok {
				ids[index] = withoutSuffix(finding.Str("id"))
			}
		}
		return ids
	}
	fingerprints := baseIDs(baseDirectory, c.normalizedBaselineLines(located))
	exact := baseIDs(baseDirectory, nil)
	legacy := exact
	if legacyRoot != "" {
		legacy = baseIDs(legacyRoot, nil)
	}
	contexts := c.baselineContexts(located)
	keys := make([]findingKey, len(findings))
	for index, finding := range findings {
		reportedID := withoutSuffix(finding.Str("id"))
		file, isText := finding.String("file")
		line, _ := finding.Number("line")
		sourceLine := isText && line > 0
		// With no row text, two file-level findings can only be distinguished by their reported ids.
		useReportedID := !sourceLine && legacyRoot == ""
		absolute, _ := located[index].String("file")
		key := baselineKey{ruleID: finding.Str("ruleId"), fingerprint: fingerprints[index]}
		if isText {
			file = c.Env.RelativePosix(baseDirectory, absolute)
			key.file = file
		}
		var aliases []string
		if useReportedID {
			key.fingerprint = reportedID
		} else {
			aliases = []string{exact[index], legacy[index]}
		}
		if !sourceLine {
			aliases = append(aliases, reportedID)
		}
		keys[index].key = key
		seen := map[string]bool{key.fingerprint: true}
		for _, alias := range aliases {
			if !seen[alias] {
				seen[alias] = true
				keys[index].legacy = append(keys[index].legacy, baselineKey{key.ruleID, key.file, alias})
			}
		}
		if isText {
			keys[index].context = contexts(absolute, finding)
		}
	}
	return keys
}

// matchBaseline is matchRecordedEntries: the findings no entry accounts for, and the recorded copies per entry key
// that no finding claimed.
func matchBaseline(document *jsv.Object, pillar string, findings []*jsv.Object, keys []findingKey) ([]*jsv.Object, map[string]float64) {
	entries := recordedEntries(document, pillar, false)
	remaining := map[string]float64{}
	byContext := map[string][]string{}
	for _, entry := range entries {
		key := entryKey(entry)
		for _, context := range recordedContexts(entry) {
			index := contextKeyText(key.ruleID, key.file, context)
			byContext[index] = append(byContext[index], key.text())
		}
		if count, ok := entry.Number("count"); ok && count == math.Trunc(count) && count > 0 && !math.IsInf(count, 0) {
			remaining[key.text()] += count
		}
	}
	claim := func(text string) bool {
		if remaining[text] <= 0 {
			return false
		}
		remaining[text]--
		return true
	}
	// Primary fingerprints claim their entries first so the context fallback never takes an entry another finding
	// matches exactly.
	var unmatched []int
	for index := range findings {
		key := keys[index]
		if !claim(key.key.text()) && !slices.ContainsFunc(key.legacy, func(legacy baselineKey) bool { return claim(legacy.text()) }) {
			unmatched = append(unmatched, index)
		}
	}
	fresh := []*jsv.Object{}
	for _, index := range unmatched {
		key := keys[index]
		if key.context == "" || !slices.ContainsFunc(byContext[contextKeyText(key.key.ruleID, key.key.file, key.context)], claim) {
			fresh = append(fresh, findings[index])
		}
	}
	return fresh, remaining
}

// updatedBaseline is updatedPillarBaseline: the pillar's section replaced by findings, the others kept.
func updatedBaseline(document *jsv.Object, pillar string, keys []findingKey, isOutsideScan func(baselineKey) bool) *jsv.Object {
	type row struct {
		key   baselineKey
		value *jsv.Object
	}
	rows := map[string]*row{}
	keep := func(entry *jsv.Object) {
		key := entryKey(entry)
		if existing := rows[key.text()]; existing != nil {
			existing.key, existing.value = key, currentShape(entry)
			return
		}
		rows[key.text()] = &row{key, currentShape(entry)}
	}
	for _, found := range keys {
		existing := rows[found.key.text()]
		if existing == nil {
			entry := jsv.NewObject()
			entry.Set("ruleId", found.key.ruleID)
			entry.Set("file", found.key.file)
			entry.Set("fingerprint", found.key.fingerprint)
			entry.Set("count", float64(0))
			existing = &row{found.key, entry}
			rows[found.key.text()] = existing
		}
		count, _ := existing.value.Number("count")
		existing.value.Set("count", count+1)
		if found.context != "" {
			contexts := recordedContexts(existing.value)
			if !slices.Contains(contexts, found.context) {
				contexts = append(contexts, found.context)
				slices.SortFunc(contexts, jskit.CompareStrings)
				existing.value.Set("contexts", stringValues(contexts))
			}
		}
	}
	pillars := jsv.NewObject()
	if document != nil {
		for _, entry := range recordedEntries(document, pillar, true) {
			key := entryKey(entry)
			if isOutsideScan(key) && rows[key.text()] == nil {
				keep(entry)
			}
		}
		// Only the new owner can tell whether a moved entry was in scope for its refresh.
		for _, entry := range sectionEntries(document, pillar) {
			if owner := lwconfig.PillarOfRule(entry.Str("ruleId")); owner != "" && owner != pillar {
				keep(entry)
			}
		}
		pillars = document.Object("pillars").Clone()
	}
	sorted := make([]*row, 0, len(rows))
	for _, entry := range rows {
		sorted = append(sorted, entry)
	}
	slices.SortFunc(sorted, func(left, right *row) int {
		if order := jskit.CompareStrings(left.key.ruleID, right.key.ruleID); order != 0 {
			return order
		}
		if order := jskit.CompareStrings(left.key.file, right.key.file); order != 0 {
			return order
		}
		return jskit.CompareStrings(left.key.fingerprint, right.key.fingerprint)
	})
	values := make([]any, len(sorted))
	for index, entry := range sorted {
		values[index] = entry.value
	}
	section := jsv.NewObject()
	section.Set("findings", values)
	pillars.Set(pillar, section)
	names := pillars.Keys()
	slices.SortFunc(names, jskit.CompareStrings)
	ordered := jsv.NewObject()
	for _, name := range names {
		kept, _ := pillars.Get(name).(*jsv.Object)
		if items, ok := kept.Array("findings"); ok && name != pillar {
			others := []any{}
			for _, item := range items {
				if entry, ok := item.(*jsv.Object); ok && lwconfig.PillarOfRule(entry.Str("ruleId")) != pillar {
					others = append(others, entry)
				}
			}
			kept = kept.Clone()
			kept.Set("findings", others)
		}
		ordered.Set(name, kept)
	}
	updated := jsv.NewObject()
	updated.Set("version", float64(baselineVersion))
	updated.Set("pillars", ordered)
	return updated
}

// insideOrEqual is isPathInsideOrEqual.
func (c *Context) insideOrEqual(parent, child string) bool {
	relative := c.Env.Path.Relative(c.Env.Cwd, parent, child)
	separator := "/"
	if c.Env.Path.IsWindows() {
		separator = `\`
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+separator) && !filepath.IsAbs(relative)
}

// limitedToPaths reports scanned files or folders none of which holds the baseline's folder.
func (c *Context) limitedToPaths(baselineFile string, paths []string) bool {
	directory := c.Env.Path.Dirname(baselineFile)
	return len(paths) > 0 && !slices.ContainsFunc(paths, func(scanned string) bool { return c.insideOrEqual(scanned, directory) })
}

// outsideScan is createOutsideScan: whether a recorded entry lies outside what this scan could report.
func (c *Context) outsideScan(baselineFile string, scan baselineScan) (func(baselineKey) bool, error) {
	var workspaces []string
	if len(scan.workspaces) > 0 {
		root := c.Env.Resolve(scan.projectRoot)
		folders, err := workspace.SelectedDirectories(root, scan.workspaces)
		if err != nil {
			return nil, unsupported("workspaces a baseline cannot read (%v)", err)
		}
		workspaces = []string{}
		for _, folder := range folders {
			workspaces = append(workspaces, c.Env.Resolve(root, folder))
		}
	}
	var scanned []string
	if c.limitedToPaths(baselineFile, scan.scannedPaths) {
		scanned = scan.scannedPaths
	}
	// Declarative imports have low impact regardless of their configured warning level.
	impacts := finish.ImpactByRule(scan.pillar)
	projectRules := map[string]bool{}
	for _, projectRule := range scan.projectRules {
		projectRules[projectRule.RuleID] = true
	}
	baseDirectory := c.Env.Path.Dirname(baselineFile)
	inAny := func(directories []string, file string) bool {
		return slices.ContainsFunc(directories, func(directory string) bool {
			return c.insideOrEqual(directory, c.Env.Path.Resolve(c.Env.Cwd, baseDirectory, file))
		})
	}
	return func(entry baselineKey) bool {
		if slices.Contains(scan.ignoredRules, entry.ruleID) {
			return true
		}
		if scan.minImpact != "" {
			level := impacts[entry.ruleID]
			if projectRules[entry.ruleID] {
				level = "low"
			}
			if finish.ImpactRank(level) < finish.ImpactRank(scan.minImpact) {
				return true
			}
		}
		return (workspaces != nil && !inAny(workspaces, entry.file)) || (scanned != nil && !inAny(scanned, entry.file))
	}, nil
}

// baselineClaim is the file a baseline is written to and the claim that guards it.
func baselineClaim(file string) (string, string, error) {
	target, err := fixwrite.RealTarget(file)
	if err != nil {
		return "", "", err
	}
	key := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		key = jskit.ToLowerCase(key)
	}
	sum := sha256.Sum256([]byte(key))
	return target, filepath.Join(filepath.Dir(target), ".loadwise-"+hex.EncodeToString(sum[:])+".reversal-active.lock"), nil
}

// claimOwner is the name Node's withFileClaim reads to tell whether the claiming process still runs.
func claimOwner() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(random[:])
	return fmt.Sprintf("%d-%s-%s-%s-%s-%s.lock", os.Getpid(), id[:8], id[8:12], id[12:16], id[16:20], id[20:]), nil
}

// refreshBaseline is refreshBaseline: it reads the latest document and replaces it under the file's claim.
func refreshBaseline(file string, update func(*jsv.Object) *jsv.Object) error {
	target, claim, err := baselineClaim(file)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o777); err != nil {
		return err
	}
	owner, err := claimOwner()
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		handle, err := os.OpenFile(claim, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, err = handle.WriteString(owner)
			err = errors.Join(err, handle.Close())
			if err == nil {
				break
			}
			return errors.Join(err, os.Remove(claim))
		}
		if !errors.Is(err, iofs.ErrExist) || attempt >= len(baselineLockDelays) {
			return err
		}
		time.Sleep(baselineLockDelays[attempt] * time.Millisecond)
	}
	defer os.Remove(claim)
	document, err := readBaseline(target)
	if err != nil {
		return err
	}
	return fixwrite.WriteFileAtomic(target, jsv.MustStringify(update(document), 2)+"\n", nil)
}
