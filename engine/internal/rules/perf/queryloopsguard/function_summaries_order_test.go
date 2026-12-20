package queryloopsguard

import (
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// `check` validates its argument by itself and calls `relay`; `relay` validates only through `check`.
const mutualValidators = `import { isValidObjectId } from 'mongoose';
export function check(id: string): void {
  if (!isValidObjectId(id)) throw new Error('bad');
  relay(id);
}
export function relay(id: string): string {
  check(id);
  return id;
}
export function plain(id: string): string {
  if (!isValidObjectId(id)) throw new Error('bad');
  return id;
}
`

func validatorProgram(t *testing.T) (*rule.Program, map[string]model.FunctionWithBody) {
	t.Helper()
	const filename = "/repo/src/validators.ts"
	const mongoose = "/repo/node_modules/mongoose/index.d.ts"
	files := vfstest.FromMap(map[string]string{
		filename: mutualValidators,
		mongoose: "export declare function isValidObjectId(value: unknown): boolean;",
	}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: &tsoptions.ParsedCommandLine{ParsedConfig: &core.ParsedOptions{
			FileNames: []string{filename}, CompilerOptions: &core.CompilerOptions{NoLib: core.TSTrue},
		}},
		Host:           compiler.NewCompilerHost("/repo", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	typeChecker, release := program.GetTypeChecker(t.Context())
	scan := &rule.Scan{CurrentDirectory: "/repo", FS: files, Policy: &rule.Policy{}}
	job := &rule.Program{Scan: scan, TS: program, Checker: typeChecker, FS: files, Options: program.Options()}
	untrack := job.Track()
	t.Cleanup(func() {
		untrack()
		release()
	})
	functions := map[string]model.FunctionWithBody{}
	for _, statement := range tsx.Statements(program.GetSourceFile(filename).AsNode()) {
		if ast.IsFunctionDeclaration(statement) {
			functions[statement.Name().Text()] = statement
		}
	}
	return job, functions
}

// The placeholder makes the result depend on which helper is asked first, as in TypeScript, so the serial scan keeps
// that answer and shards that asked in another order must disagree in their decisions.
func TestMutuallyRecursiveValidationsDecideQueryOrder(t *testing.T) {
	throws := []model.Validation{{ParameterIndex: 0, Kind: model.ValidationKindID, Mode: model.ValidationModeThrows}}
	returns := []model.Validation{{ParameterIndex: 0, Kind: model.ValidationKindID, Mode: model.ValidationModeReturns}}
	want := map[string]map[string][]model.Validation{
		"check": {"check": throws, "relay": {}},
		"relay": {"check": throws, "relay": returns},
	}
	decisions := map[string]map[string]string{}
	for _, first := range []string{"check", "relay"} {
		job, functions := validatorProgram(t)
		reader := functionSummariesCreateSummaries(job)
		reader.validationsOf(functions[first])
		got := map[string][]model.Validation{
			"check": reader.validationsOf(functions["check"]),
			"relay": reader.validationsOf(functions["relay"]),
		}
		if !reflect.DeepEqual(got, want[first]) {
			t.Fatalf("%s first: validations %+v, want %+v", first, got, want[first])
		}
		decisions[first] = job.Decisions()
	}
	conflicts := 0
	for key, value := range decisions["check"] {
		other, found := decisions["relay"][key]
		if !found {
			t.Fatalf("decision %q missing when relay is asked first", key)
		}
		if other != value {
			conflicts++
		}
	}
	if len(decisions["check"]) != 2 || len(decisions["relay"]) != 2 || conflicts != 1 {
		t.Fatalf("orders must conflict on relay alone: %+v and %+v", decisions["check"], decisions["relay"])
	}
}

func TestValidationsDecideAlikeWithoutRecursion(t *testing.T) {
	job, functions := validatorProgram(t)
	reader := functionSummariesCreateSummaries(job)
	reader.validationsOf(functions["plain"])
	for key, value := range job.Decisions() {
		if !strings.Contains(key, ".validations:/repo/src/validators.ts:") || value != "0:id:returns\n" {
			t.Fatalf("decision %q = %q", key, value)
		}
	}
	if len(job.Decisions()) != 1 {
		t.Fatalf("decisions: %+v", job.Decisions())
	}
}
