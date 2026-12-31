package checkrun

// `loadwise sec deps` with baselines and thresholds (test/security/deps.test.ts), against a local mock of OSV.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// advisedDeps runs `sec deps --online --json <args> <project>`; every package named alpha has one high advisory.
func advisedDeps(t *testing.T, project string) func(args ...string) *Result {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/v1/querybatch" {
			_, _ = writer.Write([]byte(`{"id":"LOCAL-ACCEPTED","database_specific":{"severity":"HIGH"},` +
				`"affected":[{"package":{"name":"alpha","ecosystem":"npm"},"versions":["1.0.0"]}]}`))
			return
		}
		var body struct {
			Queries []struct{ Package struct{ Name string } }
		}
		_ = json.NewDecoder(request.Body).Decode(&body)
		results := []any{}
		for _, query := range body.Queries {
			result := map[string]any{}
			if query.Package.Name == "alpha" {
				result["vulns"] = []any{map[string]any{"id": "LOCAL-ACCEPTED"}}
			}
			results = append(results, result)
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"results": results})
	}))
	t.Cleanup(server.Close)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	state := t.TempDir()
	environment := func(name string) string {
		if name == "LOADWISE_OSV_URL" {
			return server.URL
		}
		return modeEnvironment(state)(name)
	}
	return func(args ...string) *Result {
		t.Helper()
		t.Chdir(project)
		argv := append(append([]string{"--online", "--json"}, args...), project)
		result, err := RunDependencies(Options{Cwd: project, Argv: argv, Getenv: environment})
		if err != nil {
			failure, ok := failureOf(err)
			if !ok {
				// The command line turns any other error into exit code 2.
				return &Result{Stderr: err.Error(), Code: invalidInputCode}
			}
			return &Result{Stdout: result.Stdout, Stderr: result.Stderr + failure.Stderr(), Code: failure.ExitCode}
		}
		return result
	}
}

const (
	bunBoth = `{"lockfileVersion":3,"packages":{"alpha":["alpha@1.0.0","https://registry.npmjs.org/",{},"sha512-x"],` +
		`"beta":["beta@2.0.0","https://registry.npmjs.org/",{},"sha512-x"]}}`
	cargoWorkspace = "version = 4\n\n[[package]]\nname = \"demo\"\nversion = \"0.1.0\"\ndependencies = [\"serde\"]\n\n" +
		"[[package]]\nname = \"serde\"\nversion = \"1.0.0\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\n"
)

func TestDependencyCommandKeepsItsBaselineWhenCoverageIsPartial(t *testing.T) {
	project := writeProject(t, map[string]string{"bun.lock": bunBoth,
		"package.json": `{"dependencies":{"alpha":"^1.0.0","beta":"^2.0.0"}}`})
	deps := advisedDeps(t, project)
	accepted := filepath.Join(project, "accepted.json")
	if written := deps("--write-baseline", accepted); written.Code != 0 {
		t.Fatalf("exit %d: %s", written.Code, written.Stderr)
	}
	recorded, err := os.ReadFile(accepted)
	if err != nil || !strings.Contains(string(recorded), "dependency-known-vulnerability") {
		t.Fatalf("baseline %s, %v", recorded, err)
	}
	if found := deps(); found.Code != 1 || !strings.Contains(found.Stdout, "dependency-known-vulnerability") {
		t.Fatalf("exit %d: %s", found.Code, found.Stdout)
	}
	if filtered := deps("--min-impact", "critical"); filtered.Code != 0 {
		t.Fatalf("exit %d with a higher threshold: %s", filtered.Code, filtered.Stdout)
	}
	// alpha now comes from a private registry, so only beta can be checked.
	writeSource(t, project, "bun.lock", strings.Replace(bunBoth, "https://registry.npmjs.org/", "https://registry.example.test/", 1))
	read := deps("--baseline", accepted)
	var report struct {
		BaselineStale   *int
		ScannedPackages int
	}
	if err := json.Unmarshal([]byte(read.Stdout), &report); err != nil || read.Code != 0 || report.BaselineStale != nil ||
		!strings.Contains(read.Stdout, `"baselineStale": null`) {
		t.Fatalf("exit %d: %s %s", read.Code, read.Stdout, read.Stderr)
	}
	refresh := deps("--write-baseline", accepted)
	if after, _ := os.ReadFile(accepted); refresh.Code != 2 || string(after) != string(recorded) {
		t.Fatalf("exit %d: %s", refresh.Code, refresh.Stderr)
	}
}

