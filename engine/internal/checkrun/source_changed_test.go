package checkrun

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func TestMergeContractRun(t *testing.T) {
	count := func(value int) *int { return &value }
	cases := []struct {
		name             string
		json             bool
		source, compared text.ChildRun
		want             text.ChildRun
		wantCount        int
	}{
		{
			name:      "text with nothing found",
			source:    text.ChildRun{Stdout: "source\n", FindingCount: count(0)},
			compared:  text.ChildRun{Stdout: "0 file(s) compared, 0 breaking change(s).\n", FindingCount: count(0)},
			want:      text.ChildRun{Stdout: "source\n0 file(s) compared, 0 breaking change(s).\n"},
			wantCount: 0,
		},
		{
			name:      "text with a breaking change",
			source:    text.ChildRun{Stdout: "source\n", Stderr: "first\n", FindingCount: count(2)},
			compared:  text.ChildRun{Code: 1, Stdout: "broke\n", Stderr: "second\n", FindingCount: count(1)},
			want:      text.ChildRun{Code: 1, Stdout: "source\nbroke\n", Stderr: "first\nsecond\n"},
			wantCount: 3,
		},
		{
			name:      "an incomplete comparison outranks the source findings",
			source:    text.ChildRun{Code: 1, Stdout: "source\n", FindingCount: count(1)},
			compared:  text.ChildRun{Code: 2, Stderr: "Skipped a: b\n", FindingCount: count(0)},
			want:      text.ChildRun{Code: 2, Stdout: "source\n", Stderr: "Skipped a: b\n"},
			wantCount: 1,
		},
		{
			name:      "JSON appends the findings and drops the compared file count",
			json:      true,
			source:    text.ChildRun{Stdout: `{"scannedFiles":3,"findings":[{"ruleId":"a"}],"engine":"go"}` + "\n"},
			compared:  text.ChildRun{Code: 1, Stdout: `{"scannedFiles":7,"findings":[{"ruleId":"b"}]}`, FindingCount: count(1)},
			want:      text.ChildRun{Code: 1, Stdout: `{"scannedFiles":3,"findings":[{"ruleId":"a"},{"ruleId":"b"}],"engine":"go"}`},
			wantCount: 2,
		},
		{
			name:      "JSON marks an incomplete comparison",
			json:      true,
			source:    text.ChildRun{Stdout: `{"scannedFiles":0,"findings":[]}`},
			compared:  text.ChildRun{Code: 2, Stdout: `{"scannedFiles":1,"findings":[],"incomplete":true}`, FindingCount: count(0)},
			want:      text.ChildRun{Code: 2, Stdout: `{"scannedFiles":0,"findings":[],"incomplete":true}`},
			wantCount: 0,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			merged, err := mergeContractRun(&testCase.source, &testCase.compared, testCase.json)
			if err != nil {
				t.Fatal(err)
			}
			if merged.Code != testCase.want.Code || merged.Stdout != testCase.want.Stdout || merged.Stderr != testCase.want.Stderr {
				t.Errorf("got %d %q %q, want %d %q %q", merged.Code, merged.Stdout, merged.Stderr,
					testCase.want.Code, testCase.want.Stdout, testCase.want.Stderr)
			}
			if merged.FindingCount == nil || *merged.FindingCount != testCase.wantCount {
				t.Errorf("finding count %v, want %d", merged.FindingCount, testCase.wantCount)
			}
		})
	}
}

func TestChangedFixCommand(t *testing.T) {
	context := &Context{Env: &finish.Env{Path: nodepath.Posix}}
	cases := []struct {
		name, project string
		values        sourceValues
		want          string
	}{
		{"the current folder is left out", ".", sourceValues{changedSince: "HEAD"}, "npx loadwise fix --only perf --changed-since HEAD"},
		{"no project", "", sourceValues{changedSince: "HEAD"}, "npx loadwise fix --only perf --changed-since HEAD"},
		{"a relative folder", "apps/web", sourceValues{staged: true}, "npx loadwise fix --only perf ./apps/web --staged"},
		{"a value starting with a dash", ".", sourceValues{changedSince: "-x"}, "npx loadwise fix --only perf '--changed-since=-x'"},
		{"config and workspaces", ".", sourceValues{staged: true, loadwiseConfig: "loadwise.config.json", workspace: []string{"web", "-api"}},
			"npx loadwise fix --only perf --config loadwise.config.json --workspace web '--workspace=-api' --staged"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := context.fixAllCommand("perf", testCase.project, testCase.values); got != testCase.want {
				t.Errorf("got %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestFixCommandsKeepOptionLikePaths(t *testing.T) {
	context := &Context{Env: &finish.Env{Path: nodepath.Posix}}
	args, err := parseStandalone(perfCommand, []string{
		"--project=-app", "--workspace=web", "--workspace=-api", "--loadwise-config=-scan.json",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	standalone := &standaloneRun{context: context, args: args}
	values := sourceValues{workspace: []string{"web", "-api"}, loadwiseConfig: "-scan.json"}
	const want = "npx loadwise perf -p ./-app --workspace web '--workspace=-api' '--loadwise-config=-scan.json'"
	if got := context.fixAllCommand(perfCommand, "-app", values); got != want {
		t.Errorf("check produced %q, want %q", got, want)
	}
	if got := standalone.fixCommand(perfCommand, args.text("project")); got != want {
		t.Errorf("standalone produced %q, want %q", got, want)
	}
}

func TestMaintFixCommandKeepsOptionLikePaths(t *testing.T) {
	config, loadwiseConfig := "-policy.json", "-scan.json"
	values := text.MaintValues{Config: &config, LoadwiseConfig: &loadwiseConfig, Workspace: []string{"web", "-api"}}
	const want = "npx loadwise maint ./-app '--config=-policy.json' '--loadwise-config=-scan.json' --workspace web '--workspace=-api'"
	if got := text.MaintFixCommand("-app", values, false); got != want {
		t.Errorf("maint produced %q, want %q", got, want)
	}
	if got := text.MaintFixCommand("agent", text.MaintValues{}, false); got != "npx loadwise maint ./agent" {
		t.Errorf("agent folder collides with the maint subcommand: %q", got)
	}
}

func TestPrismaFileUnderStopsAtTheFolderName(t *testing.T) {
	scope := &changedFiles{map[string][]changes.LineRange{
		system.FileKey("/repo/app2/schema.prisma"):       nil,
		system.FileKey("/repo/other/schema") + ".Prisma": nil,
	}}
	if !scope.hasPrismaFileUnder("/repo/other") {
		t.Error("mixed-case Prisma extension was ignored")
	}
	for root, want := range map[string]bool{"/repo/app": false, "/repo/app2": true, "/repo": true} {
		if got := scope.hasPrismaFileUnder(root); got != want {
			t.Errorf("%s: got %v, want %v", root, got, want)
		}
	}
}
