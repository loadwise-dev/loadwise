package engine

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestPlanShardsBalancesLargestFirst(t *testing.T) {
	sizes := []int{10, 70, 20, 30, 40, 50, 60}
	names := []string{"a", "b", "c", "d", "e", "f", "g"}
	// By size: b70 g60 f50 e40 d30 c20 a10, each to the lightest shard.
	got := planShards(sizes, names, 3)
	want := [][]int{{0, 1, 2}, {3, 6}, {4, 5}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planShards = %v, want %v", got, want)
	}
}

func TestPlanShardsGivesAGiantFileItsOwnShard(t *testing.T) {
	sizes := []int{5, 5, 1000, 5, 5, 5}
	names := []string{"a", "b", "generated", "c", "d", "e"}
	got := planShards(sizes, names, 2)
	want := [][]int{{2}, {0, 1, 3, 4, 5}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planShards = %v, want %v", got, want)
	}
}

func TestPlanShardsBreaksTiesByNameThenPosition(t *testing.T) {
	sizes := []int{7, 7, 7, 7}
	names := []string{"z", "b", "b", "a"}
	// Order: a(3), b(1), b(2), z(0); equal loads go to the first shard.
	got := planShards(sizes, names, 2)
	want := [][]int{{2, 3}, {0, 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("planShards = %v, want %v", got, want)
	}
	for range 20 {
		if again := planShards(sizes, names, 2); !reflect.DeepEqual(again, got) {
			t.Fatalf("planShards is not deterministic: %v then %v", got, again)
		}
	}
}

func TestPlanShardsCoversEveryItemOnce(t *testing.T) {
	sizes := make([]int, 101)
	names := make([]string, len(sizes))
	for index := range sizes {
		sizes[index] = (index * 37) % 23
		names[index] = string(rune('a' + index%26))
	}
	seen := map[int]bool{}
	for _, shard := range planShards(sizes, names, 8) {
		for position, index := range shard {
			if seen[index] {
				t.Fatalf("item %d is planned twice", index)
			}
			seen[index] = true
			if position > 0 && shard[position-1] > index {
				t.Fatalf("shard %v is not in input order", shard)
			}
		}
	}
	if len(seen) != len(sizes) {
		t.Fatalf("planned %d of %d items", len(seen), len(sizes))
	}
}

func TestFixedShardCount(t *testing.T) {
	inputs := make([]programInput, 3)
	t.Setenv(programCheckersVariable, "8")
	if got := shardCount(inputs, shardBudget{cores: 2, forkBytes: 0}); got != 3 {
		t.Fatalf("a fixed count above the inputs gives %d shards, want 3", got)
	}
	t.Setenv(programCheckersVariable, "1")
	if got := shardCount(inputs, shardBudget{cores: 16, forkBytes: -1}); got != 1 {
		t.Fatalf("a fixed count of 1 gives %d shards", got)
	}
}

// sizedInputs is count inputs of size bytes each.
func sizedInputs(count, size int) []programInput {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: "/p/a.ts"}, strings.Repeat(" ", size), core.ScriptKindTS)
	inputs := make([]programInput, count)
	for index := range inputs {
		inputs[index] = programInput{file: file}
	}
	return inputs
}

func TestShardCountWithinTheBudget(t *testing.T) {
	t.Setenv(programCheckersVariable, "")
	os.Unsetenv(programCheckersVariable)
	// 5000 files of 5 KB: 25 MB, about Twenty's largest programs.
	inputs := sizedInputs(5000, 5000)
	fork := estimatedForkBytes(25_000_000)
	cases := []struct {
		name   string
		budget shardBudget
		want   int
	}{
		{"every core, memory unknown", shardBudget{cores: 20, forkBytes: -1}, 19},
		{"the cores of one of five programs", shardBudget{cores: 4, forkBytes: -1}, 4},
		{"memory for two forks", shardBudget{cores: 20, forkBytes: 2*fork + 1}, 3},
		{"no memory for a fork", shardBudget{cores: 20, forkBytes: 0}, 1},
		{"a single core", shardBudget{cores: 1, forkBytes: 1 << 40}, 1},
	}
	for _, testCase := range cases {
		if got := shardCount(inputs, testCase.budget); got != testCase.want {
			t.Errorf("%s: %d shards, want %d", testCase.name, got, testCase.want)
		}
	}
	if got := shardCount(sizedInputs(300, 10), shardBudget{cores: 20, forkBytes: -1}); got != 1 {
		t.Errorf("a program under two shards of minimumShardFiles gives %d shards", got)
	}
}

