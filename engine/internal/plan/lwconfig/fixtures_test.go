package lwconfig

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
)

// fixtureCase is one entry of testdata/cases.json; testdata/expected.json holds what Node did with it.
type fixtureCase struct {
	name   string
	files  *rule.Object
	argv   []string
	probes *rule.Object
}

func readTestJSON(t *testing.T, name string) any {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	value, err := parseJSON(string(contents))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return value
}

func readCases(t *testing.T) []fixtureCase {
	t.Helper()
	var cases []fixtureCase
	for _, item := range readTestJSON(t, "cases.json").([]any) {
		entry := item.(*rule.Object)
		fixture := fixtureCase{name: get(entry, "name").(string)}
		fixture.files, _ = asObject(get(entry, "files"))
		fixture.probes, _ = asObject(get(entry, "probes"))
		if argv, present := entry.Get("argv"); present {
			fixture.argv = stringsOf(argv)
		} else {
			fixture.argv = append([]string{"check"}, stringsOf(get(entry, "args"))...)
		}
		cases = append(cases, fixture)
	}
	return cases
}

func writeFixture(t *testing.T, directory string, files *rule.Object) {
	t.Helper()
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range ownKeys(files) {
		filename := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(get(files, name).(string)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConfigInheritanceRespectsFilenameCase(t *testing.T) {
	directory := t.TempDir()
	child := filepath.Join(directory, "Team.json")
	parent := filepath.Join(directory, "team.json")
	if err := os.WriteFile(child, []byte(`{"extends":"./team.json"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, statErr := os.Stat(parent)
	distinct := os.IsNotExist(statErr)
	if statErr != nil && !distinct {
		t.Fatal(statErr)
	}
	if distinct {
		if err := os.WriteFile(parent, []byte(`{"checkers":["perf"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	config, err := LoadConfig(directory, &child, directory, func(string) string { return "" })
	if !distinct {
		if err == nil || !strings.Contains(err.Error(), "Circular config inheritance") {
			t.Fatalf("expected a cycle through a case alias, got %v", err)
		}
		return
	}
	if err != nil || config == nil || config.Parent == nil || config.Parent.Filename != parent {
		t.Fatalf("expected a distinct parent %q, got %v (%v)", parent, config, err)
	}
}

// TestFixtures runs every case of testdata/cases.json and compares the outcome with what the Node CLI recorded in
// testdata/expected.json (changed by hand since, see testdata/README.md).
func TestFixtures(t *testing.T) {
	expected := readTestJSON(t, "expected.json").(*rule.Object)
	// macOS reaches its temporary folder through a link, and the outcome is compared by the folder's spelling.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	getenv := func(string) string { return "" }
	for _, fixture := range readCases(t) {
		t.Run(fixture.name, func(t *testing.T) {
			want, _ := asObject(get(expected, fixture.name))
			if want == nil {
				t.Fatal("no expected outcome; add it to testdata/expected.json")
			}
			directory := filepath.Join(root, fixture.name)
			writeFixture(t, directory, fixture.files)
			placeholder := func(text string) string {
				escaped := jskit.JSONStringify(directory)
				return strings.ReplaceAll(text, escaped[1:len(escaped)-1], "<dir>")
			}
			options, err := ParseCommandLine(fixture.argv, directory, getenv)
			if rejected, isRejected := asObject(get(want, "rejected")); isRejected {
				var failure *Error
				if !errors.As(err, &failure) {
					t.Fatalf("Node exits %v with %q; lwconfig returned %v", get(rejected, "exitCode"), get(rejected, "stderr"), err)
				}
				if code := float64(failure.ExitCode()); code != get(rejected, "exitCode") {
					t.Errorf("exit code %v, Node %v", code, get(rejected, "exitCode"))
				}
				expectedStderr := winrecording.Paths(get(rejected, "stderr").(string), `\`)
				// The old launcher included crash advice for these mistakes and no scope hint for files.
				switch fixture.name {
				case "config-flag-empty", "only-empty", "skip-all", "confidence-text", "baseline-empty", "extends-cycle":
					expectedStderr = strings.TrimSuffix(expectedStderr, unexpectedErrorNote+"\n")
				case "file-as-directory":
					expectedStderr = "Expected a project directory. Pass the folder containing the file or use loadwise check --changed-since <ref> for changed lines.\n"
				}
				if stderr := strings.ReplaceAll(failure.Stderr(), directory, "<dir>"); stderr != expectedStderr {
					t.Errorf("stderr differs:\nwant %q\ngo   %q", expectedStderr, stderr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Node accepts the command line; lwconfig: %v", err)
			}
			derived := placeholder(jskit.JSONStringify(acceptedOutcome(t, options, fixture.probes)))
			if node := winrecording.Paths(jskit.JSONStringify(get(want, "accepted")), `\\`); derived != node {
				t.Errorf("outcome differs:\nnode %s\ngo   %s", node, derived)
			}
		})
	}
}

var limitFiles = []string{"src/a.ts", "src/legacy/b.ts", "scripts/x.ts"}

// acceptedOutcome is the record testdata/expected.json holds for a command line that is accepted.
func acceptedOutcome(t *testing.T, options *CheckOptions, probes *rule.Object) *rule.Object {
	t.Helper()
	settings := options.Settings
	baseline := rule.NewObject()
	for _, flag := range []struct {
		name   string
		option *BaselineFlag
	}{{"baseline", options.Baseline.Baseline}, {"writeBaseline", options.Baseline.WriteBaseline}} {
		if flag.option != nil {
			object := rule.NewObject()
			if flag.option.File != nil {
				object.Set("file", *flag.option.File)
			}
			baseline.Set(flag.name, object)
		}
	}
	settingsSummary := rule.NewObject().Set("filename", nullable(settings.Filename))
	if settings.Checkers != nil {
		settingsSummary.Set("checkers", jskit.AnyItems(settings.Checkers))
	} else {
		settingsSummary.Set("checkers", nil)
	}
	outcome := rule.NewObject().
		Set("format", options.Format).
		Set("directory", options.Directory).
		Set("selected", jskit.AnyItems(options.Selected)).
		Set("baseline", baseline).
		Set("notes", jskit.AnyItems(options.Notes)).
		Set("settings", settingsSummary).
		Set("probes", probeSettings(settings, options.Directory, probes))
	skipRules := SkipRules(settings, options, func(string) string { return "" })
	outcome.Set("skipRules", jskit.AnyItems(skipRules))
	sources := slices.DeleteFunc(slices.Clone(options.Selected), func(name string) bool { return name == "maint" })
	if len(sources) > 0 {
		primary := sources[0]
		if primary == "sec" && len(sources) > 1 {
			primary = sources[1]
		}
		ordered := append([]string{primary}, slices.DeleteFunc(slices.Clone(sources), func(name string) bool { return name == primary })...)
		policy, err := SourcePolicy(SourcePolicyInputFor(options, ordered, options.Directory))
		outcome.Set("policy", attemptOutcome(policy, err))
	}
	policy, _, err := MaintPayload(MaintPayloadInput{Settings: settings, Root: options.Directory, JSFiles: limitFiles})
	outcome.Set("maint", attemptOutcome(policy, err))
	return outcome
}

func nullable(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func attemptOutcome(value *rule.Object, err error) *rule.Object {
	if err != nil {
		return rule.NewObject().Set("error", err.Error())
	}
	return rule.NewObject().Set("value", value)
}

func probeSettings(settings *Settings, directory string, probes *rule.Object) *rule.Object {
	pairs := func(key string) [][]any {
		var result [][]any
		if probes == nil {
			return nil
		}
		items, _ := get(probes, key).([]any)
		for _, item := range items {
			result = append(result, item.([]any))
		}
		return result
	}
	mayShow, options, enabled, ignored := []any{}, []any{}, []any{}, []any{}
	if probes != nil {
		for _, ruleID := range stringsOf(get(probes, "mayShow")) {
			mayShow = append(mayShow, settings.MayShowHiddenRule(ruleID))
		}
	}
	for _, pair := range pairs("options") {
		if merged := settings.RuleOptions(pair[0].(string), pair[1].(string)); merged != nil {
			options = append(options, merged)
		} else {
			options = append(options, nil)
		}
	}
	for _, pair := range pairs("enabled") {
		enabled = append(enabled, settings.IsRuleEnabled(pair[0].(string), directory, pair[1].(string)))
	}
	for _, pair := range pairs("ignored") {
		ignored = append(ignored, settings.HasIgnore() && settings.IsIgnored(directory, pair[0].(string), pair[1].(bool)))
	}
	return rule.NewObject().Set("mayShow", mayShow).Set("options", options).Set("enabled", enabled).Set("ignored", ignored)
}
