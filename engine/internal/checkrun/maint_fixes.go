package checkrun

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/maint"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// maintFixes is prepareScanFixes of the maintainability CLI: attachSiteFixes with the scan's preview inputs and
// boundaries. A requested fix (--fix-selection) also selects the imports to rewrite, previews strictness and shares
// the edit of a list's unused exports. prepare may run before attach, on the findings attach will choose from.
func (c *Context) maintFixes(scan *plan.MaintScan, options *fixOptions) (prepare, attach func(findings []*jsv.Object)) {
	if c.standalone != nil && c.standalone.fix != nil {
		return nil, c.standalone.maintFixScan(c.attachMaintFixes(scan, options, c.standalone.fixSelection()))
	}
	fixes := &maintFixes{context: c, scan: scan, options: options, selection: selectedFixes(c.check.FixSelection)}
	return fixes.prepare, fixes.attach
}

// attachMaintFixes attaches the edits of the findings `selection` pays for.
func (c *Context) attachMaintFixes(scan *plan.MaintScan, options *fixOptions, selection fixSelection) func(findings []*jsv.Object) {
	return (&maintFixes{context: c, scan: scan, options: options, selection: selection}).attach
}

// maintFixes are the fixes of one maintainability report.
type maintFixes struct {
	context   *Context
	scan      *plan.MaintScan
	options   *fixOptions
	selection fixSelection
	loader    *maintLoader
	prepared  *maint.Prepared
}

func (f *maintFixes) prepare(findings []*jsv.Object) {
	c, scan, selection := f.context, f.scan, f.selection
	root := c.Env.Resolve(scan.Root)
	var sessionFS vfs.FS
	if c.Session != nil {
		sessionFS = c.Session.FS()
	}
	maintFS := c.Env.FS
	if sessionFS != nil {
		maintFS = sessionFS
	}
	f.loader = newMaintLoader(c.Env.Path, root, sessionFS, c.Session)
	projectFiles := scan.ProjectFiles
	if selection.requested {
		// The private-method builder lists the files again, so new ones can still veto its rewrite.
		projectFiles = nil
	}
	prepared := maint.Prepare(findings, f.loader, maint.Options{
		ImportSelection:     selection.ids,
		ImportSelectionAll:  selection.all,
		StrictnessPreview:   selection.strictness,
		IdentifierIndex:     scan.IdentifierIndex,
		IdentifierWitnesses: scan.IdentifierWitnesses,
		ProjectFiles:        projectFiles,
		Project:             maintProject{root: root, scan: scan, options: f.options, session: c.Session, fs: sessionFS},
		Paths:               &c.Env.Path,
		FS:                  maintFS,
		Boundaries:          scan.Boundaries,
	})
	f.prepared = &prepared
}

func (f *maintFixes) attach(findings []*jsv.Object) {
	if f.prepared == nil {
		f.prepare(findings)
	}
	f.options.limitNotes = strings.TrimSuffix(f.prepared.Attach(findings), "\n")
	if f.selection.share {
		shareListRemovals(sharable(findings, f.selection), f.loader, f.selection.ids)
	}
}

// sharable are the findings whose list edits may share one change. `loadwise fix` applies a contextual finding only
// by id, so with "all" its export must not ride along on another finding's edit.
func sharable(findings []*jsv.Object, selection fixSelection) []*jsv.Object {
	if !selection.all {
		return findings
	}
	return slices.DeleteFunc(slices.Clone(findings), func(finding *jsv.Object) bool {
		return jsv.Truthy(finding.Get("contextualReason"))
	})
}

// fixSelection is the parsed --fix-selection: ids is nil for "all" and for no selection.
type fixSelection struct {
	// requested lists the project's files again, so new ones can still veto a rewrite.
	requested, all bool
	ids            map[string]bool
	// strictness previews the strict compiler options; share gives one list's unused exports one edit.
	strictness, share bool
}

func selectedFixes(value *string) fixSelection {
	switch {
	case value == nil:
		return fixSelection{}
	case *value == "all":
		return fixSelection{requested: true, all: true, strictness: true, share: true}
	}
	ids := map[string]bool{}
	for _, id := range strings.Split(*value, ",") {
		ids[id] = true
	}
	return fixSelection{requested: true, ids: ids, strictness: true, share: true}
}

// shareListRemovals is shareListRemovals of unused-modules.ts for the report's findings. The engine's report carries
// the fixes without the list entry behind each, so that is read back from the file.
func shareListRemovals(findings []*jsv.Object, load sitefix.Loader, selected map[string]bool) {
	var ids *jskit.Set[string]
	if selected != nil {
		ids = jskit.NewSet[string]()
		for id := range selected {
			ids.Add(id)
		}
	}
	var removals []*rule.Finding
	var reported []*jsv.Object
	var fixes []*rootunused.MakePrivateFix
	for _, finding := range findings {
		if finding.Str("ruleId") != "unused-export" {
			continue
		}
		object, _ := finding.Get("fix").(*jsv.Object)
		change, ok := onlyChange(object)
		if !ok {
			continue
		}
		file := load.Load(change.File)
		if file == nil || file.Source == nil {
			continue
		}
		fix := &rootunused.MakePrivateFix{
			Changes:                   []model.FixChange{change},
			RequiresExplicitSelection: object.Get("requiresExplicitSelection") == true,
		}
		if !rootunused.RestoreListEntry(fix, file.Source) {
			continue
		}
		removal := rule.NewFinding(change.File, change.Line, 0, "unused-export", "")
		if id, isString := finding.Get("id").(string); isString {
			removal.Set("id", id)
		}
		removal.Set("fix", fix)
		removals = append(removals, removal)
		reported = append(reported, object)
		fixes = append(fixes, fix)
	}
	rootunused.ShareListRemovals(removals, ids)
	for index, fix := range fixes {
		changes, _ := reported[index].Array("changes")
		changes[0].(*jsv.Object).Set("after", fix.Changes[0].After)
	}
}

