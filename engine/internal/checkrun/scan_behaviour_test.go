package checkrun

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

type scannedReport struct {
	ScannedFiles int
	Findings     []struct {
		File, RuleID, ContextualReason string
		Line, Column                   int
	}
}

// standaloneRun runs one checker command in the current folder, with extra environment settings over the test ones.
func commandResult(t *testing.T, project string, environment map[string]string, args ...string) *Result {
	t.Helper()
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	base := modeEnvironment(t.TempDir())
	result, err := RunStandalone(Options{Cwd: project, Argv: args, PackageRoot: packageRoot, Getenv: func(name string) string {
		if value, set := environment[name]; set {
			return value
		}
		return base(name)
	}})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func scanReport(t *testing.T, files map[string]string, args ...string) scannedReport {
	t.Helper()
	project := writeProject(t, files)
	t.Chdir(project)
	result := commandResult(t, project, nil, args...)
	var report scannedReport
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v: %s%s", err, result.Stdout, result.Stderr)
	}
	return report
}

func TestAstroColumnsCountUTF16UnitsAfterNonASCIIText(t *testing.T) {
	const text = "Café 😀<img {src} /><img { alt } /><img {...props} />"
	report := scanReport(t, map[string]string{"Page.astro": text}, "a11y", "--json", "--all-findings")
	// Two characters outside ASCII precede the first image: é is one UTF-16 unit and the emoji two.
	want := len("Cafe XX") + 1
	if len(report.Findings) != 1 || report.Findings[0].RuleID != "a11y-img-missing-alt" || report.Findings[0].Column != want {
		t.Errorf("findings = %+v, want one missing alt at column %d", report.Findings, want)
	}
}

func TestViewportPassedToAFrameThroughAFolderImportIsContextual(t *testing.T) {
	report := scanReport(t, map[string]string{
		"package.json":  "{}",
		"tsconfig.json": `{"compilerOptions":{"jsx":"preserve","module":"esnext","moduleResolution":"bundler","noLib":true,"types":[]},"include":["Page.tsx"]}`,
		"Page.tsx":      `import Frame from './frame'; export const view = <Frame head={<meta name="viewport" content="maximum-scale=1" />} />;`,
		"frame/index.tsx": "import {createPortal} from 'react-dom'; export default function Frame({head}) " +
			"{return <iframe>{createPortal(head, ref.contentDocument.head)}</iframe>}",
	}, "a11y", "--json", "--all-findings")
	found := false
	for _, finding := range report.Findings {
		if finding.RuleID == "a11y-viewport-zoom-disabled" {
			found = finding.ContextualReason != ""
		}
	}
	if !found {
		t.Errorf("findings = %+v", report.Findings)
	}
}

func TestExerciseReaderFormsStillProveContextualDuplicates(t *testing.T) {
	const variant = "export function recommendation(value: number[]) {\n" +
		"  const relevant = value.filter((item) => item > 20);\n" +
		"  const sorted = relevant.sort((first, second) => first - second);\n" +
		"  const score = sorted.reduce((total, item) => total + item, 0);\n" +
		"  if (score < 200) return { score, qualified: false };\n  return { score, qualified: true };\n}"
	const reader = "import fs from 'node:fs';\nconst directory = 'assets/code-exercises';\n" +
		"export function exerciseTexts() {\n  const names = fs.readdirSync(directory);\n  const texts: string[] = [];\n" +
		"  for (const name of names) {\n    if (name.startsWith('selection_')) {\n" +
		"      texts.push(fs.readFileSync(`${directory}/${name}`).toString());\n    }\n  }\n  return texts;\n}\n" +
		"export function exerciseMetadata(name: string) {\n" +
		"  return fs.readFileSync('./assets/code-exercises/' + name + '.info.yml', 'utf8');\n}\n"
	for name, source := range map[string]string{
		"a namespace import of fs": strings.Replace(reader, "import fs from 'node:fs'", "import * as fs from 'fs'", 1),
		"toString with utf8": strings.Replace(strings.Replace(reader, "import fs from 'node:fs'", "import fs from 'fs'", 1),
			".toString()", ".toString('utf8')", 1),
		"an encoding argument": strings.Replace(strings.Replace(reader, ".toString()", "", 1), "${name}`)", "${name}`, 'utf-8')", 1),
	} {
		t.Run(name, func(t *testing.T) {
			report := scanReport(t, map[string]string{
				"package.json":                                 `{"private":true}`,
				"tsconfig.json":                                `{"exclude":["assets/code-exercises/**"]}`,
				"routes/selection.ts":                          variant,
				"assets/code-exercises/selection_1.ts":         variant,
				"assets/code-exercises/selection_2_correct.ts": variant,
				"assets/code-exercises/selection.info.yml":     "fixes:\n  - id: 1\n    explanation: First answer\n  - id: 2\n    explanation: Second answer\n",
				"routes/exercise-texts.ts":                     source,
				"routes/use-exercise-texts.ts":                 "import { exerciseTexts } from './exercise-texts'; export const texts = exerciseTexts();",
				"scripts/package.mjs": "import { createRequire } from 'node:module';\nimport { execSync } from 'node:child_process';\n" +
					"import path from 'node:path';\nconst require = createRequire(import.meta.url);\n" +
					"const globalRoot = execSync('npm root -g', { encoding: 'utf8' }).trim();\n" +
					"export const archive = require(path.join(globalRoot, 'archiver'));\n",
			}, "maint", "--json", "--all-findings")
			reason := ""
			for _, finding := range report.Findings {
				if finding.RuleID == "duplicate-implementation" {
					reason = finding.ContextualReason
				}
			}
			if !strings.Contains(reason, "exercise variants") {
				t.Errorf("reason %q in %+v", reason, report.Findings)
			}
		})
	}
}

func TestMaintEngineOptionTakesBothFormsAndKeepsTheFolder(t *testing.T) {
	project := writeProject(t, map[string]string{"src/index.ts": "export const count = 1;\n", "other.ts": "export const other = 2;\n"})
	t.Chdir(project)
	for _, args := range [][]string{{"maint", "src", "--engine", "go", "--json"}, {"maint", "--engine=auto", "src", "--json"}} {
		result := commandResult(t, project, nil, args...)
		var report scannedReport
		if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil || report.ScannedFiles != 1 {
			t.Errorf("%v: %v %s%s", args, err, result.Stdout, result.Stderr)
		}
	}
	for _, args := range [][]string{{"maint", "--engine", "turbo"}, {"maint", "--engine", "GO"}, {"maint", "--engine", ""}, {"maint", "--engine"}} {
		result := commandResult(t, project, nil, args...)
		if result.Code != invalidInputExitCode || !strings.Contains(result.Stderr, "--engine") || result.Stdout != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", args, result.Code, result.Stdout, result.Stderr)
		}
	}
}

func TestAnEmptyWorkerSettingUsesTheDefault(t *testing.T) {
	project := writeProject(t, map[string]string{"index.js": "export const value = 1;\n"})
	t.Chdir(project)
	result := commandResult(t, project, map[string]string{"LOADWISE_MAINT_WORKERS": ""}, "maint", "--json")
	var report scannedReport
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil || report.ScannedFiles != 1 {
		t.Errorf("%v: %s%s", err, result.Stdout, result.Stderr)
	}
}
