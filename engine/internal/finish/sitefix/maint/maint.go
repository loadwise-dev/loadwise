// Package maint builds the maintainability site fixes. Builders work on the parsed files the scan already holds; only a
// rewritten text is parsed again, and the builders that ask the type checker check the file alone against the bundled
// standard library.
// Findings of different files are built concurrently; the findings of one file are built in order on one goroutine,
// since they share that file's isolated checker.
package maint

import (
	"cmp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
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
}

// Project is the read-only project access of the builders: the directory listing, the nearest tsconfig's options
// and the file listing the JavaScript takes from the disk.
type Project interface {
	// Root is the resolved project root (path.resolve(root)).
	Root() string
	// ReadFile reads a project-relative file as UTF-8 text (fs.readFileSync); false when unreadable.
	ReadFile(file string) (string, bool)
	// ReadDir lists the entry names of a project-relative directory (fs.readdirSync); false when unreadable.
	ReadDir(dir string) ([]string, bool)
	// CompilerOptions returns the options of the file's tsconfig for the absolute file name; nil for none.
	CompilerOptions(absolute string) *core.CompilerOptions
	// ListFiles returns the project-relative files; false when the listing skipped a file (coverage.skippedFiles),
	// which makes the fix give up.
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
	// probes is options.FS for test-path classification.
	probes vfs.FS
	// reportedUnusedImports is load.reportedUnusedImports: nil when no selection is set.
	reportedUnusedImports map[string]bool
	files                 *sync.Map // file name -> *fileState
	project               *projectState
	// createdModules is load.createdModules: the modules fixes of this run create, in the order of their findings.
	createdModules []string
	// claimFolders are the folders whose created modules this attempt asked for (attempt).
	claimFolders []string
	// earlyBuilds waits for the fixes startBuilds began, by the finding each was built for.
	earlyBuilds func() map[*jsv.Object]*fixBuild
	// limited are the files with more findings than one run builds fixes for, in the order of their findings.
	limited *jskit.Set[string]
}

// claimedIn are the names of the modules created so far directly in the folder.
func (r *run) claimedIn(folder string) []string {
	r.claimFolders = append(r.claimFolders, folder)
	return claimedModuleNames(folder, r.createdModules)
}

// attempt is the run for building one finding beside others: it shares the files and the project's answers, which are
// safe to use together, and keeps what it asked about created modules to itself.
func (r *run) attempt() *run {
	alone := *r
	alone.claimFolders = nil
	return &alone
}

// Fixes of these rules can create a module, and duplicate-implementation names a new one after those created before:
// what they create is settled in the JavaScript order.
var moduleCreatingRules = map[string]bool{"duplicate-implementation": true, "large-module": true}

// Builders returns the ported builders, keyed by rule, for findings built without a scan's options.
func Builders() sitefix.Registry {
	return newRun(nil, Options{}).registry()
}

// AllJavaScriptRules lists every rule with a JavaScript maintainability fix builder, in registry order.
func AllJavaScriptRules() []string {
	return append([]string(nil), tables().FixRuleIDs...)
}

func newRun(load sitefix.Loader, options Options) *run {
	r := &run{load: load, options: options, comments: sitefix.NewComments(), files: &sync.Map{}, project: &projectState{},
		limited:     jskit.NewSet[string](),
		earlyBuilds: func() map[*jsv.Object]*fixBuild { return nil }}
	if options.FS != nil {
		scan := &rule.Scan{CurrentDirectory: system.CurrentDirectory(options.FS), SharesDiskAnswers: true}
		r.probes = probeFS{FS: options.FS, scan: scan}
	}
	return r
}

// probeFS names a scan of this run, so that what a classification works out from the disk, such as the folders the
// workspace patterns name, answers for every file.
type probeFS struct {
	vfs.FS
	scan *rule.Scan
}

func (probes probeFS) LoadwiseScan() *rule.Scan { return probes.scan }

