package checkrun

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

func TestActionsReportText(t *testing.T) {
	root := t.TempDir()
	const plain = "##[test].ts\n  :: text\nstd::string\n"
	const escaped = "##\uFFFD[test].ts\n\uFFFD  :: text\nstd::string\n"
	for _, actions := range []string{"true", "false"} {
		t.Run(actions, func(t *testing.T) {
			getenv := func(name string) string {
				switch name {
				case "GITHUB_ACTIONS":
					return actions
				case "LOADWISE_SKIP_EDITOR_REFRESH":
					return "1"
				}
				return ""
			}
			argv := []string{"check", "--only", "perf"}
			check, err := lwconfig.ParseCommandLine(argv, root, getenv)
			if err != nil {
				t.Fatal(err)
			}
			ctx := &Context{
				Options: Options{Cwd: root, Argv: argv, Getenv: getenv},
				Plan:    &plan.Plan{Check: check, Directory: check.Directory},
				Env:     newEnv(root, nil), Getenv: getenv,
			}
			want := plain
			if actions == "true" {
				want = escaped
			}
			child := &text.ChildRun{Stdout: plain}
			combined, err := ctx.checkOutput([]*text.ChildRun{child}, nil)
			if err != nil || !strings.Contains(combined.Stdout, want) {
				t.Errorf("combined report: %v, %v, want %q", combined, err, want)
			}
			checker := standaloneRun{context: ctx, setup: scanSetup{verdicts: &verdictGuard{}}, args: &standaloneArgs{format: "text"}}
			standalone, err := checker.result(child)
			if err != nil || standalone.Stdout != want {
				t.Errorf("standalone report: %v, %v, want %q", standalone, err, want)
			}
			for _, format := range []string{"json", "sarif", "github"} {
				checker.args.format = format
				structured, err := checker.result(child)
				if err != nil || structured.Stdout != plain {
					t.Errorf("%s report: %v, %v, want exact input", format, structured, err)
				}
			}
		})
	}
}
