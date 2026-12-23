// Package sourcetest replays the fixes the JavaScript attached to real findings, so each package of source builders can
// check its fixes byte for byte.
//
// A package keeps fixture projects in testdata/recorded/projects/<name>/ and the JavaScript side in
// testdata/recorded/recorded.json, recorded by running
// `loadwise check --all-findings --json` on a copy of each project with the finisher capture hook preloaded.
package sourcetest

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

// DiskLoader is the JavaScript createFileCache: files read from disk relative to the working directory, one *File per
// absolute path. Like readFileSync it keeps a byte order mark.
type DiskLoader struct {
	cwd   string
	mutex sync.Mutex
	files map[string]*sitefix.File
}

// NewDiskLoader loads files relative to cwd.
func NewDiskLoader(cwd string) *DiskLoader {
	return &DiskLoader{cwd: cwd, files: map[string]*sitefix.File{}}
}

// Load implements sitefix.Loader.
func (l *DiskLoader) Load(name string) *sitefix.File {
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

// Stringify is JSON.stringify(value, null, 1), "undefined" for undefined.
func Stringify(value any) string {
	if jsv.IsUndefined(value) {
		return "undefined"
	}
	return jsv.MustStringify(value, 1)
}

// Registry makes the builders of one run in cwd.
type Registry func(cwd string) sitefix.Registry

// Tally counts one rule's replayed findings.
type Tally struct {
	Checked, Fixes, Matched int
	Mismatches              []string
}

// Tallies are the per-rule results of a replay.
type Tallies map[string]*Tally

// Call is one attachSiteFixes call to replay: the findings it received and what each held after it.
type Call struct {
	Name     string
	Cwd      string
	Findings []*jsv.Object
	After    []*jsv.Object
	Stderr   string
	// NoComments is the recorded `comments: false` option.
	NoComments bool
}

// expectUnchanged reports a finding of a rule without a builder that attaching changed.
func expectUnchanged(t *testing.T, call string, index int, finding *jsv.Object, original string) {
	t.Helper()
	if Stringify(finding) != original {
		t.Errorf("%s: finding %d of unported rule %s changed", call, index, finding.Str("ruleId"))
	}
}

// ExpectedFinding keeps historical edits byte-for-byte but requires the seven reviewed changes to safety metadata.
// Keep these expectations independent of the generated table and the tiering code under test.
func ExpectedFinding(recorded *jsv.Object) *jsv.Object {
	fix := recorded.Object("fix")
	if fix == nil || !jsv.IsUndefined(fix.Get("safetyReason")) {
		return recorded
	}
	var reason string
	switch recorded.Str("ruleId") {
	case "node-sync-fs-in-async", "node-sync-compression-in-async", "node-sync-crypto-in-async", "password-hash-sync-in-async":
		reason = "Adding an await can let another request change shared state between a read and a write."
	case "array-repeated-find":
		reason = "A cached lookup can miss changes to the collection made during the loop."
	case "rebuild-lookup-in-loop":
		reason = "Building the lookup only once can miss changes to its source during the loop."
	case "http-call-without-timeout":
		reason = "A new timeout can interrupt a long request or a streaming response."
	default:
		return recorded
	}
	expected := recorded.Clone()
	reviewed := fix.Clone()
	reviewed.Delete("safety") // requiresReview precedes safety in the serialized fix.
	reviewed.Set("requiresReview", true)
	reviewed.Set("safety", "unsafe")
	reviewed.Set("safetyReason", reason)
	expected.Set("fix", reviewed)
	return expected
}

// Run replays calls with the builders registry makes and tallies the rules registry holds. A finding of a rule it
// lacks must come out unchanged.
func Run(t *testing.T, calls []Call, registry Registry) Tallies {
	t.Helper()
	var reported sync.Once
	sitefix.PanicHook = func(finding *jsv.Object, value any) {
		reported.Do(func() { t.Errorf("%s builder panicked: %v", finding.Str("ruleId"), value) })
	}
	defer func() { sitefix.PanicHook = nil }()
	tallies := Tallies{}
	for _, call := range calls {
		originals := make([]string, len(call.Findings))
		for index, finding := range call.Findings {
			originals[index] = Stringify(finding)
		}
		builders := registry(call.Cwd)
		stderr := sitefix.AttachSource(call.Findings, NewDiskLoader(call.Cwd), builders, sitefix.Options{NoComments: call.NoComments})
		if stderr != "" && stderr != call.Stderr {
			t.Errorf("%s: stderr %q, recorded %q", call.Name, stderr, call.Stderr)
		}
		for index, finding := range call.Findings {
			ruleID := finding.Str("ruleId")
			if _, ported := builders[ruleID]; !ported {
				expectUnchanged(t, call.Name, index, finding, originals[index])
				continue
			}
			tally := tallies[ruleID]
			if tally == nil {
				tally = &Tally{}
				tallies[ruleID] = tally
			}
			tally.Checked++
			recorded := ExpectedFinding(call.After[index]).Get("fix")
			if !jsv.IsUndefined(recorded) {
				tally.Fixes++
			}
			got, want := Stringify(finding.Get("fix")), Stringify(recorded)
			if got == want {
				tally.Matched++
				continue
			}
			tally.Mismatches = append(tally.Mismatches, fmt.Sprintf("%s %s:%v:%v\n got: %s\nwant: %s", call.Name,
				finding.Str("file"), finding.Get("line"), finding.Get("column"), got, want))
		}
	}
	return tallies
}

// Report logs every rule's tally and fails the test on the first mismatches of each rule.
func (tallies Tallies) Report(t *testing.T) {
	t.Helper()
	rules := make([]string, 0, len(tallies))
	for ruleID := range tallies {
		rules = append(rules, ruleID)
	}
	slices.Sort(rules)
	for _, ruleID := range rules {
		tally := tallies[ruleID]
		t.Logf("%-40s checked %4d  recorded fixes %4d  matched %4d  mismatched %d", ruleID, tally.Checked, tally.Fixes,
			tally.Matched, len(tally.Mismatches))
		for index, mismatch := range tally.Mismatches {
			if index == 3 {
				break
			}
			t.Errorf("%s mismatch: %s", ruleID, mismatch)
		}
	}
}

// Recorded reads the calls saved in folder/recorded.json; each runs in folder/projects/<project>.
func Recorded(t *testing.T, folder string) []Call {
	t.Helper()
	folder, err := filepath.Abs(folder)
	if err != nil {
		t.Fatal(err)
	}
	bytes, err := os.ReadFile(filepath.Join(folder, "recorded.json"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsv.Parse(string(bytes))
	if err != nil {
		t.Fatal(err)
	}
	var calls []Call
	for index, item := range parsed.([]any) {
		recorded := item.(*jsv.Object)
		project := recorded.Str("project")
		cwd := filepath.Join(folder, "projects", project)
		root := filepath.ToSlash(cwd)
		decoded := golden.Decode(replaceRoot(recorded.Get("findings"), cwd, root)).([]any)
		after := golden.Decode(replaceRoot(recorded.Get("after"), cwd, root)).([]any)
		call := Call{Name: project + "#" + strconv.Itoa(index), Cwd: cwd, Stderr: recorded.Str("stderr")}
		if options, ok := recorded.Get("options").(*jsv.Object); ok {
			call.NoComments = options.Get("comments") == false
		}
		for position := range decoded {
			call.Findings = append(call.Findings, decoded[position].(*jsv.Object))
			call.After = append(call.After, after[position].(*jsv.Object))
		}
		calls = append(calls, call)
	}
	return calls
}

// replaceRoot puts this checkout's project folder where the recording left <<ROOT>> (native separators) and <<ROOT/>>.
func replaceRoot(value jsv.Value, native string, slashed string) jsv.Value {
	switch typed := value.(type) {
	case string:
		return strings.ReplaceAll(strings.ReplaceAll(typed, "<<ROOT/>>", slashed), "<<ROOT>>", native)
	case []any:
		replaced := make([]any, len(typed))
		for index, item := range typed {
			replaced[index] = replaceRoot(item, native, slashed)
		}
		return replaced
	case *jsv.Object:
		replaced := jsv.NewObject()
		for _, member := range typed.Members() {
			replaced.Set(member.Key, replaceRoot(member.Value, native, slashed))
		}
		return replaced
	}
	return value
}

// Corpus reads the attachSiteFixes calls of the capture runs under $LOADWISE_FINISH_GOLDEN, nil when it is unset.
func Corpus(t *testing.T) []Call {
	t.Helper()
	root := golden.Root()
	if root == "" {
		return nil
	}
	runs, err := golden.Runs(root)
	if err != nil {
		t.Fatal(err)
	}
	var calls []Call
	for _, name := range runs {
		run, err := golden.LoadRun(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		for _, recorded := range run.Calls("performance/site-fix.js#attachSiteFixes") {
			before, _ := recorded.Args[0].([]any)
			after, _ := recorded.After[0].([]any)
			call := Call{Name: name, Cwd: recorded.Cwd, Stderr: recorded.Stderr}
			for index := range before {
				call.Findings = append(call.Findings, before[index].(*jsv.Object))
				call.After = append(call.After, after[index].(*jsv.Object))
			}
			calls = append(calls, call)
		}
	}
	return calls
}