func TestProgramShardBudgetSplitsTheSlots(t *testing.T) {
	slots := cap(analysisSlots())
	if got := programShardBudget(1).cores; got != slots {
		t.Fatalf("one program gets %d cores, want %d", got, slots)
	}
	if got := programShardBudget(slots * 2).cores; got != 1 {
		t.Fatalf("more programs than slots get %d cores each, want 1", got)
	}
	run := &scanRun{request: &protocol.Request{Concurrency: 5, Jobs: make([]protocol.Job, 17)}}
	if got := run.programsAtOnce(); got != 5 {
		t.Fatalf("programsAtOnce = %d, want the concurrency 5", got)
	}
	run.request.Jobs = run.request.Jobs[:2]
	if got := run.programsAtOnce(); got != 2 {
		t.Fatalf("programsAtOnce = %d, want the 2 jobs", got)
	}
}

var fixturePlans = rule.NewObject()

// mergeFixture is three files as shards leave them: notes, skipped files, findings with plans, unresolved packages.
func mergeFixture() []fileResult {
	finding := func(plans bool) *rule.Finding {
		finding := &rule.Finding{}
		if plans {
			finding.Plans = fixturePlans
		}
		return finding
	}
	failed := protocol.SkippedFile{File: "/p/b.ts", Reason: "boom"}
	unparsed := protocol.SkippedFile{File: "/p/c.ts", Reason: "syntax", Unparsed: &protocol.Unparsed{Reasons: []string{"syntax"}}}
	return []fileResult{
		{
			steps: []fileStep{{notes: []rule.Note{{Line: "memo note"}, {Key: "k", Line: "keyed"}}}},
			groups: []protocol.FindingGroup{
				{File: "/p/a.ts", Analyzer: "performance", Findings: []*rule.Finding{finding(false), finding(true)}},
			},
			unresolved: []string{"pg", "knex"},
			scanned:    "/p/a.ts",
		},
		{
			steps: []fileStep{
				{notes: []rule.Note{{Line: "panic"}}, skipped: &failed, pillar: "security", note: "Note: failed"},
				{notes: []rule.Note{{Line: "memo note"}, {Key: "k", Line: "keyed again"}}, skipped: &failed, pillar: "security", note: "Note: failed"},
			},
			groups:     []protocol.FindingGroup{{File: "/p/b.ts", Analyzer: "reliability", Findings: []*rule.Finding{finding(true)}}},
			unresolved: []string{"redis", "pg"},
			scanned:    "/p/b.ts",
		},
		{steps: []fileStep{{notes: []rule.Note{{Line: "before unparsed"}}}}, unparsed: &unparsed},
	}
}

func newMergeOutcome() *protocol.Outcome {
	return &protocol.Outcome{AnalyzerSkips: map[string][]protocol.SkippedFile{}}
}

func TestMergeResultsReplaysTheSerialOrder(t *testing.T) {
	program := &rule.Program{}
	program.Note("setup")
	outcome := newMergeOutcome()
	plans := mergeResults(program, mergeFixture(), outcome, 1)

	wantNotes := []rule.Note{
		{Line: "setup"}, {Line: "memo note"}, {Key: "k", Line: "keyed"}, {Line: "panic"}, {Line: "Note: Note: failed"},
		{Line: "memo note"}, {Line: "before unparsed"},
	}
	if got := program.TakeKeyedNotes(); !reflect.DeepEqual(got, wantNotes) {
		t.Fatalf("notes = %+v, want %+v", got, wantNotes)
	}
	if got := outcome.AnalyzerSkips["security"]; len(got) != 1 {
		t.Fatalf("a repeated skip is recorded once, got %+v", got)
	}
	if len(outcome.SkippedFiles) != 1 || outcome.SkippedFiles[0].Unparsed.NoteAt != 7 {
		t.Fatalf("the unparsed file is placed after the notes before it: %+v", outcome.SkippedFiles)
	}
	wantPlans := []protocol.Plan{{Finding: 1, Plans: fixturePlans}, {Finding: 2, Plans: fixturePlans}}
	if !reflect.DeepEqual(plans, wantPlans) {
		t.Fatalf("plans = %+v, want %+v", plans, wantPlans)
	}
	if want := []string{"pg", "knex", "redis"}; !reflect.DeepEqual(outcome.UnresolvedPackages, want) {
		t.Fatalf("unresolved = %v, want %v", outcome.UnresolvedPackages, want)
	}
	if want := []string{"/p/a.ts", "/p/b.ts"}; !reflect.DeepEqual(outcome.Scanned, want) {
		t.Fatalf("scanned = %v, want %v", outcome.Scanned, want)
	}
	if len(outcome.Groups) != 2 || outcome.Groups[1].File != "/p/b.ts" {
		t.Fatalf("groups = %+v", outcome.Groups)
	}
}