func (probes probeFS) ReadFileBytes(path string) ([]byte, bool) {
	return rule.ReadFileBytes(probes.FS, path)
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
// over the combined result. It returns what it has to say on stderr, as AttachSource does.
func Attach(findings []*jsv.Object, load sitefix.Loader, options Options) string {
	return Prepare(findings, load, options).Attach(findings)
}

// Prepared is an Attach whose work runs while the caller settles which findings to report.
type Prepared struct{ run *run }

// Prepare starts building the fixes of the findings. It reads the findings before it returns, so the caller may change
// them and attach the fixes of fewer.
func Prepare(findings []*jsv.Object, load sitefix.Loader, options Options) Prepared {
	r := newRun(load, options)
	r.startMethodSearch(findings)
	r.startBuilds(findings)
	return Prepared{run: r}
}

// Attach is the package's Attach for the findings to report.
func (prepared Prepared) Attach(findings []*jsv.Object) string {
	prepared.run.attach(findings).DropConflicting(findings)
	var stderr strings.Builder
	for _, file := range prepared.run.limited.Values() {
		stderr.WriteString(sitefix.LimitNote(file))
	}
	return stderr.String()
}

// AttachPorted builds the ported fixes and returns the comment anchors the fixes remembered, for
// dropConflictingComments.
func AttachPorted(findings []*jsv.Object, load sitefix.Loader, options Options) *sitefix.Comments {
	return Prepare(findings, load, options).run.attach(findings)
}

func (r *run) attach(findings []*jsv.Object) *sitefix.Comments {
	r.selectImports(findings)
	builders := r.registry()
	early := r.earlyBuilds()
	// The ordering only matters for builders that create or claim module names. Those findings are built as if they were
	// the only one, then settled in order. Every other builder is independent of the others.
	var builds, missing []*fixBuild
	attempts := map[string]int{}
	for _, finding := range mostRelatedFirst(findings) {
		if jsv.Truthy(finding.Get("fix")) || builders[finding.Str("ruleId")] == nil {
			continue
		}
		build := &fixBuild{finding: finding, createsModule: moduleCreatingRules[finding.Str("ruleId")]}
		if !build.createsModule {
			file, ok := finding.Get("file").(string)
			if !ok {
				continue
			}
			if attempts[file] == sitefix.MaxFixesPerFile {
				r.limited.Add(file)
				continue
			}
			attempts[file]++
		}
		// Whether a finding is contextual is the one thing builders read that is settled after Prepare.
		if known := early[finding]; known != nil && isContextual(known.finding) == isContextual(finding) {
			build.fix, build.claimFolders = known.fix, known.claimFolders
		} else {
			missing = append(missing, build)
		}
		builds = append(builds, build)
	}
	r.buildFixes(missing, builders)
	for _, build := range builds {
		// A module an earlier fix creates in a folder this one looked at can change the name it chose.
		if slices.ContainsFunc(build.claimFolders, func(folder string) bool {
			return len(claimedModuleNames(folder, r.createdModules)) > 0
		}) {
			r.buildModuleFix(build)
		}
		if build.fix == nil {
			continue
		}
		build.finding.Set("fix", build.fix)
		if build.createsModule {
			r.createdModules = append(r.createdModules, createdFiles(build.fix)...)
		}
	}
	// Nothing of this call reads the project after it returned.
	if searched := r.project.parameters.searched; searched != nil {
		<-searched
	}
	return r.comments
}

// fixBuild is a finding with the fix built for it. A finding of moduleCreatingRules also has the folders whose created
// modules its builder asked for.
type fixBuild struct {
	finding       *jsv.Object
	createsModule bool
	fix           *jsv.Object
	claimFolders  []string
}

func isContextual(finding *jsv.Object) bool { return jsv.Truthy(finding.Get("contextualReason")) }

func mostRelatedFirst(findings []*jsv.Object) []*jsv.Object {
	ordered := slices.Clone(findings)
	jskit.SortStable(ordered, func(left, right *jsv.Object) int { return relatedCount(right) - relatedCount(left) })
	return ordered
}

// startBuilds builds the fixes of the findings beside the caller, from copies, because the caller goes on adding to the
// findings. A selection of imports names them by ids the findings do not have yet, so those runs build in attach.
func (r *run) startBuilds(findings []*jsv.Object) {
	if r.options.ImportSelection != nil || r.options.ImportSelectionAll {
		return
	}
	builders := r.registry()
	early := map[*jsv.Object]*fixBuild{}
	var builds []*fixBuild
	attempts := map[string]int{}
	for _, finding := range mostRelatedFirst(findings) {
		ruleID, file := finding.Str("ruleId"), finding.Str("file")
		if jsv.Truthy(finding.Get("fix")) || builders[ruleID] == nil || attempts[file] == sitefix.MaxFixesPerFile {
			continue
		}
		attempts[file]++
		build := &fixBuild{finding: finding.Clone(), createsModule: moduleCreatingRules[ruleID]}
		early[finding] = build
		builds = append(builds, build)
	}
	building := &parallel.Group{}
	r.earlyBuilds = func() map[*jsv.Object]*fixBuild {
		building.Wait()
		return early
	}
	building.Go(func() { r.buildFixes(builds, builders) })
}

// buildFixes builds the fixes concurrently. The findings of a file are one group, because its builders share what they
// keep about the file; the module builders keep nothing there but what is read once, so they run beside the group.
func (r *run) buildFixes(builds []*fixBuild, builders sitefix.Registry) {
	var modules []*fixBuild
	var groups []*fileBuilds
	byFile := map[string]*fileBuilds{}
	for _, build := range builds {
		if build.createsModule {
			modules = append(modules, build)
			continue
		}
		file := build.finding.Str("file")
		group := byFile[file]
		if group == nil {
			group = &fileBuilds{file: file}
			byFile[file] = group
			groups = append(groups, group)
		}
		group.builds = append(group.builds, build)
	}
	if len(groups) > 1 {
		// The largest files start first.
		parallelEach(len(groups), func(index int) { groups[index].weight = r.groupWeight(groups[index]) })
		slices.SortStableFunc(groups, func(left, right *fileBuilds) int { return cmp.Compare(right.weight, left.weight) })
	}
	parallelEach(len(groups)+len(modules), func(index int) {
		if index >= len(groups) {
			r.buildModuleFix(modules[index-len(groups)])
			return
		}
		for _, build := range groups[index].builds {
			build.fix = r.safeBuildFix(build.finding, builders)
		}
	})
}

// fileBuilds are the fixes to build for one file's findings.
type fileBuilds struct {
	file   string
	builds []*fixBuild
	weight int64
}

func (r *run) buildModuleFix(build *fixBuild) {
	alone := r.attempt()
	build.fix = alone.safeBuildFix(build.finding, alone.registry())
	build.claimFolders = alone.claimFolders
}

// createdFiles are the modules a fix creates.
func createdFiles(fix *jsv.Object) []string {
	var files []string
	changes, _ := fix.Array("changes")
	for _, item := range changes {
		if change, ok := item.(*jsv.Object); ok && change.Get("create") == true {
			files = append(files, change.Str("file"))
		}
	}
	return files
}

// groupWeight is the number of findings times the file size.
func (r *run) groupWeight(group *fileBuilds) int64 {
	weight := int64(len(group.builds))
	if r.options.FS == nil || r.options.Project == nil {
		return weight
	}
	fullPath := r.paths().Resolve(r.options.Project.Root(), r.options.Project.Root(), group.file)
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
	parallel.For(count, runtime.GOMAXPROCS(0), work)
}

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
	changes, commentRow, ok := r.collectChanges(finding, name, result, input)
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
	if file == nil || file.Source == nil || !lineOK || !columnOK || !(line >= 1 && int(line) <= len(file.LineStarts)) || column < 1 {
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
func (r *run) collectChanges(finding *jsv.Object, name string, result *sitefix.Result, input sitefix.Input) ([]sitefix.Change, int, bool) {
	comments, entry, offset := !r.options.NoComments, input.File, input.Offset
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
