package checkrun

// The behaviour of test/shared/check-online.test.ts against a local mock of the OSV service.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	onlinePackage = "loadwise-check-online-fixture"
	onlineRule    = "dependency-known-vulnerability"
)

// onlineProject has one advised dependency; failing makes the service answer 503.
func onlineProject(t *testing.T, failing bool) (string, func(args ...string) *Result) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case failing:
			writer.Header().Set("Retry-After", "0")
			writer.WriteHeader(http.StatusServiceUnavailable)
		case request.URL.Path == "/v1/querybatch":
			_, _ = writer.Write([]byte(`{"results":[{"vulns":[{"id":"LOADWISE-TEST-OSV"}]}]}`))
		default:
			_, _ = writer.Write([]byte(`{"id":"LOADWISE-TEST-OSV","database_specific":{"severity":"HIGH"}}`))
		}
	}))
	t.Cleanup(server.Close)
	project := writeProject(t, map[string]string{
		"package.json": "{\n  \"dependencies\": {\n    \"" + onlinePackage + "\": \"1.0.0\"\n  }\n}\n",
		"package-lock.json": `{"lockfileVersion":3,"packages":{"":{"dependencies":{"` + onlinePackage + `":"1.0.0"}},` +
			`"node_modules/` + onlinePackage + `":{"version":"1.0.0"}}}`,
		"loadwise.config.json": `{"rules":{"` + onlineRule + `":"error"}}`,
		"tsconfig.json":        `{"include":["*.ts"]}`,
		"index.ts":             "export const number = 4;\n",
	})
	// The advisory cache goes to a folder of the test.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	state := t.TempDir()
	environment := func(name string) string {
		switch name {
		case "LOADWISE_OSV_URL":
			return server.URL
		case "XDG_CACHE_HOME":
			return state
		}
		return modeEnvironment(state)(name)
	}
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	return project, func(args ...string) *Result {
		t.Helper()
		t.Chdir(project)
		result, err := Run(Options{Cwd: project, Argv: append([]string{"check", "--online"}, args...),
			PackageRoot: packageRoot, Getenv: environment})
		if err != nil {
			failure, ok := failureOf(err)
			if !ok {
				t.Fatal(err)
			}
			return &Result{Stderr: failure.Stderr(), Code: failure.ExitCode}
		}
		return result
	}
}

type onlineReport struct {
	Performance *struct{ ScannedFiles int }
	Security    *struct {
		ScannedPackages int
		BaselineHidden  int
		Findings        []struct {
			RuleID, File, Level string
			Package             struct{ Version string }
		}
		DependencyCoverage struct{ Lockfile string }
	}
}

func onlineJSON(t *testing.T, result *Result, code int) onlineReport {
	t.Helper()
	var report onlineReport
	if result.Code != code {
		t.Fatalf("exit %d, want %d: %s%s", result.Code, code, result.Stdout, result.Stderr)
	}
	if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
		t.Fatalf("%v: %s %s", err, result.Stdout, result.Stderr)
	}
	return report
}

func TestOnlineCheckMergesDependencyFindings(t *testing.T) {
	_, check := onlineProject(t, false)
	report := onlineJSON(t, check("--only", "perf,sec", "--json"), 1)
	if report.Security.ScannedPackages != 1 || len(report.Security.Findings) != 1 ||
		report.Security.Findings[0].RuleID != onlineRule || filepath.Base(report.Security.Findings[0].File) != "package.json" {
		t.Fatalf("%+v", report.Security)
	}
	for _, flags := range [][]string{{"--min-impact", "critical"}, {"--ignore", onlineRule}} {
		filtered := onlineJSON(t, check(append([]string{"--only", "perf,sec", "--json"}, flags...)...), 0)
		if len(filtered.Security.Findings) != 0 {
			t.Errorf("%v: %+v", flags, filtered.Security.Findings)
		}
	}
}