// onlyChange is the single line edit of a fix that removes an export from a list.
func onlyChange(fix *jsv.Object) (model.FixChange, bool) {
	if fix == nil {
		return model.FixChange{}, false
	}
	changes, _ := fix.Array("changes")
	if len(changes) != 1 {
		return model.FixChange{}, false
	}
	change, ok := changes[0].(*jsv.Object)
	if !ok {
		return model.FixChange{}, false
	}
	line, _ := change.Number("line")
	return model.FixChange{File: change.Str("file"), Line: int(line), Before: change.Str("before"), After: change.Str("after")}, true
}

// maintLoader is createFileCache of maintainability/cli/site-fix.ts: project-relative files read once, refused
// outside the root or when not valid UTF-8, with a byte order mark dropped. Different files load concurrently.
type maintLoader struct {
	paths   nodepath.Flavor
	root    string
	fs      vfs.FS
	session *engine.Session
	files   sync.Map // name -> *maintEntry
}

type maintEntry struct {
	once sync.Once
	file *sitefix.File
}

func newMaintLoader(paths nodepath.Flavor, root string, fs vfs.FS, session *engine.Session) *maintLoader {
	return &maintLoader{paths: paths, root: root, fs: fs, session: session}
}

func (l *maintLoader) Load(name string) *sitefix.File {
	value, _ := l.files.LoadOrStore(name, &maintEntry{})
	entry := value.(*maintEntry)
	entry.once.Do(func() { entry.file = l.read(name) })
	return entry.file
}

func (l *maintLoader) read(name string) *sitefix.File {
	if strings.Contains(name, "\x00") {
		return nil
	}
	absolute := l.paths.Resolve(l.root, l.root, name)
	relative := l.paths.Relative(l.root, l.root, absolute)
	separator := `/`
	if l.paths == nodepath.Win32 {
		separator = `\`
	}
	if relative == "" || relative == ".." || strings.HasPrefix(relative, ".."+separator) || l.paths.IsAbsolute(relative) {
		return nil
	}
	var raw []byte
	if reader, ok := l.fs.(interface{ ReadFileBytes(string) ([]byte, bool) }); ok {
		var okRead bool
		raw, okRead = reader.ReadFileBytes(absolute)
		if !okRead {
			return nil
		}
	} else {
		var err error
		raw, err = observed.ReadFile(absolute)
		if err != nil {
			return nil
		}
	}
	if !utf8.Valid(raw) {
		return nil
	}
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	if l.session != nil && !strings.HasPrefix(string(raw), "\uFEFF") {
		if parsed := l.session.ParseFile(absolute, text); parsed != nil {
			return sitefix.NewFile(name, absolute, text, parsed)
		}
	}
	return sitefix.NewFile(name, absolute, text, nil)
}

// maintProject is the project access of the maintainability builders, reading through the engine session cache.
type maintProject struct {
	root    string
	scan    *plan.MaintScan
	options *fixOptions
	session *engine.Session
	fs      vfs.FS
}

// fixOptions are the compiler options projectOptions read for each file, with the notes it printed: the JavaScript
// reads them once per source file with a new resolver, which notes a missing tsconfig base again each time.
type fixOptions struct {
	mutex  sync.Mutex
	byFile map[string]*fileOptions
	// limitNotes names the files with more fixes than one run builds.
	limitNotes string
}

type fileOptions struct {
	once    sync.Once
	options *core.CompilerOptions
	notes   []string
}

// noteCarrier is the disk with a program that collects the notes the resolver prints.
type noteCarrier struct {
	vfs.FS
	program *rule.Program
}

func (carrier noteCarrier) LoadwiseProgram() *rule.Program { return carrier.program }

func (p maintProject) Root() string { return p.root }

func (p maintProject) ReadFile(file string) (string, bool) {
	return sessionSources{session: p.session}.Read(filepath.Join(p.root, file))
}

// ReadDir is fs.readdirSync: the entry names in the order the file system lists them.
func (p maintProject) ReadDir(dir string) ([]string, bool) {
	directory, err := observed.Open(filepath.Join(p.root, dir))
	if err != nil {
		return nil, false
	}
	defer directory.Close()
	names, err := directory.Readdirnames(-1)
	if err != nil {
		return nil, false
	}
	return names, true
}

func (p maintProject) CompilerOptions(absolute string) *core.CompilerOptions {
	name := tspath.NormalizePath(absolute)
	p.options.mutex.Lock()
	entry := p.options.byFile[name]
	if entry == nil {
		entry = &fileOptions{}
		p.options.byFile[name] = entry
	}
	p.options.mutex.Unlock()
	entry.once.Do(func() {
		baseFS := p.fs
		if baseFS == nil {
			baseFS = observed.FS()
		}
		program := &rule.Program{}
		resolver := maintinputs.CreateResolver(noteCarrier{FS: baseFS, program: program}, tspath.NormalizePath(p.root),
			[]string{name}, nil, nil)
		entry.options = resolver.OptionsFor(name)
		entry.notes = program.TakeNotes()
	})
	return entry.options
}

// notes are the notes projectOptions printed, in file order: the builders run concurrently, so the order they asked in
// changes between runs. The parent prints each distinct note once.
func (options *fixOptions) notes() []string {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(options.byFile)) {
		lines = append(lines, options.byFile[name].notes...)
	}
	if options.limitNotes != "" {
		lines = append(lines, options.limitNotes)
	}
	return lines
}

func (p maintProject) ListFiles() ([]string, bool) { return p.scan.ListProject() }
