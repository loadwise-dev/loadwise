package checkrun

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type sourceCoverageReport struct {
	Performance *struct {
		ScannedFiles int `json:"scannedFiles"`
	} `json:"performance"`
	Reliability *struct {
		ScannedFiles int `json:"scannedFiles"`
	} `json:"reliability"`
	Coverage map[string]map[string]any `json:"_coverage"`
}

const (
	countSource   = "export const count = 1;\n"
	leftOutReason = "no-source-config"

	redundantIndexSchema = "CREATE TABLE seen (\n  uuid char(36),\n  person varchar(99),\n  UNIQUE KEY person_uuid (person, uuid),\n  INDEX person (person)\n);\n"
)

// coverageScopes are the ways a user meets each checker: alone and beside the others.
func coverageScopes(checker string) [][]string {
	return [][]string{{"--json", "--only", checker}, {"--json"}}
}

func coverageReport(t *testing.T, files map[string]string, args []string) (sourceCoverageReport, *Result) {
	t.Helper()
	result := runMode(t, writeProject(t, files), args)
	var report sourceCoverageReport
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, result.Stderr)
	}
	return report, result
}

func with(files map[string]string, more map[string]string) map[string]string {
	joined := maps.Clone(files)
	maps.Copy(joined, more)
	return joined
}

var packagesWithoutConfig = map[string]string{
	"server/package.json": `{"name":"server"}`, "server/src/index.js": countSource,
	"ui/package.json": `{"name":"ui"}`, "ui/src/index.js": "export const total = 2;\n",
	"tools/build/package.json": `{"name":"build"}`, "tools/build/run.js": "export const last = 3;\n",
	"examples/demo/package.json": `{}`, "examples/demo/app.js": countSource,
}

func TestPackagesWithoutAnyConfigAreChecked(t *testing.T) {
	for _, checker := range []string{"perf", "rel"} {
		for _, args := range coverageScopes(checker) {
			report, result := coverageReport(t, packagesWithoutConfig, args)
			section, key := report.Performance, "performance"
			if checker == "rel" {
				section, key = report.Reliability, "reliability"
			}
			if section == nil || section.ScannedFiles != 3 || report.Coverage[key] != nil || result.Code != 0 {
				t.Errorf("%v: %+v, coverage %v, exit code %d\n%s", args, section, report.Coverage, result.Code, result.Stderr)
			}
			if strings.Contains(result.Stderr, "tsconfig.json") {
				t.Errorf("%v: a note about configs:\n%s", args, result.Stderr)
			}
		}
	}
}

func TestSchemasOutsideThePackagesAreChecked(t *testing.T) {
	files := with(packagesWithoutConfig, map[string]string{
		"store/db/migration/mysql.sql": redundantIndexSchema,
	})
	for _, args := range append(coverageScopes("perf"), []string{"--json", "--only", "perf,rel"}) {
		_, result := coverageReport(t, files, args)
		if !strings.Contains(result.Stdout, "index-redundant-prefix") {
			t.Errorf("%v: no finding in the SQL file\n%s%s", args, result.Stdout, result.Stderr)
		}
	}
}

func TestSchemasOutsideTheCheckedFolderAreNotRead(t *testing.T) {
	project := writeProject(t, map[string]string{
		"package.json": `{"name":"root"}`, "apps/ui/package.json": `{"name":"ui"}`, "apps/ui/index.js": countSource,
		"other/db/migration/mysql.sql": redundantIndexSchema,
	})
	if result := runMode(t, project, []string{"apps", "--json", "--only", "perf"}); strings.Contains(result.Stdout, "mysql.sql") {
		t.Errorf("a finding outside apps:\n%s", result.Stdout)
	}
}

func TestSourcesOutsideThePackagesAreReported(t *testing.T) {
	files := with(packagesWithoutConfig, map[string]string{"loose/app.js": "export const loose = 4;\n", "vendor/lib.js": countSource})
	besideProject := with(files, map[string]string{"app/tsconfig.json": `{}`, "app/index.ts": "export const total = 5;\n"})
	for _, project := range []map[string]string{files, besideProject} {
		for _, args := range coverageScopes("rel") {
			report, result := coverageReport(t, project, args)
			if report.Reliability == nil || report.Coverage["reliability"]["reason"] != leftOutReason || result.Code != 0 {
				t.Errorf("%v: coverage %v, exit code %d", args, report.Coverage, result.Code)
			}
			if !strings.Contains(result.Stderr, "left out 1 JavaScript or TypeScript file(s), such as loose/app.js,") {
				t.Errorf("%v: stderr\n%s", args, result.Stderr)
			}
		}
	}
	text := runMode(t, writeProject(t, besideProject), []string{"--only", "rel"}).Stdout
	if !strings.Contains(text, "\nTo include the skipped files, add a tsconfig.json to the project.\n") {
		t.Errorf("stdout:\n%s", text)
	}
}

