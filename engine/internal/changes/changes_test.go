package changes

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
)

func FuzzParseChangedRanges(f *testing.F) {
	f.Add("+++ b/main.ts\n@@ -1 +2,3 @@\n@@ -4 +7,0 @@\n")
	f.Add("diff --git a/a b/b\r\nrename to b\r\n+++ b/b\r\n@@ -1 +1 @@\r\n")
	f.Add("--- /dev/null\n+++ \"b/\\303\\244.ts\"\n@@ -0,0 +1,2 @@\n")
	f.Fuzz(func(t *testing.T, text string) {
		parsed := ParseChangedRanges(text)
		if len(parsed.Files) != len(parsed.Ranges) {
			t.Fatal("file order and range map disagree")
		}
		for _, file := range parsed.Files {
			ranges, found := parsed.Ranges[file]
			if !found || file == "" {
				t.Fatal("missing or repeated destination")
			}
			for _, lines := range ranges {
				if lines.End < lines.Start {
					t.Fatalf("inverted range %v", lines)
				}
			}
			delete(parsed.Ranges, file)
		}
	})
}

func TestAgainstOracleCases(t *testing.T) {
	path := os.Getenv("LOADWISE_CHANGED_RANGES_ORACLE")
	if path == "" {
		t.Skip("set LOADWISE_CHANGED_RANGES_ORACLE to a recorded cases.json file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []struct {
			Text   string    `json:"text"`
			Files  []string  `json:"files"`
			Ranges [][][]int `json:"ranges"`
		} `json:"cases"`
		Unquote []struct{ Name, Want string } `json:"unquote"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	failures := 0
	for _, c := range corpus.Cases {
		got := ParseChangedRanges(c.Text)
		want := map[string][]LineRange{}
		for i, file := range c.Files {
			list := []LineRange{}
			for _, r := range c.Ranges[i] {
				end := r[1]
				if end == -1 {
					end = math.MaxInt
				}
				list = append(list, LineRange{r[0], end})
			}
			want[file] = list
		}
		files := got.Files
		if files == nil {
			files = []string{}
		}
		wantFiles := c.Files
		if wantFiles == nil {
			wantFiles = []string{}
		}
		if !reflect.DeepEqual(files, wantFiles) || !reflect.DeepEqual(got.Ranges, want) {
			failures++
			if failures < 5 {
				t.Errorf("text %q\n got %v %v\nwant %v %v", c.Text, files, got.Ranges, wantFiles, want)
			}
		}
	}
	for _, u := range corpus.Unquote {
		if got := UnquoteGitPath(u.Name); got != u.Want {
			t.Errorf("unquote %q = %q, want %q", u.Name, got, u.Want)
		}
	}
	if failures > 0 {
		t.Fatalf("%d/%d oracle cases failed", failures, len(corpus.Cases))
	}
	t.Logf("matched %d diff cases and %d unquote cases", len(corpus.Cases), len(corpus.Unquote))
}

func TestKeepChangedFindings(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	changed := map[string][]LineRange{
		system.FileKey(filepath.Join(dir, "src", "a.ts")): {{Start: 10, End: 12}},
	}
	makeFinding := func(file string, line float64, endLine float64) *jsv.Object {
		o := jsv.NewObject()
		o.Set("file", file)
		o.Set("line", line)
		if endLine > 0 {
			o.Set("endLine", endLine)
		}
		return o
	}
	start := makeFinding("src/a.ts", 10, 0)
	overlap := makeFinding("src/a.ts", 8, 10)
	end := makeFinding("src/a.ts", 12, 0)
	findings := []*jsv.Object{
		makeFinding("src/a.ts", 5, 0),
		start,
		overlap,
		makeFinding("src/a.ts", 13, 15),
		makeFinding("src/b.ts", 10, 0),
		makeFinding("src/b.ts", 11, 0),
		end,
	}
	got := KeepChangedFindings(findings, changed, dir, winrecording.HostFlavor())
	want := []*jsv.Object{start, overlap, end}
	if !slices.Equal(got, want) {
		t.Fatalf("expected changed findings in input order, got %v, want %v", got, want)
	}
}

func TestFilterMaintToChangedLines(t *testing.T) {
	changes := Changes{
		Files: []string{"./src/a.ts", "src/moved.ts"},
		Ranges: map[string][]LineRange{
			"./src/a.ts":   {{Start: 20, End: 25}},
			"src/moved.ts": {},
		},
	}
	makeFinding := func(rule, file string, line, start, end float64) *jsv.Object {
		o := jsv.NewObject()
		o.Set("ruleId", rule)
		o.Set("file", file)
		if line > 0 {
			o.Set("line", line)
		}
		if start > 0 {
			o.Set("rangeStartLine", start)
		}
		if end > 0 {
			o.Set("rangeEndLine", end)
		}
		return o
	}
	findings := []*jsv.Object{
		makeFinding("long-function", "src/a.ts", 10, 10, 30),
		makeFinding("long-function", "src/a.ts", 1, 1, 15),
		makeFinding("file-placement", "./src/moved.ts", 1, 0, 0),
		makeFinding("other-rule", "src/moved.ts", 1, 0, 0),
	}
	got := FilterMaintToChangedLines(findings, changes)
	if len(got) != 2 {
		t.Fatalf("expected 2 kept findings, got %d", len(got))
	}
	if got[0].Get("ruleId") != "long-function" || got[1].Get("ruleId") != "file-placement" {
		t.Fatalf("unexpected kept findings: %v, %v", got[0].Get("ruleId"), got[1].Get("ruleId"))
	}
	alias := makeFinding("long-function", `SRC\A.ts`, 20, 0, 0)
	if kept := FilterMaintToChangedLines([]*jsv.Object{alias}, changes); (len(kept) == 1) != (runtime.GOOS == "windows") {
		t.Errorf("unexpected platform path match for %s", alias.Get("file"))
	}
}

func TestTerminalSafe(t *testing.T) {
	got := system.TerminalSafe("a\x1b[31mb\rc\r\nd\te\u202Ef")
	want := "a\uFFFD[31mb\uFFFDc\r\nd\te\uFFFDf"
	if got != want {
		t.Fatalf("TerminalSafe = %q, want %q", got, want)
	}
}

func TestValidatedRef(t *testing.T) {
	if _, err := ValidatedRef(""); err == nil {
		t.Fatal("expected error for empty ref")
	}
	if _, err := ValidatedRef("-bad"); err == nil {
		t.Fatal("expected error for dash-prefixed ref")
	}
	if got, err := ValidatedRef("origin/main"); err != nil || got != "origin/main" {
		t.Fatalf("ValidatedRef(origin/main) = %q, %v", got, err)
	}
}

func TestDeleteWhereKeepsOrder(t *testing.T) {
	changes := Changes{Ranges: map[string][]LineRange{}}
	for _, file := range []string{"a.d.ts", "b.ts", "c.d.ts", "d.ts"} {
		setFile(&changes, file, WholeFile())
	}
	changes.DeleteWhere(declarationFilePattern.MatchString)
	if want := []string{"b.ts", "d.ts"}; !reflect.DeepEqual(changes.Files, want) || len(changes.Ranges) != len(want) {
		t.Errorf("files %v with %d ranges, want %v", changes.Files, len(changes.Ranges), want)
	}
}

// A renamed directory lists every file without a changed line, and all of them are dropped.
func BenchmarkDropRenamedFiles(b *testing.B) {
	names := make([]string, 40_000)
	for index := range names {
		names[index] = "packages/renamed/src/module" + strconv.Itoa(index) + ".ts"
	}
	for range b.N {
		changes := Changes{Ranges: map[string][]LineRange{}}
		for _, name := range names {
			setFile(&changes, name, nil)
		}
		changes.DeleteWhere(func(file string) bool { return len(changes.Ranges[file]) == 0 })
	}
}
