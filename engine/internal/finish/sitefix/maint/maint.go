// Package maint builds the maintainability site fixes: the Go side of lib/maintainability/cli/site-fix.ts and the
// builders under lib/maintainability/site-fixes. Builders work on the parsed files the scan already holds; only a
// rewritten text is parsed again, and the builders that ask the type checker check the file alone against the bundled
// standard library, as isolated-program.ts does.
//
// Findings of different files are built concurrently; the findings of one file are built in order on one goroutine,
// since they share that file's isolated checker.
package maint

import (
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Options are the attachSiteFixes options of an ordinary scan, plus the project access the builders need, which the
// JavaScript reads from disk.
type Options struct {
	// NoComments is `comments: false`: no why-comment above the fixed statement.
	NoComments bool
	// ImportSelection is `importSelection`: nil when unset; ImportSelectionAll is the string 'all'.
	ImportSelection    map[string]bool
	ImportSelectionAll bool
	// StrictnessPreview is `strictnessPreview`: preview turning on tsconfig `strict`, which typechecks the project twice.
	StrictnessPreview bool
	// IdentifierIndex, IdentifierWitnesses and ProjectFiles are the scan's preview inputs; nil when undefined.
	IdentifierIndex     map[string]string
	IdentifierWitnesses map[string][]string
	ProjectFiles        []string
	// Project answers what the builders read from the project beyond source files. The JavaScript reads it from
	// disk; without it the builders see no tsconfig, so fixes match only for projects without one that matters.
	Project Project
	// Paths is the node:path flavor of the platform the JavaScript would run on; nil picks the host's.
	Paths *nodepath.Flavor
	// FS is the disk the JavaScript builders probe beyond the project listing: project markers, test-path
	// classification and the exported helpers duplicate-implementation looks for. Without it duplicate-implementation
	// findings are undecided.
	FS vfs.FS
	// Boundaries are the folder rules (`boundaries`) that apply to imports a fix introduces.
	Boundaries []model.FolderBoundary
	// Undecided is called, possibly from several goroutines, for a finding only the JavaScript builder can decide; the
	// finding gets no fix. That is a fix that would write a checker-printed union type (TypeScript lists union members
	// in type-id order and typescript-go in its own), or a duplicate-implementation fix whose checker typescript-go
	// would build from other files than TypeScript. Only with Undecided set does Attach run the builders that can print
	// such a type (ExtractionBuilders).
	Undecided func(finding *jsv.Object)
	// Stop, when set and true, ends the run before its next build: a caller that falls back on any undecided finding
	// needs no further fixes.
	Stop func() bool
}

// undecidedTypeOrder is the panic value a builder raises when only the JavaScript builder can decide its fix.
type undecidedTypeOrder struct{}

// Project is the read-only project access of the builders: the directory listing, the nearest tsconfig's options
// and the file listing the JavaScript takes from the disk.
type Project interface {
	// Root is the resolved project root (path.resolve(root)).
	Root() string
	// ReadFile reads a project-relative file as UTF-8 text (fs.readFileSync); false when unreadable.
	ReadFile(file string) (string, bool)
	// ReadDir lists the entry names of a project-relative directory (fs.readdirSync); false when unreadable.
	ReadDir(dir string) ([]string, bool)
	// CompilerOptions is project-options.ts projectOptions: createResolver(root, [file]).optionsFor(file) for the
	// absolute file name; nil for none.
	CompilerOptions(absolute string) *core.CompilerOptions
	// ListFiles is listFiles(projectRoot) of lib/maintainability/cli/inputs.ts, project-relative; false when the
	// listing skipped a file (coverage.skippedFiles), which makes the JavaScript give up.
	ListFiles() ([]string, bool)
}

// Hunks longer than this stop being a readable inline fix; the rule example is shown instead.
const (
	maxHunkLines              = 14
	maxReviewedDuplicateLines = 30
	hunkJoinDistance          = 3
)

// run is one attachSiteFixes call: the loader, the options and what builders share across findings.
type run struct {
	load     sitefix.Loader
	options  Options
	comments *sitefix.Comments
	// reportedUnusedImports is load.reportedUnusedImports: nil when no selection is set.
	reportedUnusedImports map[string]bool
	files                 sync.Map // file name -> *fileState
	project               projectState
	// createdModules is load.createdModules: the modules fixes of this run create, in the order they were built.
	createdModules      []string
	createdModulesMutex sync.Mutex
}

func (r *run) claimedModules() []string {
	r.createdModulesMutex.Lock()
	defer r.createdModulesMutex.Unlock()
	return append([]string(nil), r.createdModules...)
}

// Fixes of these rules can create a module, and duplicate-implementation names a new one after those created before:
// their findings are built in the JavaScript order, before all others.
var moduleCreatingRules = map[string]bool{"duplicate-implementation": true, "large-module": true}

// Builders returns the ported builders, keyed by rule, for findings built without a scan's options.
func Builders() sitefix.Registry {
	return newRun(nil, Options{}).registry()
}

// ExtractionBuilders are deep-control-flow and high-branch-complexity, which Attach runs only with Options.Undecided:
// an extracted TypeScript parameter whose type is a union could list its members in another order than the JavaScript.
func ExtractionBuilders() sitefix.Registry {
	return newRun(nil, Options{}).extractionRegistry()
}

// AllJavaScriptRules lists every rule with a JavaScript maintainability fix builder, in registry order.
func AllJavaScriptRules() []string {
	return append([]string(nil), tables().FixRuleIDs...)
}

func newRun(load sitefix.Loader, options Options) *run {
	return &run{load: load, options: options, comments: sitefix.NewComments()}
}

func (r *run) paths() nodepath.Flavor {
	if r.options.Paths != nil {
		return *r.options.Paths
	}
	if runtime.GOOS == "windows" {
		return nodepath.Win32
	}
	return nodepath.Posix
}

// Attach is attachSiteFixes for the ported rules: it sets `fix` on each finding a ported builder can fix and leaves
// every other finding as it is, then drops why-comments that conflict with another fix's change. A caller that also
// runs the JavaScript builders for the remaining rules should use AttachPorted and drop conflicting comments once
// over the combined result.
func Attach(findings []*jsv.Object, load sitefix.Loader, options Options) {
	r := AttachPorted(findings, load, options)
	r.DropConflicting(findings)
}

// AttachPorted builds the ported fixes and returns the comment anchors the fixes remembered, for
// dropConflictingComments.
func AttachPorted(findings []*jsv.Object, load sitefix.Loader, options Options) *sitefix.Comments {
	r := newRun(load, options)
	r.selectImports(findings)
	builders := r.registry()
	ordered := append([]*jsv.Object(nil), findings...)
	jskit.SortStable(ordered, func(left, right *jsv.Object) int { return relatedCount(right) - relatedCount(left) })

	// The ordering only matters for builders that create or claim module names, which run first; every other builder
	// is independent of the others, so findings group by file and the files build concurrently.
	var groups [][]*jsv.Object
	byFile := map[string]int{}
	r.preloadModuleFiles(ordered, builders)
	for _, finding := range ordered {
		if jsv.Truthy(finding.Get("fix")) || builders[finding.Str("ruleId")] == nil || !moduleCreatingRules[finding.Str("ruleId")] {
			continue
		}
		if r.stopped() {
			return r.comments
		}
		if fix := r.safeBuildFix(finding, builders); fix != nil {
			finding.Set("fix", fix)
		}
	}
	for _, finding := range ordered {
		if jsv.Truthy(finding.Get("fix")) || builders[finding.Str("ruleId")] == nil || moduleCreatingRules[finding.Str("ruleId")] {
			continue
		}
		file, ok := finding.Get("file").(string)
		if !ok {
			continue
		}
		index, seen := byFile[file]
		if !seen {
			index = len(groups)
			byFile[file] = index
			groups = append(groups, nil)
		}
		if len(groups[index]) < sitefix.MaxFixesPerFile {
			groups[index] = append(groups[index], finding)
		}
	}
	if len(groups) > 1 {
		weights := make([]int64, len(groups))
		parallelEach(len(groups), func(i int) { weights[i] = r.groupWeight(groups[i]) })
		order := make([]int, len(groups))
		for i := range order {
			order[i] = i
		}
		jskit.SortStable(order, func(left, right int) int {
			if weights[left] == weights[right] {
				return 0
			}
			if weights[left] > weights[right] {
				return -1
			}
			return 1
		})
		sorted := make([][]*jsv.Object, len(groups))
		for i, idx := range order {
			sorted[i] = groups[idx]
		}
		groups = sorted
	}
	work := make(chan []*jsv.Object)
	var wait sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(groups)) {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for group := range work {
				for _, finding := range group {
					if r.stopped() {
						break
					}
					if fix := r.safeBuildFix(finding, builders); fix != nil {
						finding.Set("fix", fix)
					}
				}
			}
		}()
	}
	for _, group := range groups {
		work <- group
	}
	close(work)
	wait.Wait()
	return r.comments
}

