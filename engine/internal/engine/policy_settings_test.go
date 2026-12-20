package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// rootPlaceholder stands for the fixture's folder in the cases, which Node wrote for a temporary folder of its own.
const rootPlaceholder = "<root>"

// policyCases is what the policy functions of a worker thread (worker-policy.ts rebuildPolicy) answer for a config
// that extends another, with the request policy the engine receives for it.
type policyCases struct {
	Directories []string        `json:"directories"`
	Policy      json.RawMessage `json:"policy"`
	Cases       []struct {
		Rule                        string         `json:"rule"`
		File                        string         `json:"file"`
		Options                     map[string]any `json:"options"`
		Enabled                     bool           `json:"enabled"`
		EnabledFromWorkingDirectory bool           `json:"enabledFromWorkingDirectory"`
		PerformanceEnabled          bool           `json:"performanceEnabled"`
		PerformanceEnabledRelative  bool           `json:"performanceEnabledRelative"`
	} `json:"cases"`
}

func decodedOptions(test *testing.T, options map[string]json.RawMessage) map[string]any {
	if options == nil {
		return nil
	}
	decoded := map[string]any{}
	for name, raw := range options {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			test.Fatal(err)
		}
		decoded[name] = value
	}
	return decoded
}

func checkPolicyCases(test *testing.T, expected *policyCases, root string, spelledRoot string) {
	var policy protocol.Policy
	if err := json.Unmarshal([]byte(strings.ReplaceAll(string(expected.Policy), rootPlaceholder, spelledRoot)), &policy); err != nil {
		test.Fatal(err)
	}
	settings := policyOf(&policy, osvfs.FS(), root)
	for _, policyCase := range expected.Cases {
		absoluteFile := tspath.CombinePaths(root, "app", policyCase.File)
		name := policyCase.Rule + " on " + policyCase.File
		if got := decodedOptions(test, settings.RuleOptions(policyCase.Rule, policyCase.File)); !reflect.DeepEqual(got, policyCase.Options) {
			test.Errorf("ruleOptions of %s: got %v, Node answers %v", name, got, policyCase.Options)
		}
		if got := settings.IsRuleEnabled(policyCase.Rule, absoluteFile); got != policyCase.Enabled {
			test.Errorf("isRuleEnabled of %s: got %v, Node answers %v", name, got, policyCase.Enabled)
		}
		if got := settings.IsRuleEnabled(policyCase.Rule, tspath.CombinePaths("app", policyCase.File)); got != policyCase.EnabledFromWorkingDirectory {
			test.Errorf("isRuleEnabled of %s from the working directory: got %v, Node answers %v", name, got, policyCase.EnabledFromWorkingDirectory)
		}
		if got := settings.PerformanceRuleEnabled(policyCase.Rule, absoluteFile); got != policyCase.PerformanceEnabled {
			test.Errorf("performanceRuleEnabled of %s: got %v, Node answers %v", name, got, policyCase.PerformanceEnabled)
		}
		if got := settings.PerformanceRuleEnabled(policyCase.Rule, policyCase.File); got != policyCase.PerformanceEnabledRelative {
			test.Errorf("performanceRuleEnabled of relative %s: got %v, Node answers %v", name, got, policyCase.PerformanceEnabledRelative)
		}
	}
}

func TestPolicyFunctionsAgreeWithNode(test *testing.T) {
	raw, err := os.ReadFile("testdata/policy-cases.json")
	if err != nil {
		test.Fatal(err)
	}
	var expected policyCases
	if err := json.Unmarshal(raw, &expected); err != nil {
		test.Fatal(err)
	}
	if len(expected.Cases) == 0 {
		test.Fatal("the policy cases are empty")
	}
	realRoot, err := filepath.EvalSymlinks(test.TempDir())
	if err != nil {
		test.Fatal(err)
	}
	root := tspath.NormalizeSlashes(realRoot)
	for _, directory := range expected.Directories {
		if err := os.MkdirAll(filepath.Join(realRoot, directory), 0o755); err != nil {
			test.Fatal(err)
		}
	}
	checkPolicyCases(test, &expected, root, root)
	if runtime.GOOS == "windows" {
		// path.resolve spells the folders with backslashes there; the cases hold forward slashes to stay portable.
		checkPolicyCases(test, &expected, root, strings.ReplaceAll(strings.ReplaceAll(root, "/", `\`), `\`, `\\`))
	}
}

func TestPolicyWithoutRuleSettingsEnablesEveryRule(test *testing.T) {
	policy := protocol.Policy{Functions: []string{"ruleOptions", "isRuleEnabled", "performanceRuleEnabled"}}
	settings := policyOf(&policy, osvfs.FS(), "/project")
	if !settings.IsRuleEnabled("swallowed-error", "/project/a.ts") || !settings.PerformanceRuleEnabled("swallowed-error", "/project/a.ts") {
		test.Error("a rule is disabled without rule settings")
	}
	if options := settings.RuleOptions("large-module", "a.ts"); options != nil {
		test.Errorf("got options %v without rule settings", options)
	}
}
