package formats

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// extraGoldenVariable names a directory of {repo, mode, variant, cwd, entries, outputs} goldens the reference
// JavaScript rendered in every format from the entries of each recorded printStructuredReport call (the formats
// worker's gen-goldens.mjs).
const extraGoldenVariable = "LOADWISE_FORMATS_GOLDEN"

func entriesOf(t *testing.T, value jsv.Value) []Entry {
	t.Helper()
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("entries are %T", value)
	}
	entries := make([]Entry, len(items))
	for index, item := range items {
		fields := item.(*jsv.Object)
		entry := Entry{Pillar: fields.Str("pillar"), Root: fields.Str("root"), RepositoryDirectory: fields.Str("repositoryDirectory")}
		entry.Report, _ = fields.Get("report").(*jsv.Object)
		entry.Coverage, _ = fields.Get("coverage").(*jsv.Object)
		entries[index] = entry
	}
	return entries
}

func testHost(cwd string) Host {
	return Host{FS: osFS{}, Cwd: cwd, Windows: runtime.GOOS == "windows"}
}

// firstDifference describes where two outputs part.
func firstDifference(got, want string) string {
	index := 0
	for index < len(got) && index < len(want) && got[index] == want[index] {
		index++
	}
	from := max(index-160, 0)
	return fmt.Sprintf("lengths %d/%d, first difference at byte %d\n got: %q\nwant: %q", len(got), len(want), index,
		got[from:min(index+160, len(got))], want[from:min(index+160, len(want))])
}

type tally struct{ passed, failed map[string]int }

func newTally() tally { return tally{passed: map[string]int{}, failed: map[string]int{}} }

func (c tally) add(key string, ok bool) {
	if ok {
		c.passed[key]++
	} else {
		c.failed[key]++
	}
}

func (c tally) report(t *testing.T) {
	keys := map[string]bool{}
	for key := range c.passed {
		keys[key] = true
	}
	for key := range c.failed {
		keys[key] = true
	}
	sorted := make([]string, 0, len(keys))
	for key := range keys {
		sorted = append(sorted, key)
	}
	sort.Strings(sorted)
	for _, key := range sorted {
		t.Logf("%-48s pass %d fail %d", key, c.passed[key], c.failed[key])
	}
}

// TestRecordedRenderReports replays every recorded shared/formats/index.js#renderReports call.
func TestRecordedRenderReports(t *testing.T) {
	root := golden.Root()
	if root == "" {
		t.Skip("set " + golden.RootVariable + " to the recordings")
	}
	runs, err := golden.Runs(root)
	if err != nil {
		t.Fatal(err)
	}
	counts := newTally()
	total := 0
	for _, name := range runs {
		files, _ := filepath.Glob(filepath.Join(root, name, "calls", "*", "*renderReports*.json.gz"))
		for _, file := range files {
			call, err := golden.LoadCall(file)
			if err != nil {
				t.Fatal(err)
			}
			format := call.Args[0].(string)
			got, err := Render(format, entriesOf(t, call.Args[1]), testHost(call.Cwd))
			want, _ := call.Returned.(string)
			ok := err == nil && got == want
			counts.add(name+" "+format, ok)
			total++
			if err != nil {
				t.Errorf("%s %s: %v", name, format, err)
			} else if !ok {
				t.Errorf("%s %s: %s", name, format, firstDifference(got, want))
			}
		}
	}
	counts.report(t)
	if total == 0 {
		t.Fatal("no recorded renderReports call")
	}
}

func readGzipJSON(t *testing.T, file string) *jsv.Object {
	t.Helper()
	handle, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	reader, err := gzip.NewReader(handle)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsv.Parse(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	return value.(*jsv.Object)
}

// TestGeneratedRenderReports renders every format for each printStructuredReport entry set (json and --all-findings
// runs of every repository, as recorded and with synthetic edge cases) and compares with the reference JavaScript.
func TestGeneratedRenderReports(t *testing.T) {
	directory := os.Getenv(extraGoldenVariable)
	if directory == "" {
		t.Skip("set " + extraGoldenVariable + " to the generated goldens")
	}
	files, _ := filepath.Glob(filepath.Join(directory, "*.json.gz"))
	if len(files) == 0 {
		t.Fatalf("no goldens in %s", directory)
	}
	counts := newTally()
	for _, file := range files {
		case_ := readGzipJSON(t, file)
		label := case_.Str("repo") + " " + case_.Str("mode") + " " + case_.Str("variant")
		entries := entriesOf(t, golden.Decode(case_.Get("entries")))
		outputs := case_.Object("outputs")
		for _, format := range outputs.Keys() {
			got, err := Render(format, entries, testHost(case_.Str("cwd")))
			want, isString := outputs.Get(format).(string)
			if !isString {
				thrown := outputs.Object(format).Str("thrown")
				ok := err != nil
				counts.add(label+" "+format, ok)
				if !ok {
					t.Errorf("%s %s: JavaScript threw %q, Go rendered", label, format, thrown)
				}
				continue
			}
			ok := err == nil && got == want
			counts.add(label+" "+format, ok)
			if err != nil {
				t.Errorf("%s %s: %v", label, format, err)
			} else if !ok {
				t.Errorf("%s %s: %s", label, format, firstDifference(got, want))
			}
		}
	}
	counts.report(t)
}

func TestRenderRejectsUnknownFormat(t *testing.T) {
	if _, err := Render("text", nil, testHost(".")); err == nil || !strings.Contains(err.Error(), "No renderer for the text format.") {
		t.Fatalf("err = %v", err)
	}
}