func TestMergeResultsDropsAPlainLineEveryShardPrinted(t *testing.T) {
	program := &rule.Program{}
	outcome := newMergeOutcome()
	mergeResults(program, mergeFixture(), outcome, 4)
	want := []rule.Note{
		{Line: "memo note"}, {Key: "k", Line: "keyed"}, {Line: "panic"}, {Line: "Note: Note: failed"}, {Line: "before unparsed"},
	}
	if got := program.TakeKeyedNotes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("notes = %+v, want %+v", got, want)
	}
	if got := outcome.SkippedFiles[0].Unparsed.NoteAt; got != 5 {
		t.Fatalf("noteAt = %d, want 5", got)
	}
}

// Two shards that each reached a service query first both claim it; the serial scan reports it from the earlier file
// only, and keeps the plans of the findings after it in step.
func TestMergeResultsKeepsTheEarliestClaim(t *testing.T) {
	query, other := new(int), new(int)
	claimed := func(key any, plans bool) *rule.Finding {
		finding := rule.NewFinding("/p/service.ts", 3, 1, "rule", "message")
		finding.Claim = key
		if plans {
			finding.Plans = fixturePlans
		}
		return finding
	}
	results := []fileResult{
		{groups: []protocol.FindingGroup{{File: "/p/a.ts", Findings: []*rule.Finding{claimed(query, false)}}}, claims: []any{query}},
		{groups: []protocol.FindingGroup{{File: "/p/b.ts", Findings: []*rule.Finding{claimed(query, true)}}}, claims: []any{query}},
		{groups: []protocol.FindingGroup{{File: "/p/c.ts", Findings: []*rule.Finding{claimed(query, false), claimed(other, true)}}}, claims: []any{query, other}},
	}
	outcome := newMergeOutcome()
	plans := mergeResults(&rule.Program{}, results, outcome, 2)
	if len(outcome.Groups) != 2 || outcome.Groups[0].File != "/p/a.ts" || outcome.Groups[1].File != "/p/c.ts" {
		t.Fatalf("groups = %+v", outcome.Groups)
	}
	if got := outcome.Groups[1].Findings; len(got) != 1 || got[0].Claim != other {
		t.Fatalf("c.ts findings = %+v", got)
	}
	if original := results[2].groups[0].Findings; len(original) != 2 || original[0].Claim != query || original[1].Claim != other {
		t.Fatal("filtering an earlier claim changed the shard's findings")
	}
	if want := []protocol.Plan{{Finding: 1, Plans: fixturePlans}}; !reflect.DeepEqual(plans, want) {
		t.Fatalf("plans = %+v, want %+v", plans, want)
	}
}

func BenchmarkMergeResultsAfterClaim(benchmark *testing.B) {
	const files = 4096
	results := make([]fileResult, files)
	query := new(int)
	for index := range results {
		finding := &rule.Finding{}
		if index == 0 || index == files/2 {
			finding.Claim = query
			results[index].claims = []any{query}
		}
		results[index].groups = []protocol.FindingGroup{{Findings: []*rule.Finding{finding}}}
	}
	for benchmark.Loop() {
		outcome := newMergeOutcome()
		mergeResults(&rule.Program{}, results, outcome, 2)
		if len(outcome.Groups) != files-1 {
			benchmark.Fatal("expected only the repeated claim to be discarded")
		}
	}
}

func TestAgreeComparesTheShardsDecisions(t *testing.T) {
	if !agree([]map[string]string{{"configs": "a"}, nil, {"configs": "a", "other": "x"}}) {
		t.Fatal("shards that decided alike disagree")
	}
	if agree([]map[string]string{{"configs": "a"}, {"configs": "b"}}) {
		t.Fatal("shards that decided differently agree")
	}
	program := &rule.Program{}
	program.Decide("configs", "first")
	program.Decide("configs", "second")
	if got := program.Decisions()["configs"]; got != "first" {
		t.Fatalf("the first decision is kept, got %q", got)
	}
}

func TestTakeNotesSinceKeepsEarlierNotes(t *testing.T) {
	program := &rule.Program{}
	program.Note("first")
	mark := program.NoteCount()
	program.Note("second")
	program.NoteOnce("key", "third")
	if got := program.TakeNotesSince(mark); len(got) != 2 || got[0].Line != "second" || got[1].Key != "key" {
		t.Fatalf("TakeNotesSince = %+v", got)
	}
	if got := program.TakeKeyedNotes(); len(got) != 1 || got[0].Line != "first" {
		t.Fatalf("remaining notes = %+v", got)
	}
}
