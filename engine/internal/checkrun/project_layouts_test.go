package checkrun

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const membershipCheck = `export function check(keys: string[], payload: string) {
  const ids: string[] = JSON.parse(payload);
  return keys.map((key) => ids.includes(key));
}`

type layoutReport struct {
	Findings []struct {
		File, RuleID string
		Line         int
		Fix          json.RawMessage
	}
	ScannedFiles int
	Engine       string
	SkippedFiles []struct{ File, Reason string }
}

type layoutRun struct {
	code   int
	stderr string
	report layoutReport
}

func (run layoutRun) found() []string {
	found := []string{}
	for _, finding := range run.report.Findings {
		found = append(found, fmt.Sprintf("%s %s %d", finding.File, finding.RuleID, finding.Line))
	}
	slices.Sort(found)
	return found
}

// runLayout runs one checker's command (perf, rel, ...) on a project of these files.
func runLayout(t *testing.T, files map[string]string, command string, args ...string) layoutRun {
	t.Helper()
	if _, ok := files["loadwise.config.json"]; !ok {
		files["loadwise.config.json"] = `{}`
	}
	project := writeProject(t, files)
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	environment := modeEnvironment(t.TempDir())
	result, err := RunStandalone(Options{Cwd: project, PackageRoot: packageRoot,
		Argv: append([]string{command, "--json", "--all-findings"}, args...),
		Getenv: func(name string) string {
			if name == "LOADWISE_BATCH_SOURCE_BYTES" {
				return os.Getenv(name)
			}
			return environment(name)
		}})
	if err != nil {
		t.Fatal(err)
	}
	run := layoutRun{code: result.Code, stderr: neutralPaths(result.Stderr, project)}
	if err := json.Unmarshal([]byte(result.Stdout), &run.report); err != nil {
		t.Fatalf("%v: %s%s", err, result.Stdout, result.Stderr)
	}
	for index, finding := range run.report.Findings {
		run.report.Findings[index].File = filepath.ToSlash(finding.File)
	}
	return run
}

func TestCheckRecoversJSXInTypeScriptAndNotesItOnce(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json":  `{"dependencies":{"react":"*"}}`,
		"tsconfig.json": `{"compilerOptions":{"jsx":"preserve","target":"ES2022","types":[]}}`,
		"view.ts":       `export const view = <img src="photo.png" />;`,
	})
	result := runMode(t, project, []string{"--only", "perf,rel,maint,a11y", "--json", "--all-findings"})
	if strings.Count(result.Stderr, "Scanned as TSX") != 1 || !strings.Contains(result.Stderr, "view.ts") {
		t.Errorf("expected a single note about view.ts, got %s", result.Stderr)
	}
	var report struct{ Accessibility layoutReport }
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatal(err)
	}
	findings := report.Accessibility.Findings
	if len(findings) != 1 || findings[0].RuleID != "a11y-img-missing-alt" || findings[0].File != "view.ts" || findings[0].Line != 1 {
		t.Errorf("unexpected accessibility findings: %+v", findings)
	}
}

// The membership rule needs the array type, so each finding proves that its type import resolved.
func TestBaseURLImportsResolve(t *testing.T) {
	sources := map[string]string{
		"src/lib/types.ts": "export type Ids = string[];",
		"src/app/types.ts": "export type AppIds = string[];",
		"src/index.ts": `import type { Ids } from 'lib/types';
import type { AppIds } from '@app/types';
export function check(keys: string[], payload: string) {
  const ids: Ids = JSON.parse(payload);
  return keys.map((key) => ids.includes(key));
}
export function checkApp(keys: string[], payload: string) {
  const ids: AppIds = JSON.parse(payload);
  return keys.map((key) => ids.includes(key));
}`,
	}
	const target = `"target":"es2022","module":"commonjs"`
	both := []string{"src/index.ts array-repeated-membership 5", "src/index.ts array-repeated-membership 9"}
	for name, test := range map[string]struct {
		configs map[string]string
		want    []string
	}{
		"own baseUrl": {map[string]string{
			"tsconfig.json": `{"compilerOptions":{"baseUrl":"./src","paths":{"@app/*":["app/*"]},` + target + `},"include":["src"]}`,
		}, both},
		"inherited baseUrl": {map[string]string{
			"config/base.json": `{"compilerOptions":{"baseUrl":"../src",` + target + `}}`,
			"tsconfig.json": `{"extends":"./config/base.json","compilerOptions":{"paths":{"@app/*":["app/*"]}},` +
				`"include":["src"]}`,
		}, both},
		// A wildcard of the config replaces the implicit lookup, so lib/types no longer resolves.
		"explicit wildcard wins": {map[string]string{
			"tsconfig.json": `{"compilerOptions":{"baseUrl":"./src","paths":{"*":["missing/*","vendor/*"],"@app/*":["app/*"]},` +
				target + `},"include":["src"]}`,
		}, both[1:]},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{}
			for _, group := range []map[string]string{sources, test.configs} {
				for file, contents := range group {
					files[file] = contents
				}
			}
			run := runLayout(t, files, "perf", "-p", "tsconfig.json")
			if got := run.found(); !slices.Equal(got, test.want) || strings.Contains(run.stderr, "Note:") {
				t.Errorf("findings = %v, want %v, stderr %q", got, test.want, run.stderr)
			}
		})
	}
}