// preloadModuleFiles loads and parses the files of the module-creating findings concurrently. Those findings build one
// after another, so without this each waits for its own file to be read and parsed; a load is cached per name, so the
// builders see the same files either way.
func (r *run) preloadModuleFiles(ordered []*jsv.Object, builders sitefix.Registry) {
	var names []string
	seen := map[string]bool{}
	for _, finding := range ordered {
		ruleID := finding.Str("ruleId")
		if jsv.Truthy(finding.Get("fix")) || builders[ruleID] == nil || !moduleCreatingRules[ruleID] {
			continue
		}
		if name, ok := finding.Get("file").(string); ok && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	parallelEach(len(names), func(i int) { r.load.Load(names[i]) })
}

// groupWeight is the number of findings times the file size, so the largest files start first.
func (r *run) groupWeight(group []*jsv.Object) int64 {
	weight := int64(len(group))
	if r.options.FS == nil || r.options.Project == nil || len(group) == 0 {
		return weight
	}
	file, ok := group[0].Get("file").(string)
	if !ok {
		return weight
	}
	fullPath := r.paths().Resolve(r.options.Project.Root(), r.options.Project.Root(), file)
	normalized := r.paths().ToPosix(fullPath)
	if tspath.IsRootedDiskPath(normalized) {
		if info := r.options.FS.Stat(normalized); info != nil && info.Size() > 0 {
			weight *= info.Size()
		}
	}
	return weight
}

// parallelEach runs work(0..count-1) on up to GOMAXPROCS goroutines and returns when all are done.
func parallelEach(count int, work func(index int)) {
	if count <= 1 {
		for i := range count {
			work(i)
		}
		return
	}
	var next atomic.Int64
	var wait sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), count) {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= count {
					return
				}
				work(i)
			}
		}()
	}
	wait.Wait()
}

