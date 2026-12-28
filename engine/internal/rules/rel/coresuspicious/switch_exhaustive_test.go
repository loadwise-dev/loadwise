package coresuspicious

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestSwitchMissingCasesUseRawLiteralOrder(t *testing.T) {
	const filename = "/main.ts"
	const source = `
		type Mode = 'known' | 'z' | '\uE000' | '\u{1F600}' | 'a' | '\n';
		export function label(mode: Mode) { switch (mode) { case 'known': return 1; } }
		export function count(mode: 11 | 2 | 7 | -3 | 12) { switch (mode) { case 7: return 1; } }
		enum Stage { Known = 0, Later = 11, Soon = 2 }
		export function stageLabel(stage: Stage) { switch (stage) { case Stage.Known: return 1; } }
	`
	fileSystem := vfstest.FromMap(map[string]string{filename: source}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue, StrictNullChecks: core.TSTrue}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", fileSystem, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	job := &rule.Program{TS: program, Checker: typeChecker, Options: options, FS: fileSystem}
	context := rule.NewContext(nil, job, program.GetSourceFile(filename), "rel")
	findings := CheckSwitchExhaustive(context, "main.ts")
	want := []string{
		`"\n", "a", "z", "😀", "` + "\uE000" + `"`,
		"-3, 2, 11, 12",
		"Stage.Later, Stage.Soon",
	}
	if len(findings) != len(want) {
		t.Fatalf("got %d findings, want %d", len(findings), len(want))
	}
	for i, cases := range want {
		if message := findings[i].String("message"); !strings.Contains(message, "no case for "+cases+" and no default") {
			t.Errorf("got %q, want cases %s", message, cases)
		}
	}
}
