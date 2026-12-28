package syntaxops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The trials of lib/shared/fix/fix-private-types.ts: an application that checks cleanly, the same with two types made
// private, where only the one another module's emitted declaration must name is an error, and a config the recipe
// does not verify.
func TestProjectErrorsOfPrivateTypes(t *testing.T) {
	project := t.TempDir()
	write := func(name, text string) string {
		file := filepath.Join(project, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	config := write("tsconfig.json", `{"compilerOptions":{"target":"es2022","skipLibCheck":true,"types":[]},"include":["src"]}`)
	store := write("src/store.ts", strings.Join([]string{
		"export interface ResponseData { value: string }",
		"export function read(): ResponseData { return { value: \"ok\" }; }",
		"export type Options = { mode: string };",
		"export function consume(options: Options): string { return options.mode; }",
	}, "\n"))
	write("src/index.ts", `import {read, consume} from "./store"; export class Api { result() { return read(); } } consume({mode:"safe"});`)
	check := func(run, configFile string, overrides ...textFile) projectErrorsResult {
		t.Helper()
		result, err := projectErrors(projectErrorsInput{Config: configFile, Overrides: overrides, Run: run})
		if err != nil {
			t.Fatal(err)
		}
		return result.(projectErrorsResult)
	}

	if baseline := check("private-types", config); len(baseline.Roots) != 2 || len(baseline.Errors) != 0 {
		t.Fatalf("baseline = %+v, want two roots and no errors", baseline)
	}
	private := strings.Join([]string{
		"interface ResponseData { value: string }",
		"export function read(): ResponseData { return { value: \"ok\" }; }",
		"type Options = { mode: string };",
		"export function consume(options: Options): string { return options.mode; }",
	}, "\n")
	trial := check("private-types", config, textFile{store, &private})
	if len(trial.Errors) == 0 {
		t.Fatal("a private type that an emitted declaration names is no error")
	}
	for _, found := range trial.Errors {
		if !strings.Contains(found.Message, "'ResponseData'") || strings.Contains(found.Message, "'Options'") {
			t.Errorf("TS%d: %s", found.Code, found.Message)
		}
	}

	solution := write("tsconfig.solution.json", `{"files":[],"references":[{"path":"./tsconfig.json"}]}`)
	if refused := check("solution", solution); refused.Roots != nil {
		t.Errorf("roots of a config with project references = %v, want none", refused.Roots)
	}
}
