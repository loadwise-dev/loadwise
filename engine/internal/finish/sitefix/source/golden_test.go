package source

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// diskLoader is the JavaScript createFileCache: files read from disk relative to the recorded working directory, one
// *File per absolute path. Like readFileSync it keeps a byte order mark.
type diskLoader struct {
	cwd   string
	mutex sync.Mutex
	files map[string]*sitefix.File
}

func newDiskLoader(cwd string) *diskLoader {
	return &diskLoader{cwd: cwd, files: map[string]*sitefix.File{}}
}

func (l *diskLoader) Load(name string) *sitefix.File {
	absolute := name
	if !filepath.IsAbs(absolute) {
		absolute = filepath.Join(l.cwd, name)
	}
	absolute = filepath.Clean(absolute)
	key := strings.ToLower(absolute)
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if file, ok := l.files[key]; ok {
		return file
	}
	var file *sitefix.File
	if info, err := os.Stat(absolute); err == nil && info.Mode().IsRegular() {
		if bytes, err := os.ReadFile(absolute); err == nil {
			file = sitefix.NewFile(name, absolute, strings.ToValidUTF8(string(bytes), "\uFFFD"), nil)
		}
	}
	l.files[key] = file
	return file
}

// diskOptions are the builder options of a JavaScript run in cwd on this machine.
func diskOptions(cwd string) Options {
	temp := os.TempDir()
	realTemp, err := filepath.EvalSymlinks(temp)
	if err != nil {
		realTemp = temp
	}
	path := nodepath.Posix
	if runtime.GOOS == "windows" {
		path = nodepath.Win32
	}
	return Options{FS: osvfs.FS(), Cwd: cwd, TempDirs: []string{temp, realTemp}, Path: path}
}

type ruleTally struct {
	checked, fixes, matched int
	mismatches              []string
}

func stringify(value any) string {
	if jsv.IsUndefined(value) {
		return "undefined"
	}
	return jsv.MustStringify(value, 1)
}

// TestRecordedSourceFixes rebuilds every recorded performance/site-fix.js#attachSiteFixes call with the ported
// builders and compares each ported rule's fix byte for byte.
func TestRecordedSourceFixes(t *testing.T) {
	root := golden.Root()
	if root == "" {
		t.Skip("set " + golden.RootVariable + " to the recordings folder")
	}
	runs, err := golden.Runs(root)
	if err != nil {
		t.Fatal(err)
	}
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
		for _, call := range run.Calls("performance/site-fix.js#attachSiteFixes") {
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
			registry := BuildersWith(diskOptions(call.Cwd))
			stderr := sitefix.AttachSource(findings, newDiskLoader(call.Cwd), registry, sitefix.Options{})
			if stderr != "" && stderr != call.Stderr {
				t.Errorf("%s: stderr %q, recorded %q", name, stderr, call.Stderr)
			}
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
				got, want := stringify(finding.Get("fix")), stringify(recorded)
				if got == want {
					tally.matched++
					continue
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
		t.Logf("%-40s checked %4d  recorded fixes %4d  matched %4d  mismatched %d", ruleID, tally.checked, tally.fixes,
			tally.matched, len(tally.mismatches))
		for index, mismatch := range tally.mismatches {
			if index == 3 {
				break
			}
			t.Errorf("%s mismatch: %s", ruleID, mismatch)
		}
	}
}