func TestOnlineCheckBaselinesDependencyFindings(t *testing.T) {
	project, check := onlineProject(t, false)
	if written := check("--only", "perf,sec", "--write-baseline"); written.Code != 0 {
		t.Fatal(written.Stderr)
	}
	hidden := onlineJSON(t, check("--only", "perf,sec", "--baseline", "--json"), 0)
	if hidden.Security.BaselineHidden != 1 || len(hidden.Security.Findings) != 0 {
		t.Fatalf("%+v", hidden.Security)
	}
	// A refresh that could not check the dependencies keeps what was recorded.
	before := baselineText(t, project)
	if err := os.Rename(filepath.Join(project, "package-lock.json"), filepath.Join(project, "prior-lock.json")); err != nil {
		t.Fatal(err)
	}
	writeSource(t, project, "deno.lock", `{"version":"5","jsr":{"@example/local@1.0.0":{}}}`)
	refresh := check("--only", "perf,sec", "--write-baseline")
	if refresh.Code != 2 || !strings.Contains(refresh.Stderr, "Cannot write the security baseline") {
		t.Fatalf("exit %d: %s", refresh.Code, refresh.Stderr)
	}
	var recorded, kept struct{ Pillars map[string]any }
	_ = json.Unmarshal([]byte(before), &recorded)
	_ = json.Unmarshal([]byte(baselineText(t, project)), &kept)
	want, _ := json.Marshal(recorded.Pillars["security"])
	got, _ := json.Marshal(kept.Pillars["security"])
	if string(want) != string(got) {
		t.Fatalf("security section %s, was %s", got, want)
	}
}

func TestOnlineCheckKeepsSourceResultsWhenTheServiceFails(t *testing.T) {
	_, check := onlineProject(t, true)
	result := check("--only", "perf,sec", "--json")
	report := onlineJSON(t, result, 2)
	if !strings.Contains(result.Stderr, "HTTP 503") || report.Performance == nil || report.Performance.ScannedFiles != 1 ||
		report.Security != nil {
		t.Fatalf("%s %+v", result.Stderr, report)
	}
}

func TestOnlineCheckReportsDependenciesWhenNoSourceIsInScope(t *testing.T) {
	project, check := onlineProject(t, false)
	gitIn(t, project, "init", "-q")
	staged := onlineJSON(t, check("--only", "perf,sec", "--json", "--staged"), 1)
	if staged.Performance.ScannedFiles != 0 || len(staged.Security.Findings) != 1 || staged.Security.Findings[0].RuleID != onlineRule {
		t.Errorf("--staged: %+v %+v", staged.Performance, staged.Security)
	}
	// Committed sources leave --uncommitted nothing to read.
	gitIn(t, project, "add", "-A")
	gitIn(t, project, "commit", "-q", "-m", "fixture")
	uncommitted := onlineJSON(t, check("--only", "sec", "--json", "--uncommitted"), 1)
	if len(uncommitted.Security.Findings) != 1 || uncommitted.Security.Findings[0].RuleID != onlineRule {
		t.Errorf("--uncommitted: %+v", uncommitted.Security)
	}
}

func TestOnlineCheckKeepsAncestorAdvisoriesBesideANestedDenoLockfile(t *testing.T) {
	project, check := onlineProject(t, false)
	child := filepath.Join(project, "packages", "child")
	writeSource(t, child, "tsconfig.json", `{"include":["*.ts"]}`)
	writeSource(t, child, "loadwise.config.json", `{"rules":{"`+onlineRule+`":"error"}}`)
	writeSource(t, child, "index.ts", "export const value = 1;\n")
	writeSource(t, child, "deno.lock", `{"version":"5","npm":{"`+onlinePackage+`@2.0.0":{"integrity":"example"}}}`)
	result := check(child, "--only", "perf,sec", "--json")
	report := onlineJSON(t, result, 1)
	if report.Performance.ScannedFiles != 1 || len(report.Security.Findings) != 1 ||
		report.Security.Findings[0].Package.Version != "1.0.0" ||
		filepath.Base(report.Security.DependencyCoverage.Lockfile) != "package-lock.json" {
		t.Fatalf("%s", result.Stdout)
	}
}