// Options TypeScript 7 removed or deprecated do not stop a scan, and node10 keeps resolving a folder import.
func TestRemovedCompilerOptionsStillScan(t *testing.T) {
	const source = `import type { Ids } from './lib';
export function check(keys: string[], payload: string) {
  const ids: Ids = JSON.parse(payload);
  return keys.map((key) => ids.includes(key));
}`
	const modern = `"target":"es2022","module":"commonjs"`
	for name, options := range map[string]string{
		"esModuleInterop false":              `"esModuleInterop":false,` + modern,
		"allowSyntheticDefaultImports false": `"allowSyntheticDefaultImports":false,` + modern,
		"alwaysStrict false":                 `"alwaysStrict":false,` + modern,
		"downlevelIteration":                 `"downlevelIteration":true,` + modern,
		"outFile":                            `"outFile":"out.js","target":"es2022","module":"amd","moduleResolution":"node10"`,
		"node10":                             `"moduleResolution":"node10",` + modern,
		"node alias":                         `"moduleResolution":"node","target":"es2022","module":"esnext"`,
		"umd":                                `"moduleResolution":"node10","target":"es2022","module":"umd"`,
		"system":                             `"moduleResolution":"node10","target":"es2022","module":"system"`,
		"es5 with lib":                       `"target":"es5","lib":["es2022"],"module":"commonjs"`,
		"classic":                            `"moduleResolution":"classic",` + modern,
		"importsNotUsedAsValues":             `"importsNotUsedAsValues":"error","module":"commonjs"`,
		"preserveValueImports":               `"preserveValueImports":true,"module":"commonjs"`,
		"suppressExcessPropertyErrors":       `"suppressExcessPropertyErrors":true,"module":"commonjs"`,
		"keyofStringsOnly":                   `"keyofStringsOnly":true,` + modern,
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{
				"tsconfig.json": `{"compilerOptions":{` + options + `},"include":["src"]}`,
				"src/index.ts":  source,
			}
			// Classic resolution never looks in a folder, so that case imports nothing.
			if name == "classic" {
				files["src/index.ts"] = membershipCheck
			} else {
				files["src/lib/index.ts"] = "export type Ids = string[];"
			}
			run := runLayout(t, files, "perf", "-p", "tsconfig.json")
			want := "src/index.ts array-repeated-membership 4"
			if name == "classic" {
				want = "src/index.ts array-repeated-membership 3"
			}
			if got := run.found(); !slices.Equal(got, []string{want}) || run.stderr != "" {
				t.Errorf("findings = %v, stderr %q", got, run.stderr)
			}
		})
	}
}

func TestUninstalledWorkspaceSiblingsResolveToTheirSource(t *testing.T) {
	t.Run("one config over the workspace", func(t *testing.T) {
		run := runLayout(t, map[string]string{
			"package.json":                 `{"private":true,"workspaces":["packages/*"]}`,
			"tsconfig.json":                `{"compilerOptions":{"target":"ES2022","strict":true,"allowJs":true},"include":["packages"]}`,
			"packages/common/package.json": `{"name":"@scope/common","main":"dist/index.js"}`,
			"packages/common/src/log.ts": "async function send(message: string): Promise<void> {}\n" +
				"export const Log = { warn: (message: string) => send(message) };",
			"packages/app/package.json": `{"name":"@scope/app"}`,
			"packages/app/src/use.ts":   "import { Log } from '@scope/common/log';\nexport async function run() {\n  Log.warn('x');\n}",
		}, "rel", "-p", ".")
		if got := run.found(); !slices.Contains(got, "packages/app/src/use.ts floating-promise 3") {
			t.Errorf("findings = %v, stderr %q", got, run.stderr)
		}
	})
	t.Run("two workspaces with the same names", func(t *testing.T) {
		files := map[string]string{}
		for mode, declaration := range map[string]string{"sync": "export function send() {}", "async": "export async function send() {}"} {
			files[mode+"/package.json"] = `{"private":true,"workspaces":["packages/*"]}`
			files[mode+"/tsconfig.json"] = `{"compilerOptions":{"target":"ES2022","strict":true},"include":["packages"]}`
			files[mode+"/packages/common/package.json"] = `{"name":"@scope/common"}`
			files[mode+"/packages/common/src/index.ts"] = declaration
			files[mode+"/packages/app/package.json"] = `{"name":"@scope/app"}`
			files[mode+"/packages/app/src/use.ts"] = "import { send } from '@scope/common';\nexport async function run() { send(); }"
		}
		run := runLayout(t, files, "rel", "-p", "sync/tsconfig.json", "-p", "async/tsconfig.json")
		want := []string{"async/packages/app/src/use.ts floating-promise 2"}
		if got := run.found(); !slices.Equal(got, want) {
			t.Errorf("findings = %v, want %v, stderr %q", got, want, run.stderr)
		}
	})
}