func (r *run) stopped() bool { return r.options.Stop != nil && r.options.Stop() }

func relatedCount(finding *jsv.Object) int {
	related, _ := finding.Array("related")
	return len(related)
}

func (r *run) selectImports(findings []*jsv.Object) {
	if r.options.ImportSelection == nil && !r.options.ImportSelectionAll {
		return
	}
	r.reportedUnusedImports = map[string]bool{}
	for _, finding := range findings {
		if finding.Str("ruleId") != "unused-import" {
			continue
		}
		if !r.options.ImportSelectionAll {
			id, _ := finding.Get("id").(string)
			if id == "" || !r.options.ImportSelection[id] {
				continue
			}
		}
		r.reportedUnusedImports[templateValue(finding.Get("file"))+":"+templateValue(finding.Get("line"))+":"+
			templateValue(finding.Get("column"))] = true
	}
}

// templateValue is `${value}` for the values a finding's location holds.
func templateValue(value jsv.Value) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return jskit.NumberToString(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case nil:
		return "null"
	}
	return "undefined"
}

// safeBuildFix is buildFix inside the JavaScript try/catch: a builder bug never hides the finding itself.
func (r *run) safeBuildFix(finding *jsv.Object, builders sitefix.Registry) (fix *jsv.Object) {
	defer func() {
		if value := recover(); value != nil {
			fix = nil
			if _, thrown := value.(jsThrow); thrown {
				return
			}
			if _, undecided := value.(undecidedTypeOrder); undecided {
				if r.options.Undecided != nil {
					r.options.Undecided(finding)
				}
				return
			}
			if sitefix.PanicHook != nil {
				sitefix.PanicHook(finding, value)
			}
		}
	}()
	return r.buildFix(finding, builders)
}

func (r *run) buildFix(finding *jsv.Object, builders sitefix.Registry) *jsv.Object {
	name, ok := finding.Get("file").(string)
	if !ok {
		return nil
	}
	ruleID := finding.Str("ruleId")
	build := builders[ruleID]
	if build == nil {
		return nil
	}
	input, ok := r.builderInputFor(finding, name)
	if !ok {
		return nil
	}
	result := build(input)
	if result == nil {
		return nil
	}
	changes, commentRow, ok := r.collectChanges(finding, name, result, !r.options.NoComments, input.File, input.Offset)
	if !ok {
		return nil
	}
	unchanged := true
	for _, change := range changes {
		if change.Before != change.After {
			unchanged = false
			break
		}
	}
	if len(changes) == 0 || unchanged {
		return nil
	}
	if result.CreatedModule != nil {
		changes = append(changes, sitefix.Change{File: result.CreatedModule.File, Line: 1, After: result.CreatedModule.Text, Create: true})
	}
	fix := sitefix.NewFix(changes, result)
	if commentRow >= 0 {
		r.comments.Remember(fix, name, commentRow)
	}
	if result.CreatedModule != nil {
		r.createdModulesMutex.Lock()
		r.createdModules = append(r.createdModules, result.CreatedModule.File)
		r.createdModulesMutex.Unlock()
	}
	sitefix.ApplySafetyTier(ruleID, fix)
	return fix
}