func TestAccessibilitySaysWhichComponentsItLeftOut(t *testing.T) {
	component := "export const Logo = () => <img src=\"logo.png\" />;\n"
	packaged := map[string]string{"ui/package.json": `{"dependencies":{"react":"19.0.0"}}`, "ui/logo.js": component}
	for loose, want := range map[string]any{"loose/logo.jsx": leftOutReason, "loose/count.js": nil} {
		for _, args := range coverageScopes("a11y") {
			report, result := coverageReport(t, with(packaged, map[string]string{loose: component}), args)
			if report.Coverage["accessibility"]["reason"] != want || !strings.Contains(result.Stderr, "such as "+loose) {
				t.Errorf("%s, %v: coverage %v\n%s", loose, args, report.Coverage, result.Stderr)
			}
		}
	}
}

// Files a changed-lines check does not read are not left out of it for lack of a config.
func TestAChangedLinesCheckReportsOnlyChangedSourcesAsLeftOut(t *testing.T) {
	files := with(packagesWithoutConfig, map[string]string{"loose/app.js": "export const loose = 4;\n"})
	for changed, want := range map[string]any{"ui/src/index.js": nil, "loose/app.js": leftOutReason} {
		project := writeProject(t, files)
		commitProject(t, project, modeCase{Committed: files, Files: with(files, map[string]string{changed: "export const changed = 6;\n"})})
		result := runMode(t, project, []string{"--json", "--only", "perf,rel", "--uncommitted"})
		var report sourceCoverageReport
		if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
			t.Fatalf("%v\n%s", err, result.Stderr)
		}
		if got := report.Coverage["performance"]["reason"]; got != want || strings.Contains(result.Stderr, "left out") != (want != nil) {
			t.Errorf("%s changed: reason %v, want %v\n%s", changed, got, want, result.Stderr)
		}
	}
}

func TestABrokenManifestOfADeclaredPackageDoesNotStopTheScan(t *testing.T) {
	files := map[string]string{
		"package.json": `{"workspaces":["packages/*"]}`, "packages/good/package.json": `{"name":"good"}`, "packages/good/index.js": countSource,
		"packages/template/package.json": `{"name": {{ name }}}`, "packages/template/index.js": "export const total = 2;\n",
	}
	withConfig := with(files, map[string]string{"packages/template/tsconfig.json": `{"compilerOptions":{"allowJs":true}}`})
	for _, project := range []map[string]string{files, withConfig} {
		for _, args := range coverageScopes("rel") {
			report, result := coverageReport(t, project, args)
			if report.Reliability == nil || report.Reliability.ScannedFiles != 2 || result.Code != 0 ||
				strings.Count(result.Stderr, "Note: Invalid JSON in ") != 1 {
				t.Errorf("%v: %+v, exit code %d\n%s", args, report.Reliability, result.Code, result.Stderr)
			}
		}
	}
}

func TestABrokenNestedManifestDoesNotStopTheScan(t *testing.T) {
	files := map[string]string{
		"app/tsconfig.json": `{}`, "app/index.ts": countSource,
		"template/tsconfig.json": `{}`, "template/package.json": `{"name": {{ name }}}`, "template/index.ts": "export const total = 2;\n",
	}
	outside := with(files, map[string]string{"tsconfig.json": `{"include":["app"]}`, "package.json": `{"name":"root"}`})
	for _, project := range []map[string]string{files, outside} {
		for _, args := range coverageScopes("rel") {
			report, result := coverageReport(t, project, args)
			if report.Reliability == nil || report.Reliability.ScannedFiles != 2 || result.Code != 0 {
				t.Errorf("%v: %+v, exit code %d\n%s", args, report.Reliability, result.Code, result.Stderr)
			}
			if count := strings.Count(result.Stderr, "Note: Invalid JSON in "); count != 1 || !strings.Contains(result.Stderr, "template") {
				t.Errorf("%v: noted %d times\n%s", args, count, result.Stderr)
			}
		}
	}
	broken := writeProject(t, with(files, map[string]string{"package.json": `{"name": {{ name }}}`}))
	if result := runMode(t, broken, []string{"--json"}); result.Code != invalidInputCode || !strings.Contains(result.Stderr, "Invalid JSON in ") {
		t.Errorf("a broken manifest in the scanned folder: exit code %d\n%s", result.Code, result.Stderr)
	}
}

func TestPerformanceSaysWhichScriptsItLeftOut(t *testing.T) {
	page := map[string]string{"index.html": "<p>Text</p>\n"}
	loose := with(page, map[string]string{"scripts/app.js": countSource, "scripts/lib.min.js": countSource})
	for _, args := range coverageScopes("perf") {
		report, result := coverageReport(t, loose, args)
		if report.Performance == nil || report.Coverage["performance"]["status"] != "incomplete" ||
			report.Coverage["performance"]["reason"] != leftOutReason || result.Code != 0 {
			t.Errorf("%v: coverage %v, exit code %d", args, report.Coverage, result.Code)
		}
		if !strings.Contains(result.Stderr, "the performance checker read only its markup and left out 1 JavaScript or TypeScript file(s), such as scripts/app.js.") {
			t.Errorf("%v: stderr\n%s", args, result.Stderr)
		}
		report, result = coverageReport(t, page, args)
		if report.Performance == nil || report.Performance.ScannedFiles != 1 || report.Coverage["performance"] != nil ||
			strings.Contains(result.Stderr, "left out") {
			t.Errorf("%v on markup alone: coverage %v\n%s", args, report.Coverage, result.Stderr)
		}
	}
}