func TestLocalPackagesDoNotBlockADependencyBaseline(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"cargo workspace": {"Cargo.lock": cargoWorkspace},
		"bun local": {"bun.lock": `{"lockfileVersion":1,"packages":{"shared":["shared@workspace:packages/shared"],` +
			`"linked":["linked@link:../linked"],"vendored":["vendored@file:vendor/vendored.tgz"],` +
			`"alpha":["alpha@1.0.0","https://registry.npmjs.org/",{},"sha512-x"]}}`},
	} {
		project := writeProject(t, files)
		accepted := filepath.Join(project, "accepted.json")
		written := advisedDeps(t, project)("--write-baseline", accepted)
		if _, err := os.Stat(accepted); written.Code != 0 || err != nil {
			t.Errorf("%s: exit %d %v: %s", name, written.Code, err, written.Stderr)
		}
	}
	private := writeProject(t, map[string]string{"Cargo.lock": cargoWorkspace +
		"\n[[package]]\nname = \"internal\"\nversion = \"1.0.0\"\nsource = \"registry+https://example.test/index\"\n"})
	accepted := filepath.Join(private, "accepted.json")
	blocked := advisedDeps(t, private)("--write-baseline", accepted)
	if _, err := os.Stat(accepted); blocked.Code != 2 || err == nil {
		t.Errorf("a partial inventory wrote a baseline: exit %d: %s", blocked.Code, blocked.Stderr)
	}
}

func TestPruneKeepsTheBaselineWhenDependencyCoverageIsPartial(t *testing.T) {
	recorded := `{"version":1,"pillars":{"security":{"findings":[{"ruleId":"dependency-known-vulnerability",` +
		`"file":"package.json","fingerprint":"0000","count":1}]}}}`
	project := writeProject(t, map[string]string{
		"bun.lock":              strings.Replace(bunBoth, "https://registry.npmjs.org/", "https://registry.example.test/", 1),
		"package.json":          `{"dependencies":{"alpha":"^1.0.0","beta":"^2.0.0"}}`,
		"tsconfig.json":         `{"include":["*.ts"]}`,
		"index.ts":              "export const number = 4;\n",
		defaultBaselineFileName: recorded,
	})
	advisedDeps(t, project)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`{"results":[{}]}`))
	}))
	t.Cleanup(server.Close)
	state := t.TempDir()
	result, err := RunBaseline(Options{Cwd: project, Argv: []string{"prune", "--online", "--only", "sec"},
		PackageRoot: repositoryRoot(t), Getenv: func(name string) string {
			if name == "LOADWISE_OSV_URL" {
				return server.URL
			}
			return modeEnvironment(state)(name)
		}})
	if err == nil || !strings.Contains(err.Error(), "Cannot prune the baseline because") {
		t.Fatalf("%v: %+v", err, result)
	}
	if baselineText(t, project) != recorded {
		t.Error("a refused prune wrote the baseline")
	}
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

const (
	npmManifest = `{"dependencies":{"alpha":"^1.0.0","beta":"^2.0.0"}}`
	gitAddress  = "git+ssh://git@host.invalid/alpha.git"
	npmPublic   = `{"lockfileVersion":3,"packages":{"":{},"node_modules/alpha":{"version":"1.0.0",` +
		`"resolved":"https://registry.npmjs.org/alpha/-/alpha-1.0.0.tgz"},"node_modules/beta":{"version":"2.0.0",` +
		`"resolved":"https://registry.npmjs.org/beta/-/beta-2.0.0.tgz"}}}`
)

// privateAlpha takes alpha off the public registry, on purpose as far as the check is concerned.
var privateAlpha = strings.Replace(npmPublic, "https://registry.npmjs.org/alpha/-/alpha-1.0.0.tgz", gitAddress, 1)

func TestDeliberateSkipsLetABaselineBeWritten(t *testing.T) {
	project := writeProject(t, map[string]string{"package-lock.json": privateAlpha, "package.json": npmManifest})
	deps := advisedDeps(t, project)
	accepted := filepath.Join(project, "accepted.json")
	written := deps("--write-baseline", accepted)
	if _, err := os.Stat(accepted); written.Code != 0 || err != nil {
		t.Fatalf("exit %d %v: %s", written.Code, err, written.Stderr)
	}
	clean := deps()
	if clean.Code != 0 || !strings.Contains(clean.Stdout, `"skippedOnPurpose": 1`) || !strings.Contains(clean.Stderr, "never sent") {
		t.Fatalf("exit %d: %s %s", clean.Code, clean.Stdout, clean.Stderr)
	}
}

