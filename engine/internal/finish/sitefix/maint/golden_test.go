package maint

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// diskLoader is createFileCache of maintainability/cli/site-fix.ts: project-relative files read once from disk,
// refused outside the root or when not UTF-8, with a byte order mark dropped.
type diskLoader struct {
	root  string
	mutex sync.Mutex
	files map[string]*sitefix.File
}

func newDiskLoader(root string) *diskLoader {
	return &diskLoader{root: winrecording.HostFlavor().Resolve(root, root), files: map[string]*sitefix.File{}}
}

func (l *diskLoader) Load(name string) *sitefix.File {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if file, ok := l.files[name]; ok {
		return file
	}
	var file *sitefix.File
	paths := winrecording.HostFlavor()
	absolute := paths.Resolve(l.root, l.root, name)
	relative := paths.Relative(l.root, l.root, absolute)
	inside := !strings.Contains(name, "\x00") && relative != "" && relative != ".." &&
		!strings.HasPrefix(relative, ".."+paths.Sep()) && !paths.IsAbsolute(relative)
	if inside {
		if bytes, err := os.ReadFile(absolute); err == nil && utf8.Valid(bytes) {
			file = sitefix.NewFile(name, absolute, strings.TrimPrefix(string(bytes), "\uFEFF"), nil)
		}
	}
	l.files[name] = file
	return file
}

// diskProject is the project access the JavaScript takes from the disk under the recorded root.
type diskProject struct{ root string }

func (p diskProject) ReadDir(dir string) ([]string, bool) {
	entries, err := os.ReadDir(filepath.Join(p.root, dir))
	if err != nil {
		return nil, false
	}
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = entry.Name()
	}
	return names, true
}

func (p diskProject) CompilerOptions(absolute string) *core.CompilerOptions {
	name := tspath.NormalizePath(absolute)
	return maintinputs.CreateResolver(osvfs.FS(), tspath.NormalizePath(p.root), []string{name}, nil, nil).OptionsFor(name)
}

func (p diskProject) Root() string { return p.root }

func (p diskProject) ReadFile(file string) (string, bool) {
	bytes, err := os.ReadFile(filepath.Join(p.root, file))
	if err != nil {
		return "", false
	}
	return strings.ToValidUTF8(string(bytes), "\uFFFD"), true
}

func (p diskProject) ListFiles() ([]string, bool) { return nil, false }

type ruleTally struct {
	checked, fixes, matched, extra, undecided int
	mismatches                                []string
}

func stringify(value any) string {
	if jsv.IsUndefined(value) {
		return "undefined"
	}
	return jsv.MustStringify(value, 1)
}

// portedBuilders are every ported builder, the extraction ones included.
func portedBuilders() sitefix.Registry {
	registry := Builders()
	for ruleID, builder := range ExtractionBuilders() {
		registry[ruleID] = builder
	}
	return registry
}

// recordedOptions maps the recorded attachSiteFixes options onto Options.
func recordedOptions(value jsv.Value, root string) Options {
	paths := winrecording.HostFlavor()
	options := Options{Project: diskProject{root: root}, Paths: &paths, FS: osvfs.FS()}
	object, ok := value.(*jsv.Object)
	if !ok {
		return options
	}
	if boundaries, ok := object.Get("boundaries").([]any); ok {
		for _, item := range boundaries {
			entry := item.(*jsv.Object)
			boundary := model.FolderBoundary{From: entry.Str("from")}
			disallow, _ := entry.Get("disallow").([]any)
			for _, folder := range disallow {
				boundary.Disallow = append(boundary.Disallow, folder.(string))
			}
			options.Boundaries = append(options.Boundaries, boundary)
		}
	}
	if comments, ok := object.Get("comments").(bool); ok && !comments {
		options.NoComments = true
	}
	if files, ok := object.Get("projectFiles").([]any); ok {
		options.ProjectFiles = make([]string, 0, len(files))
		for _, file := range files {
			options.ProjectFiles = append(options.ProjectFiles, file.(string))
		}
	}
	if witnesses, ok := object.Get("identifierWitnesses").(*golden.Map); ok {
		options.IdentifierWitnesses = map[string][]string{}
		for _, entry := range witnesses.Entries {
			var files []string
			for _, file := range entry[1].([]any) {
				files = append(files, file.(string))
			}
			options.IdentifierWitnesses[entry[0].(string)] = files
		}
	}
	if index, ok := object.Get("identifierIndex").(*golden.Map); ok {
		options.IdentifierIndex = map[string]string{}
		for _, entry := range index.Entries {
			options.IdentifierIndex[entry[0].(string)] = entry[1].(string)
		}
	}
	switch selection := object.Get("importSelection").(type) {
	case string:
		options.ImportSelectionAll = selection == "all"
	case *golden.Set:
		options.ImportSelection = map[string]bool{}
		for _, item := range selection.Items {
			if id, ok := item.(string); ok {
				options.ImportSelection[id] = true
			}
		}
	}
	return options
}