func TestTheTextReportNamesWhatWasSkipped(t *testing.T) {
	const (
		folderAdvice = "run loadwise from the folder that holds the tsconfig.json"
		configAdvice = "\nTo include the skipped files, add a tsconfig.json to the project.\n"
	)
	cases := []struct {
		name  string
		files map[string]string
		args  []string
		want  []string
		not   []string
	}{
		{"loose files beside markup", map[string]string{"index.html": "<p>Text</p>\n", "app.js": countSource}, []string{"--only", "perf,rel"},
			[]string{"Some JavaScript or TypeScript files were not checked (no tsconfig.json or jsconfig.json).\n",
				"Reliability skipped (no tsconfig.json or jsconfig.json).\n", configAdvice}, []string{folderAdvice}},
		{"no scripts", map[string]string{"app.py": "print(1)\n"}, nil,
			[]string{"Performance skipped (no JavaScript or TypeScript files).\n", "Reliability skipped (no JavaScript or TypeScript files).\n"},
			[]string{folderAdvice, configAdvice}},
		{"a config below a folder with settings", map[string]string{"loadwise.config.json": `{}`, "app/tsconfig.json": `{}`, "app/a.ts": countSource},
			[]string{"--only", "rel"}, []string{"Reliability skipped (no tsconfig.json or jsconfig.json).\n", folderAdvice}, []string{configAdvice}},
		{"a checked project", mistakeFiles, []string{"--only", "perf,rel"}, nil, []string{"skipped (", "not checked", folderAdvice, configAdvice}},
	}
	for _, test := range cases {
		result := runMode(t, writeProject(t, test.files), test.args)
		missing := slices.DeleteFunc(slices.Clone(test.want), func(text string) bool { return strings.Contains(result.Stdout, text) })
		extra := slices.DeleteFunc(slices.Clone(test.not), func(text string) bool { return !strings.Contains(result.Stdout, text) })
		if len(missing) > 0 || len(extra) > 0 {
			t.Errorf("%s: lacks %q, has %q:\n%s", test.name, missing, extra, result.Stdout)
		}
	}
	none := runMode(t, writeProject(t, map[string]string{"app.py": "print(1)\n"}), []string{"--json", "--only", "rel"})
	if !strings.Contains(none.Stderr, ", which has no JavaScript or TypeScript sources; skipped the reliability checker.") {
		t.Errorf("stderr:\n%s", none.Stderr)
	}
}

func TestAccessibilityAloneReadsComponentsOfPackagesWithoutConfig(t *testing.T) {
	files := map[string]string{"ui/package.json": `{"dependencies":{"react":"19.0.0"}}`, "ui/logo.js": "export const Logo = () => <img src=\"logo.png\" />;\n"}
	result := runMode(t, writeProject(t, files), []string{"--only", "a11y"})
	if !strings.Contains(result.Stdout, "ui/logo.js:1:") {
		t.Errorf("stdout:\n%s", result.Stdout)
	}
}

// Fixes need one project, so the packages found without a config are read only, as nested projects are.
func TestPackagesWithoutConfigAreReadOnly(t *testing.T) {
	result := runMode(t, writeProject(t, packagesWithoutConfig), []string{"--json", "--runs", "--only", "perf"})
	if !strings.Contains(result.Stdout, `"readOnlyProjects":true`) {
		t.Errorf("stdout:\n%s", result.Stdout)
	}
}

func TestADenoRootKeepsItsOwnScan(t *testing.T) {
	files := with(packagesWithoutConfig, map[string]string{"deno.json": `{}`, "main.ts": "export const main = 5;\n"})
	project := writeProject(t, files)
	report := runMode(t, project, []string{"--json", "--runs", "--only", "rel"})
	if !strings.Contains(report.Stdout, `"readOnlyProjects":false`) || !strings.Contains(report.Stdout, `\"scannedFiles\": 5`) {
		t.Errorf("stdout:\n%s", report.Stdout)
	}
}

func TestAStandaloneCheckerDoesNotReportIgnoredScriptsAsLeftOut(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"index.html": "<p>Text</p>\n", "scripts/app.js": countSource}
	ignoring := with(files, map[string]string{"loadwise.config.json": `{"ignore":["scripts/**"]}`})
	for _, test := range []struct {
		files   map[string]string
		leftOut bool
	}{{files, true}, {ignoring, false}} {
		project := writeProject(t, test.files)
		result, err := RunStandalone(Options{Cwd: project, Argv: []string{"perf", "--json"}, PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir())})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(result.Stderr, "left out") != test.leftOut {
			t.Errorf("left out: want %v\n%s", test.leftOut, result.Stderr)
		}
	}
}
