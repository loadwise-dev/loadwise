package checkrun

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCallerRelativeWorkspaceInMaintainabilityAndBaseline(t *testing.T) {
	caller := filepath.Join(twoPackages(t), "a")
	t.Chdir(caller)
	const selector = "../b"
	standalone := commandResult(t, caller, nil, "maint", "..", "--workspace", selector, "--json")
	var report scannedReport
	if err := json.Unmarshal([]byte(standalone.Stdout), &report); err != nil || standalone.Code != 0 ||
		report.ScannedFiles != 1 || len(report.Findings) == 0 || report.Findings[0].File != "b/src/load.ts" {
		t.Errorf("maint: code %d, %v: %s%s", standalone.Code, err, standalone.Stderr, standalone.Stdout)
	}
	for _, checker := range []string{"maint", "rel"} {
		result := runMode(t, caller, []string{"..", "--only", checker, "--workspace", selector, "--write-baseline"})
		if result.Code != 0 || !strings.Contains(result.Stdout, "Wrote ") {
			t.Errorf("check --only %s: code %d, %s%s", checker, result.Code, result.Stderr, result.Stdout)
		}
	}
}

func TestMaintFixCommandKeepsWorkspaceFromCheck(t *testing.T) {
	project := twoPackages(t)
	const nested = `export function label(values: number[], loud: boolean) {
  if (!values.length) {
    return 'none';
  } else {
    let text = '';
    for (const value of values) {
      if (loud) {
        text += '?';
        if (value > 0) text += '!';
      }
      text += '.';
    }
    return text;
  }
}`
	if err := os.WriteFile(filepath.Join(project, "b", "src", "labels.ts"), []byte(nested), 0o644); err != nil {
		t.Fatal(err)
	}
	// A filtered run prints each checker's fix command instead of the shared preview.
	result := runMode(t, project, []string{"--only", "maint", "--workspace", "b", "--include-contextual"})
	if result.Code != 0 || !strings.Contains(result.Stdout, "npx loadwise maint --workspace b --fix --only ") {
		t.Errorf("maint fix command lost its workspace: code %d, %s%s", result.Code, result.Stderr, result.Stdout)
	}
}

func TestEmptyStagedScanValidatesExplicitScope(t *testing.T) {
	project := twoPackages(t)
	t.Chdir(project)
	if output, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	const settings = "settings.json"
	if err := os.WriteFile(settings, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	const policy = "policy.json"
	if err := os.WriteFile(policy, []byte(`{"fireAndForget":["trackEvent"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	const snapshot = "schema.json"
	if err := os.WriteFile(snapshot, []byte(`{"version":1,"dialect":"postgres","tables":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, checker := range []string{"perf", "rel", "sec", "a11y", "maint"} {
		options := []string{"--workspace", "b", "--loadwise-config", settings}
		if checker == maintCommand {
			options = append(options, "--config", settings)
		} else {
			options = append(options, "--policy", policy)
			if checker != secCommand {
				options = append(options, "--schema", snapshot)
			}
		}
		args := append([]string{checker, "--staged", "--json"}, options...)
		valid := commandResult(t, project, nil, args...)
		var report scannedReport
		if err := json.Unmarshal([]byte(valid.Stdout), &report); err != nil || valid.Code != 0 || report.ScannedFiles != 0 || len(report.Findings) != 0 {
			t.Errorf("%s: code %d, %v: %s%s", checker, valid.Code, err, valid.Stderr, valid.Stdout)
		}
		for index := 0; index < len(options); index += 2 {
			option := options[index]
			result := commandResult(t, project, nil, checker, "--staged", "--json", option, "missing.json")
			if result.Code != invalidInputExitCode || !strings.Contains(result.Stderr, "missing.json") {
				t.Errorf("%s %s: code %d, %s%s", checker, option, result.Code, result.Stderr, result.Stdout)
			}
		}
	}
	file := commandResult(t, project, nil, "rel", "--staged", "-p", "a/tsconfig.json", "--workspace", "b")
	if file.Code != invalidInputExitCode || !strings.Contains(file.Stderr, "--workspace needs a monorepo directory") {
		t.Errorf("workspace on file: code %d, %s%s", file.Code, file.Stderr, file.Stdout)
	}
}