// builderInputFor is the loaded file and syntax node a builder works on, found from the finding's line and column.
func (r *run) builderInputFor(finding *jsv.Object, name string) (sitefix.Input, bool) {
	file := r.load.Load(name)
	line, lineOK := finding.Number("line")
	column, columnOK := finding.Number("column")
	// The strictness preview edits the tsconfig text, which has no syntax tree here.
	if file != nil && finding.Str("ruleId") == strictnessRule {
		return sitefix.Input{Finding: finding, File: file, Load: r.load}, true
	}
	if file == nil || file.Source == nil || !lineOK || !columnOK || !(line >= 1 && int(line) <= len(file.LineStarts)) {
		return sitefix.Input{}, false
	}
	if line != float64(int(line)) || column != float64(int(column)) {
		return sitefix.Input{}, false
	}
	offset := sitefix.OffsetAt(file, int(line), int(column))
	node := innermostNodeAt(file.Source, offset)
	if node == nil {
		return sitefix.Input{}, false
	}
	return sitefix.Input{Finding: finding, Node: node, File: file, Offset: offset, Load: r.load, Comments: !r.options.NoComments}, true
}

// collectChanges returns the hunks of every file the fix touches; false when any edit is invalid or too long to
// show. commentRow is -1 when no why-comment was written.
func (r *run) collectChanges(finding *jsv.Object, name string, result *sitefix.Result, comments bool, entry *sitefix.File, offset int) ([]sitefix.Change, int, bool) {
	commentRow := -1
	var changes []sitefix.Change
	targets := result.Targets
	if targets == nil {
		targets = []sitefix.Target{{File: name, Edits: result.Edits}}
	}
	ruleID := finding.Str("ruleId")
	for _, target := range targets {
		// The JavaScript cache hands out one entry per file name, so only the finding's own name is its entry.
		ownEntry := target.File == name
		targetEntry := entry
		if !ownEntry {
			targetEntry = r.load.Load(target.File)
		}
		if targetEntry == nil || !sitefix.ValidFix(targetEntry, target.Edits) {
			return nil, -1, false
		}
		maxBeforeLines := originalLineLimit(result, target.Edits)
		edits := sitefix.HunkEdits(target.Edits)
		comment := ""
		if comments && !result.OmitWhyComment && ownEntry {
			commented := sitefix.WithWhyComment(ruleID, entry, target.Edits, offset, false)
			edits = commented.Edits
			comment = commented.Comment
			if comment != "" {
				commentRow = commented.Row
			}
		}
		for _, hunk := range sitefix.Hunks(targetEntry, edits, hunkJoinDistance) {
			codeAfter := sitefix.WithoutComment(hunk.After, comment)
			limit := maxBeforeLines
			if reviewedDuplicateRemoval(ruleID, result, hunk, codeAfter) {
				limit = maxReviewedDuplicateLines
			}
			if lineCount(hunk.Before) > limit || lineCount(codeAfter) > maxHunkLines {
				return nil, -1, false
			}
			hunk.Before = sitefix.Normalize(hunk.Before)
			hunk.After = sitefix.Normalize(hunk.After)
			changes = append(changes, hunk)
		}
	}
	return changes, commentRow, true
}

func reviewedDuplicateRemoval(ruleID string, result *sitefix.Result, hunk sitefix.Change, codeAfter string) bool {
	return result.RequiresReview && ruleID == "duplicate-implementation" &&
		(result.CreatedModule != nil || !strings.Contains(codeAfter, "\n")) &&
		jskit.Length(codeAfter) < jskit.Length(hunk.Before)
}

// originalLineLimit: an extracted declaration appears in full in the created module; a guard can consume one
// trailing jump.
func originalLineLimit(result *sitefix.Result, edits []sitefix.Edit) int {
	if result.CreatedModule != nil {
		return lineCount(result.CreatedModule.Text)
	}
	for _, edit := range edits {
		if edit.RemovesTrailingJump {
			return maxHunkLines + 1
		}
	}
	return maxHunkLines
}

// lineCount is text.split('\n').length.
func lineCount(text string) int { return strings.Count(text, "\n") + 1 }