// TestRecordedMaintainabilityFixes rebuilds every recorded maintainability/cli/site-fix.js#attachSiteFixes call
// with the ported builders and compares each ported rule's fix byte for byte.
func TestRecordedMaintainabilityFixes(t *testing.T) {
	root := golden.Root()
	if root == "" {
		t.Skip("set " + golden.RootVariable + " to the recordings folder")
	}
	runs, err := golden.Runs(root)
	if err != nil {
		t.Fatal(err)
	}
	registry := portedBuilders()
	var reported sync.Once
	sitefix.PanicHook = func(finding *jsv.Object, value any) {
		reported.Do(func() { t.Errorf("%s builder panicked: %v\n%s", finding.Str("ruleId"), value, debug.Stack()) })
	}
	defer func() { sitefix.PanicHook = nil }()
	tallies := map[string]*ruleTally{}
	calls := 0
	for _, name := range runs {
		run, err := golden.LoadRun(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range run.Calls("maintainability/cli/site-fix.js#attachSiteFixes") {
			calls++
			before, _ := call.Args[0].([]any)
			after, _ := call.After[0].([]any)
			findings := make([]*jsv.Object, len(before))
			for index, item := range before {
				findings[index] = item.(*jsv.Object)
			}
			originals := make([]string, len(findings))
			for index, finding := range findings {
				originals[index] = stringify(finding)
			}
			projectRoot, _ := call.Args[1].(string)
			if projectRoot == "" {
				projectRoot = call.Cwd
			}
			var options jsv.Value
			if len(call.Args) > 2 {
				options = call.Args[2]
			}
			started := time.Now()
			attachOptions := recordedOptions(options, projectRoot)
			var undecidedMutex sync.Mutex
			undecided := map[*jsv.Object]bool{}
			attachOptions.Undecided = func(finding *jsv.Object) {
				undecidedMutex.Lock()
				defer undecidedMutex.Unlock()
				undecided[finding] = true
			}
			Attach(findings, newDiskLoader(projectRoot), attachOptions)
			t.Logf("%s: %d findings in %v, %d left to JavaScript", name, len(findings), time.Since(started), len(undecided))
			for index, finding := range findings {
				ruleID := finding.Str("ruleId")
				if _, ported := registry[ruleID]; !ported {
					if stringify(finding) != originals[index] {
						t.Errorf("%s: finding %d of unported rule %s changed", name, index, ruleID)
					}
					continue
				}
				tally := tallies[ruleID]
				if tally == nil {
					tally = &ruleTally{}
					tallies[ruleID] = tally
				}
				tally.checked++
				recorded := after[index].(*jsv.Object).Get("fix")
				if !jsv.IsUndefined(recorded) {
					tally.fixes++
				}
				if undecided[finding] {
					tally.undecided++
					continue
				}
				got, want := stringify(finding.Get("fix")), stringify(recorded)
				if got == want {
					tally.matched++
					continue
				}
				if jsv.IsUndefined(recorded) {
					tally.extra++
				}
				tally.mismatches = append(tally.mismatches, fmt.Sprintf("%s %s:%v:%v\n got: %s\nwant: %s", name,
					finding.Str("file"), finding.Get("line"), finding.Get("column"), got, want))
			}
		}
	}
	rules := make([]string, 0, len(tallies))
	for ruleID := range tallies {
		rules = append(rules, ruleID)
	}
	sort.Strings(rules)
	t.Logf("%d recorded attachSiteFixes calls", calls)
	for _, ruleID := range rules {
		tally := tallies[ruleID]
		t.Logf("%-28s checked %4d  recorded fixes %4d  matched %4d  undecided %d  mismatched %d (fix where none recorded %d)",
			ruleID, tally.checked, tally.fixes, tally.matched, tally.undecided, len(tally.mismatches), tally.extra)
		for index, mismatch := range tally.mismatches {
			if index == 4 {
				break
			}
			t.Errorf("%s mismatch: %s", ruleID, mismatch)
		}
	}
}