func TestProjectShapesKeepTheirFindings(t *testing.T) {
	for name, test := range map[string]struct {
		files    map[string]string
		pillar   string
		args     []string
		want     []string
		scanned  int
		wantNote string
	}{
		"array binding hole keeps the JSON check": {
			files: map[string]string{
				"tsconfig.json": `{"compilerOptions":{"allowJs":true},"files":["rows.cjs"]}`,
				"rows.cjs": "exports.changed = (rows, expected) => rows.filter(([, value]) =>\n" +
					"  JSON.stringify(value) !==\n  JSON.stringify(expected));",
			},
			pillar: "perf", want: []string{"rows.cjs json-stringify-in-loop 3"}, scanned: 1,
		},
		"Vue-only project whose config lists no file": {
			files: map[string]string{
				"package.json":  `{"name":"vueonly","dependencies":{"vue":"^3.4.0"}}`,
				"tsconfig.json": `{"compilerOptions":{"strict":true},"files":[]}`,
				"src/App.vue": "<template>\n  <ul><li v-for=\"item in items\">{{ item }}</li></ul>\n</template>\n" +
					"<script setup>\nconst items = [1, 2];\n</script>\n",
			},
			pillar: "perf", want: []string{"src/App.vue vue-v-for-missing-key 2"}, scanned: 1,
		},
		"uninstalled types entry is noted": {
			files: map[string]string{
				"tsconfig.json": `{"compilerOptions":{"types":["vitest/globals"],"module":"commonjs","target":"es2022"},"include":["index.ts"]}`,
				"index.ts":      "export const answer = 42;\n",
			},
			pillar: "perf", args: []string{"-p", "tsconfig.json"}, want: []string{}, scanned: 1,
			wantNote: "Note: type libraries not installed (vitest/globals); analysis continued without them.",
		},
		"config references and overlapping configs count a file once": {
			files: map[string]string{
				"flag.ts": membershipCheck, "clean.ts": `export const message = "ok";`,
				"types.d.ts":    "export declare const label: string;",
				"one.json":      `{"compilerOptions":{"target":"ES2022"},"files":["flag.ts"]}`,
				"two.json":      `{"compilerOptions":{"target":"ES2022"},"files":["flag.ts","clean.ts","types.d.ts"]}`,
				"tsconfig.json": `{"files":[],"references":[{"path":"./one.json"},{"path":"./two.json"}]}`,
			},
			pillar: "perf", args: []string{"-p", "."}, want: []string{"flag.ts array-repeated-membership 3"}, scanned: 2,
		},
		"Angular external template": {
			files:  angularProject(),
			pillar: "perf", args: []string{"-p", "."},
			want: []string{"src/widget.ts angular-default-change-detection 2", "src/widget.ts angular-ngfor-missing-trackby 2"}, scanned: 2,
		},
		"listener held in a let": {
			files:  angularProject(),
			pillar: "rel", args: []string{"-p", "."}, want: []string{"src/handler.ts swallowed-error 3"}, scanned: 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			run := runLayout(t, test.files, test.pillar, test.args...)
			if got := run.found(); !slices.Equal(got, test.want) || run.report.ScannedFiles != test.scanned {
				t.Errorf("findings = %v (%d files), want %v (%d), stderr %q", got, run.report.ScannedFiles, test.want, test.scanned, run.stderr)
			}
			if len(run.report.SkippedFiles) != 0 || !strings.Contains(run.stderr, test.wantNote) {
				t.Errorf("skipped %v, stderr %q", run.report.SkippedFiles, run.stderr)
			}
		})
	}
}

