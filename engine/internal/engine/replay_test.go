package engine_test

// Replays the recorded analyzer cases of testdata/replay in-process and compares the Go engine's findings, fixes
// included, with what the TypeScript engine reported for the same project. See testdata/replay/README.md.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

var update = flag.Bool("update", false, "rewrite the recorded expectations of mismatching cases from the Go engine")
var replayChecker = flag.String("replay-checker", "", "replay one checker: a11y, maint, perf, rel or sec")
var replayPath = flag.String("replay-case", "", "exact recorded path, including checker and case number")

const (
	replayFolder = "testdata/replay"
	gapsFile     = replayFolder + "/known-gaps.json"
	// splitMarker is inside every secret-shaped text of the data, so that no scanner mistakes a fixture for a leak.
	splitMarker = "\u27C2"
	// The recording's temporary folder, where project searches stop.
	recordedTemp  = "/vfs/1"
	shownFailures = 25
)

var checkers = []string{"a11y", "maint", "perf", "rel", "sec"}

var blobReference = regexp.MustCompile(`"\\u0000blob:([0-9a-f]{16})"`)

type recordedCase struct {
	// stored is the line as the data file holds it; line has blobs and split markers expanded.
	stored, line []byte
	Path         string `json:"path"`
	Name         string `json:"name"`
	Golden       struct {
		Checker  string            `json:"checker"`
		Entry    string            `json:"entry"`
		Kind     string            `json:"kind"`
		Expected []json.RawMessage `json:"expected"`
		Result   json.RawMessage   `json:"result"`
		Threw    *struct {
			Message string `json:"message"`
		} `json:"threw"`
		Config struct {
			Env map[string]string `json:"env"`
		} `json:"config"`
	} `json:"golden"`
}

// outcome is a case the Go engine does not reproduce: why, and what it answered.
type outcome struct {
	why      string
	findings []json.RawMessage
}