func TestOnlyPrivatePackagesPassWithANote(t *testing.T) {
	private := strings.Replace(privateAlpha, "https://registry.npmjs.org/beta/-/beta-2.0.0.tgz", "https://npm.internal.invalid/beta.tgz", 1)
	project := writeProject(t, map[string]string{"package-lock.json": private, "package.json": npmManifest})
	result := advisedDeps(t, project)()
	if result.Code != 0 || !strings.Contains(result.Stderr, "nothing was looked up in ") {
		t.Fatalf("exit %d: %s", result.Code, result.Stderr)
	}
}

func TestNothingReadableStillExitsTwo(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"broken lockfile": {"package-lock.json": "{"},
		// The settings cannot be read, so where a scoped package comes from cannot be told.
		"unknown source": {"package-lock.json": `{"lockfileVersion":3,"packages":{"":{},"node_modules/@acme/a":{"version":"1.0.0"}}}`,
			".npmrc/entry": "x"},
	} {
		result := advisedDeps(t, writeProject(t, files))()
		if result.Code != 2 {
			t.Errorf("%s: exit %d: %s", name, result.Code, result.Stderr)
		}
	}
}

func TestPruneKeepsTheEntriesOfPackagesNotLookedUp(t *testing.T) {
	project := writeProject(t, map[string]string{"package-lock.json": npmPublic, "package.json": npmManifest,
		"tsconfig.json": `{"include":["*.ts"]}`, "index.ts": "export const number = 4;\n"})
	deps := advisedDeps(t, project)
	accepted := filepath.Join(project, defaultBaselineFileName)
	if written := deps("--write-baseline", accepted); written.Code != 0 {
		t.Fatalf("exit %d: %s", written.Code, written.Stderr)
	}
	recorded := baselineText(t, project)
	writeSource(t, project, "package-lock.json", privateAlpha)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body struct{ Queries []any }
		_ = json.NewDecoder(request.Body).Decode(&body)
		results := make([]struct{}, len(body.Queries))
		_ = json.NewEncoder(writer).Encode(map[string]any{"results": results})
	}))
	t.Cleanup(server.Close)
	state := t.TempDir()
	environment := func(name string) string {
		if name == "LOADWISE_OSV_URL" {
			return server.URL
		}
		return modeEnvironment(state)(name)
	}
	result, err := RunBaseline(Options{Cwd: project, Argv: []string{"prune", "--online", "--only", "sec"},
		PackageRoot: repositoryRoot(t), Getenv: environment})
	if err != nil || result.Code != 0 || baselineText(t, project) != recorded {
		t.Fatalf("%v: %+v\n%s", err, result, baselineText(t, project))
	}
	check, err := Run(Options{Cwd: project, Argv: []string{"check", "--online", "--only", "sec", "--baseline", "--json"},
		PackageRoot: repositoryRoot(t), Getenv: environment})
	if err != nil || check.Code != 0 || !strings.Contains(check.Stdout, `"baselineStale": null`) {
		t.Fatalf("an entry that was not looked up is called stale: %v %+v", err, check)
	}
	writeSource(t, project, "package-lock.json", npmPublic)
	offline, err := RunBaseline(Options{Cwd: project, Argv: []string{"prune", "--only", "sec"},
		PackageRoot: repositoryRoot(t), Getenv: environment})
	if err != nil || offline.Code != 0 || baselineText(t, project) != recorded {
		t.Fatalf("a prune without --online dropped a dependency entry: %v: %+v", err, offline)
	}
	for _, flag := range []string{"--baseline", "--write-baseline"} {
		offlineCheck, err := Run(Options{Cwd: project, Argv: []string{"check", "--only", "sec", flag, "--json"},
			PackageRoot: repositoryRoot(t), Getenv: environment})
		if err != nil || offlineCheck.Code != 0 || flag == "--baseline" && !strings.Contains(offlineCheck.Stdout, `"baselineStale": 0`) ||
			baselineText(t, project) != recorded {
			t.Fatalf("%s without --online judged a dependency entry: %v %+v", flag, err, offlineCheck)
		}
	}
	// With everything looked up again, the same entry is stale and goes.
	result, err = RunBaseline(Options{Cwd: project, Argv: []string{"prune", "--online", "--only", "sec"},
		PackageRoot: repositoryRoot(t), Getenv: environment})
	if err != nil || result.Code != 0 || baselineText(t, project) == recorded {
		t.Fatalf("%v: %+v", err, result)
	}
}