func angularProject() map[string]string {
	return map[string]string{
		"tsconfig.json": `{"compilerOptions":{"target":"es2022","module":"commonjs","strict":true,"experimentalDecorators":true,` +
			`"types":[]},"include":["src"]}`,
		"node_modules/@angular/core/index.d.ts": "export declare function Component(metadata: object): ClassDecorator;",
		"src/node.d.ts":                         "declare const process: { on(event: string, listener: (error: unknown) => void): void };",
		"src/handler.ts": "let onCrash = (error: unknown) => { console.error(error); };\nprocess.on('uncaughtException', onCrash);\n" +
			"export async function run(work: () => Promise<void>) { try { await work(); } catch {} }",
		"src/widget.ts": "import { Component } from '@angular/core';\n" +
			"@Component({ selector: 'app-widget', templateUrl: './widget.html' })\nexport class Widget {}",
		"src/widget.html": `<li *ngFor="let item of items">{{ item }}</li>`,
	}
}

func TestAFileThatDoesNotParseIsSkippedWithExitTwo(t *testing.T) {
	run := runLayout(t, map[string]string{"bad.ts": "export const broken = ;"}, "perf", "bad.ts")
	if run.code != 2 || len(run.report.SkippedFiles) != 1 || !strings.Contains(run.stderr, "Skipped that file, which does not parse.") {
		t.Errorf("code %d, skipped %v, stderr %q", run.code, run.report.SkippedFiles, run.stderr)
	}
}

// Batching a config that is too large for memory notes it and reports the same findings.
func TestALargeConfigIsScannedInBatches(t *testing.T) {
	files := func() map[string]string {
		return map[string]string{
			"tsconfig.json":      `{"compilerOptions":{"target":"ES2022","module":"NodeNext","skipLibCheck":true,"types":[]}}`,
			"alpha/package.json": `{}`, "alpha/load.ts": membershipCheck,
			"beta/package.json": `{}`, "beta/load.ts": membershipCheck,
		}
	}
	whole := runLayout(t, files(), "perf", "-p", "tsconfig.json")
	if len(whole.found()) != 2 || strings.Contains(whole.stderr, "batches") {
		t.Fatalf("whole scan: %v, stderr %q", whole.found(), whole.stderr)
	}
	t.Setenv("LOADWISE_BATCH_SOURCE_BYTES", "50")
	batched := runLayout(t, files(), "perf", "-p", "tsconfig.json")
	if !slices.Equal(batched.found(), whole.found()) || batched.report.ScannedFiles != 2 ||
		!strings.Contains(batched.stderr, "analysed in 2 batches to fit memory") {
		t.Errorf("batched: %v (%d files), stderr %q", batched.found(), batched.report.ScannedFiles, batched.stderr)
	}
}

// A declaration file and the files that set project-wide facts are part of every batch, however large they are.
func TestBatchesKeepProjectFactsAndWarnWhenTheyExceedTheBudget(t *testing.T) {
	t.Setenv("LOADWISE_BATCH_SOURCE_BYTES", "50")
	run := runLayout(t, map[string]string{
		"tsconfig.json":      `{"compilerOptions":{"target":"ES2022","module":"NodeNext","skipLibCheck":true,"types":[]}}`,
		"types.d.ts":         "declare module \"helmet\";\ndeclare module \"express\";\n",
		"alpha/package.json": `{}`,
		"alpha/security.ts":  "import helmet from 'helmet';\nexport function setup(app: any) { app.use(helmet()); }\n",
		"beta/package.json":  `{}`,
		"beta/server.ts":     "import express from 'express';\nexport const app = express();\napp.listen(3000);\n",
	}, "sec", "-p", "tsconfig.json")
	want := []string{"beta/server.ts express-missing-helmet 3"}
	if got := run.found(); !slices.Equal(got, want) || !strings.Contains(run.stderr, "analysed in 2 batches") ||
		!strings.Contains(run.stderr, "retained declarations and project-wide roots") {
		t.Errorf("findings = %v, want %v, stderr %q", got, want, run.stderr)
	}
}

func TestAnUnknownEngineNameIsRefused(t *testing.T) {
	project := writeProject(t, map[string]string{"a.ts": "export const value = 1;\n"})
	t.Chdir(project)
	result, err := RunStandalone(Options{Cwd: project, PackageRoot: project, Argv: []string{"perf", "--engine", "unknown", "a.ts"},
		Getenv: modeEnvironment(t.TempDir())})
	if err != nil || result.Code != 2 || !strings.Contains(result.Stderr, "--engine must be auto or go.") {
		t.Errorf("result %+v, error %v", result, err)
	}
}