func TestReplayRecordedCases(t *testing.T) {
	selected := *replayChecker
	if *replayPath != "" {
		checker, _, ok := strings.Cut(*replayPath, "/")
		if !ok || checker == "" || (selected != "" && checker != selected) {
			t.Fatal("-replay-case requires a recorded path starting with the selected checker and /")
		}
		selected = checker
	}
	if selected != "" && !slices.Contains(checkers, selected) {
		t.Fatalf("unknown replay checker %q", selected)
	}
	// Before the temporary folder variables move to the recording's.
	fixDisk = t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		previous, had := os.LookupEnv(name)
		os.Setenv(name, recordedTemp)
		t.Cleanup(func() {
			if had {
				os.Setenv(name, previous)
			} else {
				os.Unsetenv(name)
			}
		})
	}
	if err := rule.Verify(); err != nil {
		t.Fatal(err)
	}
	gaps := readGaps(t)
	var blobs map[string][]byte
	ran := map[string]bool{}
	seen := map[string]bool{}
	var failures []string
	for _, checker := range checkers {
		if selected != "" && selected != checker {
			continue
		}
		var allCases, cases []*recordedCase
		var results []*outcome
		index := 0
		t.Run(checker, func(t *testing.T) {
			if blobs == nil {
				blobs = readBlobs(t)
			}
			allCases = readCases(t, checker, blobs)
			cases = allCases
			if *replayPath != "" {
				position := slices.IndexFunc(allCases, func(recorded *recordedCase) bool { return recorded.Path == *replayPath })
				if position < 0 {
					t.Fatalf("no recorded case %q", *replayPath)
				}
				// Keep allCases intact for -update, even when replaying one finding.
				cases = allCases[position : position+1]
			}
			results = make([]*outcome, len(cases))
			var next sync.Mutex
			for shard := range runtime.GOMAXPROCS(0) {
				t.Run(fmt.Sprint(shard), func(t *testing.T) {
					t.Parallel()
					for {
						next.Lock()
						current := index
						index++
						next.Unlock()
						if current >= len(cases) {
							return
						}
						if len(cases[current].Golden.Config.Env) > 0 {
							continue
						}
						results[current] = replayCase(cases[current])
					}
				})
			}
		})
		// A -run expression may skip the checker or all its workers.
		if index == 0 {
			continue
		}
		ran[checker] = true
		// The environment belongs to the whole process, so these run alone.
		for position, recorded := range cases {
			if len(recorded.Golden.Config.Env) > 0 {
				results[position] = replayWithSettings(t, recorded)
			}
		}
		var rewritten map[string]*outcome
		if *update {
			rewritten = map[string]*outcome{}
		}
		for position, recorded := range cases {
			seen[recorded.Path] = true
			result := results[position]
			reason, listed := gaps[recorded.Path]
			switch {
			case result == nil && listed:
				failures = append(failures, fmt.Sprintf("%s passes now: remove it from %s (%s)", recorded.Path, gapsFile, reason))
			case result != nil && !listed && *update && result.findings != nil:
				rewritten[recorded.Path] = result
			case result != nil && !listed:
				failures = append(failures, fmt.Sprintf("%s (%s, %s): %s", recorded.Path, recorded.Golden.Entry, recorded.Name, result.why))
			}
		}
		if len(rewritten) > 0 {
			rewriteExpected(t, checker, allCases, rewritten)
		}
	}
	if selected != "" && !ran[selected] && !t.Failed() {
		t.Fatalf("no workers selected for %q, check -run", selected)
	}
	gapCount := 0
	for path := range gaps {
		checker, _, _ := strings.Cut(path, "/")
		if len(ran) != len(checkers) && !ran[checker] || *replayPath != "" && path != *replayPath {
			continue
		}
		gapCount++
		if !seen[path] {
			failures = append(failures, fmt.Sprintf("%s is listed in %s but there is no such case", path, gapsFile))
		}
	}
	slices.Sort(failures)
	if report := os.Getenv("LOADWISE_REPLAY_REPORT"); report != "" {
		if err := os.WriteFile(report, []byte(strings.Join(failures, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, failure := range failures[:min(len(failures), shownFailures)] {
		t.Error(failure)
	}
	if len(failures) > shownFailures {
		t.Errorf("%d more; LOADWISE_REPLAY_REPORT=<file> writes all of them", len(failures)-shownFailures)
	}
	t.Logf("%d cases, %d known gaps", len(seen), gapCount)
}

func readGaps(t *testing.T) map[string]string {
	text, err := os.ReadFile(gapsFile)
	if err != nil {
		t.Fatal(err)
	}
	gaps := map[string]string{}
	if err := json.Unmarshal(text, &gaps); err != nil {
		t.Fatal(err)
	}
	return gaps
}

func readLines(t *testing.T, name string) [][]byte {
	file, err := os.Open(filepath.Join(replayFolder, name+".jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	unzipped, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReaderSize(unzipped, 1<<20)
	var lines [][]byte
	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			lines = append(lines, bytes.TrimSuffix(line, []byte("\n")))
		}
		if err == io.EOF {
			return lines
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func readBlobs(t *testing.T) map[string][]byte {
	blobs := map[string][]byte{}
	for _, line := range readLines(t, "blobs") {
		var blob struct {
			Hash string          `json:"hash"`
			Text json.RawMessage `json:"text"`
		}
		if err := json.Unmarshal(line, &blob); err != nil {
			t.Fatal(err)
		}
		blobs[blob.Hash] = blob.Text
	}
	return blobs
}

func readCases(t *testing.T, checker string, blobs map[string][]byte) []*recordedCase {
	var cases []*recordedCase
	for _, stored := range readLines(t, checker) {
		expanded := blobReference.ReplaceAllFunc(stored, func(reference []byte) []byte {
			hash := string(blobReference.FindSubmatch(reference)[1])
			text, ok := blobs[hash]
			if !ok {
				t.Fatalf("the %s cases name a missing blob %s", checker, hash)
			}
			return text
		})
		recorded := &recordedCase{stored: stored, line: rootedForHost(bytes.ReplaceAll(expanded, []byte(splitMarker), nil))}
		if err := json.Unmarshal(recorded.line, recorded); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, recorded)
	}
	return cases
}

// The recording's neutral directories are on a drive. Elsewhere the same spelling is a relative path, so both sides
// of a case are read with a leading slash.
func rootedForHost(line []byte) []byte {
	if runtime.GOOS == "windows" {
		return line
	}
	return neutralDirectory.ReplaceAll(line, []byte("/$0"))
}

var neutralDirectory = regexp.MustCompile(`C:(/|\\\\)(loadwise|home)`)

// replayCase is nil when the Go engine reproduces the recorded result.
func replayWithSettings(t *testing.T, recorded *recordedCase) (result *outcome) {
	t.Run(recorded.Path, func(t *testing.T) {
		for name, value := range recorded.Golden.Config.Env {
			t.Setenv(name, value)
		}
		result = replayCase(recorded)
	})
	return result
}

func replayCase(recorded *recordedCase) (result *outcome) {
	defer func() {
		if failure := recover(); failure != nil {
			result = &outcome{why: fmt.Sprintf("panic: %v", failure)}
		}
	}()
	golden := &recorded.Golden
	if golden.Entry == "attachSiteFixes" {
		findings, err := attachRecordedFixes(recorded)
		if err != nil {
			return &outcome{why: err.Error()}
		}
		return compareFindings(golden.Expected, findings)
	}
	reply := engine.ReplayFixtureLine(recorded.line)
	switch {
	case golden.Threw != nil:
		if reply.Status == "error" && reply.Reason == golden.Threw.Message {
			return nil
		}
		return &outcome{why: fmt.Sprintf("expected the error %q, got %s %s", golden.Threw.Message, reply.Status, reply.Reason)}
	case reply.Status != "ok":
		reason, _, _ := strings.Cut(reply.Reason, "\n")
		return &outcome{why: reply.Status + ": " + reason}
	case golden.Kind == "data":
		data := golden.Result
		if data == nil {
			data = json.RawMessage("null")
		}
		return compareFindings([]json.RawMessage{data}, reply.Findings)
	}
	findings := reply.Findings
	if slices.ContainsFunc(golden.Expected, hasFix) {
		attached, err := attachReplayedFixes(recorded, findings)
		if err != nil {
			return &outcome{why: err.Error()}
		}
		findings = attached
	}
	if difference := compareFindings(golden.Expected, findings); difference != nil {
		return difference
	}
	if golden.Checker == "maint" && (golden.Entry == "scan" || golden.Entry == "scanChangedFiles") {
		if canonical(withoutMapMarkers(golden.Result)) != canonical(reply.Result) {
			return &outcome{why: "result: " + firstDifference(canonical(withoutMapMarkers(golden.Result)), canonical(reply.Result))}
		}
	}
	return nil
}

func hasFix(finding json.RawMessage) bool {
	var withFix struct {
		Fix json.RawMessage `json:"fix"`
	}
	return json.Unmarshal(finding, &withFix) == nil && withFix.Fix != nil
}

// canonical is JSON.stringify(JSON.parse(text)): key order kept, escapes and number forms unified.
func canonical(text []byte) string {
	return canonicalJSON(text, nil)
}

func canonicalJSON(text []byte, transform func(*jsv.Object) *jsv.Object) string {
	if len(text) == 0 {
		return ""
	}
	value, err := jsv.Parse(string(text))
	if err != nil {
		return string(text)
	}
	if object, ok := value.(*jsv.Object); ok && transform != nil {
		value = transform(object)
	}
	return asRecordedOnWindows(jsv.MustStringify(value, 0))
}

// The recording wraps a JavaScript Map's entries in {"$map": ...}; Go writes the entries alone.
func withoutMapMarkers(recorded []byte) []byte {
	value, err := jsv.Parse(string(recorded))
	if err != nil {
		return recorded
	}
	if object, ok := value.(*jsv.Object); ok {
		for _, key := range object.Keys() {
			if wrapper, isObject := object.Get(key).(*jsv.Object); isObject {
				if entries, isMap := wrapper.Get("$map").([]any); isMap {
					object.Set(key, entries)
				}
			}
		}
	}
	return []byte(jsv.MustStringify(value, 0))
}

func compareFindings(expected, actual []json.RawMessage) *outcome {
	for index := range max(len(expected), len(actual)) {
		var want, got string
		if index < len(expected) {
			want = canonicalJSON(expected[index], sourcetest.ExpectedFinding)
		}
		if index < len(actual) {
			got = canonical(actual[index])
		}
		if want == got {
			continue
		}
		why := fmt.Sprintf("finding %d of %d expected, %d got: %s", index+1, len(expected), len(actual), findingDifference(want, got))
		return &outcome{why: why, findings: append([]json.RawMessage{}, actual...)}
	}
	return nil
}

// Compare canonical fields without losing the existing check for key order.
func findingDifference(want, got string) string {
	var before, after map[string]json.RawMessage
	if json.Unmarshal([]byte(want), &before) != nil || json.Unmarshal([]byte(got), &after) != nil {
		return firstDifference(want, got)
	}
	var fields []string
	for name, value := range before {
		if !bytes.Equal(value, after[name]) {
			fields = append(fields, name)
		}
	}
	for name := range after {
		if _, had := before[name]; !had {
			fields = append(fields, name)
		}
	}
	if len(fields) == 0 {
		return firstDifference(want, got)
	}
	slices.Sort(fields)
	field := fields[0]
	return fmt.Sprintf("changed fields %s; %s: %s", strings.Join(fields, ", "), field, firstDifference(string(before[field]), string(after[field])))
}

func TestReplayRequiresReviewedSafetyWithoutChangingEdits(t *testing.T) {
	const before = `{"ruleId":"http-call-without-timeout","fix":{"changes":[{"after":"fetch()"}],"safety":"safe"}}`
	const after = `{"ruleId":"http-call-without-timeout","fix":{"changes":[{"after":"fetch()"}],"requiresReview":true,"safety":"unsafe","safetyReason":"A new timeout can interrupt a long request or a streaming response."}}`
	compare := func(actual string) *outcome {
		return compareFindings([]json.RawMessage{json.RawMessage(before)}, []json.RawMessage{json.RawMessage(actual)})
	}
	if difference := compare(after); difference != nil {
		t.Fatal(difference.why)
	}
	for _, invalid := range []string{before, strings.Replace(after, "fetch()", "send()", 1), strings.Replace(after, "a long request", "anything", 1)} {
		if compare(invalid) == nil {
			t.Errorf("accepted unexpected fix: %s", invalid)
		}
	}
}

func TestReplayFindingDifference(t *testing.T) {
	want := `{"line":1,"fix":{"note":"previous"},"ruleId":"one"}`
	got := `{"column":5,"fix":{"note":"updated"},"ruleId":"one"}`
	if diff := findingDifference(want, got); !strings.Contains(diff, "changed fields column, fix, line") {
		t.Fatal(diff)
	}
	if diff := findingDifference(want, ""); !strings.Contains(diff, "previous") {
		t.Fatal(diff)
	}
}

// The cases were recorded on Windows, where hosts write backslashes and a path can climb to another drive's root.
// Elsewhere both sides are compared without either.
func asRecordedOnWindows(text string) string {
	if runtime.GOOS == "windows" {
		return text
	}
	text = strings.ReplaceAll(text, `"/loadwise-markerless`, `"/C:/loadwise-markerless`)
	return strings.ReplaceAll(text, `\\`, "/")
}

// firstDifference shows both texts around the first byte that differs.
func firstDifference(want, got string) string {
	at := 0
	for at < min(len(want), len(got)) && want[at] == got[at] {
		at++
	}
	around := func(text string) string {
		return strings.ToValidUTF8(text[max(0, at-60):min(len(text), at+100)], "")
	}
	return fmt.Sprintf("want ...%s... got ...%s...", around(want), around(got))
}
