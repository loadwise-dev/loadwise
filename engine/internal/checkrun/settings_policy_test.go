package checkrun

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

func writeSettingsProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// loadedSettings is the config of a folder as the scan asks it questions and as the finisher applies it.
func loadedSettings(t *testing.T, directory string, environment map[string]string, ignore ...string) (*lwconfig.Settings, *finish.Settings) {
	t.Helper()
	getenv := func(name string) string { return environment[name] }
	loaded, err := lwconfig.LoadWith(lwconfig.LoadOptions{Directory: directory, Ignore: ignore, Getenv: getenv})
	if err != nil {
		t.Fatal(err)
	}
	input := (&Context{Getenv: getenv}).settingsInput(loaded, ignore)
	return loaded, finish.NewSettings(StandaloneEnv(directory), input)
}

func settingsOfConfig(t *testing.T, config string, ignore ...string) (string, *finish.Settings) {
	t.Helper()
	root := writeSettingsProject(t, map[string]string{"loadwise.config.json": config})
	_, settings := loadedSettings(t, root, nil, ignore...)
	return root, settings
}

func ruleSite(ruleID string, file string, more ...jsv.Member) *jsv.Object {
	finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: ruleID}, jsv.Member{Key: "message", Value: "m"})
	if file != "" {
		finding.Set("file", file)
	}
	for _, member := range more {
		finding.Set(member.Key, member.Value)
	}
	return finding
}

func fileAndLevel(findings []*jsv.Object) []string {
	var described []string
	for _, finding := range findings {
		described = append(described, finding.Str("file")+" "+finding.Str("level"))
	}
	return described
}

func optionsText(settings *lwconfig.Settings, ruleID, file string) string {
	options := settings.RuleOptions(ruleID, file)
	if options == nil {
		return ""
	}
	return jskit.JSONStringify(options)
}

func TestInheritedPolicyKeepsEachBaseOfItsIgnoresAndOverrides(t *testing.T) {
	root := writeSettingsProject(t, map[string]string{
		".git/HEAD": "ref: refs/heads/main\n",
		"policy/shared.jsonc": `{ // Shared by packages
			"checkers": ["maint"],
			"ignore": ["../apps/web/ignored/**"],
			"rules": { "large-class": { "level": "warn", "options": { "maxMethods": 3 } } },
			"overrides": [{ "files": ["../apps/web/src/**"], "rules": { "array-repeated-find": "off" } }]
		}`,
		"apps/web/loadwise.config.json": `{
			"extends": "../../policy/shared.jsonc",
			"ignore": ["private/**"],
			"rules": { "large-class": { "level": "error", "options": { "maxLines": 50 } }, "array-repeated-find": "warn" },
			"overrides": [{ "files": ["legacy/**"], "rules": { "stray-console": "off" } }]
		}`,
	})
	web := filepath.Join(root, "apps", "web")
	loaded, settings := loadedSettings(t, web, nil)
	if !slices.Equal(loaded.Checkers, []string{"maint"}) {
		t.Errorf("checkers %v", loaded.Checkers)
	}
	if got := optionsText(loaded, "large-class", ""); got != `{"maxMethods":3,"maxLines":50}` {
		t.Errorf("options %s", got)
	}
	for file, ignored := range map[string]bool{"ignored/generated.ts": true, "private/generated.ts": true, "src/generated.ts": false} {
		if settings.IsIgnoredIn(web, file, false) != ignored || loaded.IsIgnored(web, file, false) != ignored {
			t.Errorf("ignored %s: want %t", file, ignored)
		}
	}
	// The base's override is read after the base's rules but before the child's, which therefore wins.
	if !loaded.IsRuleEnabled("array-repeated-find", web, "src/index.ts") {
		t.Error("the child's level does not supersede the base's override")
	}
	if loaded.IsRuleEnabled("stray-console", web, "legacy/index.ts") {
		t.Error("the child's override is not applied")
	}
}

func TestAChildBaseLevelSupersedesAParentOverrideButItsOwnOverrideReenables(t *testing.T) {
	const ruleID = "large-module"
	child := `{"extends":"../loadwise.config.json","ignore":[{"include":"private/example.ts"}],"rules":{"large-module":"off"}}`
	parent := writeSettingsProject(t, map[string]string{
		"loadwise.config.json":     `{"ignore":["app/private/**"],"overrides":[{"files":["app/src/**"],"rules":{"large-module":"warn"}}]}`,
		"app/loadwise.config.json": child,
	})
	directory := filepath.Join(parent, "app")
	loaded, settings := loadedSettings(t, directory, nil)
	if !loaded.IsRuleOffEverywhere(ruleID) || !settings.IsRuleOffEverywhere(ruleID) || loaded.IsRuleEnabled(ruleID, directory, "src/a.ts") {
		t.Error("the child's off level does not supersede the parent's override")
	}
	if !loaded.IsIgnored(directory, "private/example.ts", false) {
		t.Error("the child's include hides the parent's ignore")
	}
	overriding := child[:len(child)-1] + `,"overrides":[{"files":["src/**"],"rules":{"large-module":"error"}}]}`
	if err := os.WriteFile(filepath.Join(directory, "loadwise.config.json"), []byte(overriding), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, settings = loadedSettings(t, directory, nil)
	if loaded.IsRuleOffEverywhere(ruleID) || settings.IsRuleOffEverywhere(ruleID) {
		t.Error("the child's own override does not re-enable the rule")
	}
}

func TestRuleOptionsMergeInRulesAndMatchingOverrides(t *testing.T) {
	root := writeSettingsProject(t, map[string]string{"loadwise.config.json": `{
		"rules": {
			"deep-control-flow": { "level": "warn", "options": { "maxDepth": 3 } },
			"bcrypt-low-cost": { "level": "error", "options": { "minCost": 12 } },
			"large-class": { "level": "off", "options": { "maxMethods": 4 } }
		},
		"overrides": [
			{ "files": ["src/legacy/**"], "rules": { "deep-control-flow": { "level": "warn", "options": { "maxDepth": 6 } } } },
			{ "files": ["src/**"], "rules": { "large-class": { "level": "error", "options": { "maxLines": 60 } } } },
			{ "files": ["src/worker.ts"], "rules": { "large-class": "warn" } }
		]
	}`})
	loaded, _ := loadedSettings(t, root, nil)
	for _, test := range []struct{ ruleID, file, want string }{
		{"deep-control-flow", "src/app.ts", `{"maxDepth":3}`},
		{"deep-control-flow", "src/legacy/old.ts", `{"maxDepth":6}`},
		{"bcrypt-low-cost", "", `{"minCost":12}`},
		{"large-class", "src/worker.ts", `{"maxMethods":4,"maxLines":60}`},
		{"floating-promise", "src/worker.ts", ""},
	} {
		if got := optionsText(loaded, test.ruleID, test.file); got != test.want {
			t.Errorf("%s on %q: got %s, want %s", test.ruleID, test.file, got, test.want)
		}
	}
	if !loaded.IsRuleEnabled("large-module", root, "src/worker.ts") || !loaded.IsRuleEnabled("large-class", root, "src/worker.ts") {
		t.Error("a rule an override turns on is disabled")
	}
}

func TestConsoleMethodAllowancesAreDeduplicatedPerFile(t *testing.T) {
	root := writeSettingsProject(t, map[string]string{"loadwise.config.json": `{
		"rules": { "stray-console": { "level": "warn", "options": { "allowedMethods": ["error", "error", "error", "warn"] } } },
		"overrides": [
			{ "files": ["debug/**"], "rules": { "stray-console": { "level": "warn", "options": { "allowedMethods": ["debug", "debug"] } } } },
			{ "files": ["strict/**"], "rules": { "stray-console": { "level": "warn", "options": { "allowedMethods": [] } } } }
		]
	}`})
	loaded, _ := loadedSettings(t, root, nil)
	for file, want := range map[string]string{
		"src/worker.ts":    `{"allowedMethods":["error","warn"]}`,
		"debug/worker.ts":  `{"allowedMethods":["debug"]}`,
		"strict/worker.ts": `{"allowedMethods":[]}`,
	} {
		if got := optionsText(loaded, "stray-console", file); got != want {
			t.Errorf("%s: got %s, want %s", file, got, want)
		}
	}
}

func TestFileOverridesAndIgnoresDoNotSilenceFindingsOnTheProjectItself(t *testing.T) {
	root, settings := settingsOfConfig(t, `{"rules":{"large-module":"warn","large-class":"off"},`+
		`"overrides":[{"files":["**"],"rules":{"large-module":"off"}}],"ignore":["packages/**"]}`)
	kept := settings.Apply([]*jsv.Object{ruleSite("large-module", ""), ruleSite("large-module", "src/a.ts"), ruleSite("large-class", "")},
		filepath.Join(root, "packages", "app"))
	if got := fileAndLevel(kept); !slices.Equal(got, []string{" warn"}) {
		t.Errorf("got %q", got)
	}
}

func TestIgnoreGlobsDropMatchingFindings(t *testing.T) {
	root, settings := settingsOfConfig(t, `{"ignore":["generated","src/*.gen.ts","tools/**/x?.ts","lib/{a,b}/**"]}`)
	kept := []string{"src/main.ts", "src/deep/main.gen.ts", "tools/x12.ts", "lib/c/z.ts"}
	var findings []*jsv.Object
	for _, file := range append(slices.Clone(kept), "generated/a.ts", "src/main.gen.ts", "tools/x1.ts", "tools/a/b/xy.ts", "lib/a/z.ts") {
		findings = append(findings, ruleSite("pg-query-in-loop", file))
	}
	var got []string
	for _, finding := range settings.Apply(findings, root) {
		got = append(got, finding.Str("file"))
	}
	if !slices.Equal(got, kept) {
		t.Errorf("kept %q, want %q", got, kept)
	}
}

func TestLaterOverridesWinAndTheIgnoreOptionBeatsTheConfig(t *testing.T) {
	root, settings := settingsOfConfig(t, `{"rules":{"pg-query-in-loop":"warn"},"overrides":[`+
		`{"files":["src/**"],"rules":{"pg-query-in-loop":"error"}},{"files":["src/skip/**"],"rules":{"pg-query-in-loop":"off"}}]}`,
		"prisma-query-in-loop")
	kept := settings.Apply([]*jsv.Object{ruleSite("pg-query-in-loop", "other.ts"), ruleSite("pg-query-in-loop", "src/a.ts"),
		ruleSite("pg-query-in-loop", "src/skip/b.ts"), ruleSite("prisma-query-in-loop", "src/a.ts")}, root)
	if got := fileAndLevel(kept); !slices.Equal(got, []string{"other.ts warn", "src/a.ts error"}) {
		t.Errorf("got %q", got)
	}
}

func TestAnIgnoredSubtreeOnlyNeedsTraversalWhereALaterExceptionReachesIt(t *testing.T) {
	root := writeSettingsProject(t, map[string]string{"loadwise.config.json": `{"ignore":["generated",` +
		`{"include":"generated/reviewed"},"generated/reviewed/private","snapshots",` +
		`{"include":"snapshots/{stable,release}/keep.ts"},"./!literal"]}`})
	loaded, settings := loadedSettings(t, root, nil)
	for _, test := range []struct {
		file             string
		subtree, ignored bool
	}{
		{"generated", false, true},
		{"generated", true, false},
		{"generated/other", true, true},
		{"generated/reviewed/doc.ts", false, false},
		{"generated/reviewed/private", true, true},
		{"snapshots", true, false},
		{"snapshots/stable/keep.ts", false, false},
		{"snapshots/stable/other.ts", false, true},
		{"!literal", false, true},
	} {
		if loaded.IsIgnored(root, test.file, test.subtree) != test.ignored || settings.IsIgnoredIn(root, test.file, test.subtree) != test.ignored {
			t.Errorf("%s (subtree %t): want ignored %t", test.file, test.subtree, test.ignored)
		}
	}
	reordered := writeSettingsProject(t, map[string]string{"loadwise.config.json": `{"ignore":[{"include":"generated/reviewed"},"generated"]}`})
	loaded, _ = loadedSettings(t, reordered, nil)
	if !loaded.IsIgnored(reordered, "generated", true) {
		t.Error("an exception before the ignore keeps the subtree")
	}
}

// linkFolder links a folder as a user would; a junction needs no privilege on Windows.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, output)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestIgnoreGlobsMatchALinkedSubfolderByTheNameItWasGiven(t *testing.T) {
	root := writeSettingsProject(t, map[string]string{"loadwise.config.json": `{"ignore":["alias/**"]}`, "actual/file.ts": ""})
	linkFolder(t, filepath.Join(root, "actual"), filepath.Join(root, "alias"))
	_, settings := loadedSettings(t, root, nil)
	if !settings.IsIgnoredIn(root, "alias/file.ts", false) || settings.IsIgnoredIn(root, "actual/file.ts", false) {
		t.Error("the glob does not follow the name the file was given")
	}
	if kept := settings.Apply([]*jsv.Object{ruleSite("x", "alias/file.ts")}, root); len(kept) != 0 {
		t.Errorf("kept %d findings", len(kept))
	}
}

func hidingReasons(settings *finish.Settings, root string, findings ...*jsv.Object) []string {
	var reasons []string
	for _, finding := range settings.Apply(findings, root) {
		reasons = append(reasons, finding.Str("contextualReason"))
	}
	return reasons
}

func confirmed(reason string) []jsv.Member {
	return []jsv.Member{{Key: "confidence", Value: "confirmed"}, {Key: "confidenceReason", Value: reason}}
}

func TestDefaultPolicyHidesUnadmittedRulesOnly(t *testing.T) {
	root, settings := settingsOfConfig(t, `{}`)
	tables := &data.Get().Rules
	unproven := tables.UnprovenRuleReason
	for _, ruleID := range []string{"array-repeated-membership", "swallowed-error", "open-redirect", "http-call-without-timeout"} {
		if got := hidingReasons(settings, root, ruleSite(ruleID, "a.ts")); got[0] != unproven {
			t.Errorf("%s: %q", ruleID, got[0])
		}
	}
	shown := append(slices.Clone(tables.DefaultAdmittedRules), "unused-import", "a11y-img-missing-alt", "team-custom-rule",
		"pg-sequential-scan", "migration-index-not-concurrent", "api-removed-field", "pg-transaction-on-pool")
	for _, ruleID := range shown {
		if got := hidingReasons(settings, root, ruleSite(ruleID, "a.ts")); got[0] != "" {
			t.Errorf("%s is hidden: %q", ruleID, got[0])
		}
	}
	if got := hidingReasons(settings, root, ruleSite("node-callback-api", "a.ts")); got[0] != tables.ReviewFirstReason {
		t.Errorf("review-first: %q", got[0])
	}
	likely := ruleSite("array-repeated-membership", "a.ts", jsv.Member{Key: "confidence", Value: "likely"})
	possible := ruleSite("array-repeated-membership", "a.ts", jsv.Member{Key: "confidence", Value: "possible"})
	if got := hidingReasons(settings, root, likely, possible); !slices.Equal(got, []string{unproven, unproven}) {
		t.Errorf("likely and possible: %q", got)
	}
}

func TestAnExplicitLevelRestoresAHiddenRuleAndAnAnalyzerReasonStays(t *testing.T) {
	for _, level := range []string{"warn", "error"} {
		for _, ruleID := range []string{"array-repeated-membership", "node-callback-api"} {
			root, settings := settingsOfConfig(t, `{"rules":{"`+ruleID+`":"`+level+`"}}`)
			kept := settings.Apply([]*jsv.Object{ruleSite(ruleID, "a.ts")}, root)
			if kept[0].Str("contextualReason") != "" || kept[0].Str("level") != level {
				t.Errorf("%s %s: %q %q", ruleID, level, kept[0].Str("contextualReason"), kept[0].Str("level"))
			}
		}
	}
	root, settings := settingsOfConfig(t, `{}`)
	reviewed := ruleSite("array-repeated-membership", "a.ts", jsv.Member{Key: "contextualReason", Value: "Reviewed in source: fine."},
		jsv.Member{Key: "confidence", Value: "confirmed"})
	kept := settings.Apply([]*jsv.Object{reviewed}, root)
	if kept[0].Str("contextualReason") != "Reviewed in source: fine." || kept[0].Str("confidence") != "" {
		t.Errorf("analyzer reason: %q, confidence %q", kept[0].Str("contextualReason"), kept[0].Str("confidence"))
	}
}

func TestOnlyFactualEvidenceShowsAConfirmedHiddenRule(t *testing.T) {
	root, settings := settingsOfConfig(t, `{}`)
	tables := &data.Get().Rules
	for _, ruleID := range []string{"hardcoded-secret", "committed-secret"} {
		kept := settings.Apply([]*jsv.Object{
			ruleSite(ruleID, "a.ts"),
			ruleSite(ruleID, "a.ts", confirmed(tables.ProviderTokenEvidence)...),
			ruleSite(ruleID, "a.ts", confirmed(tables.CompletePrivateKeyEvidence)...),
			ruleSite(ruleID, "a.ts", confirmed("The value looks like a credential.")...),
		}, root)
		for index, hidden := range []bool{true, false, false, true} {
			if (kept[index].Str("contextualReason") == tables.UnprovenRuleReason) != hidden {
				t.Errorf("%s %d: %q", ruleID, index, kept[index].Str("contextualReason"))
			}
			if index > 0 && kept[index].Str("confidence") != "confirmed" {
				t.Errorf("%s %d lost its confirmation", ruleID, index)
			}
		}
	}
	advisory := ruleSite("dependency-known-vulnerability", "a.ts", jsv.Member{Key: "confidence", Value: "confirmed"})
	got := hidingReasons(settings, root, advisory, ruleSite("dependency-known-vulnerability", "a.ts"))
	if !slices.Equal(got, []string{"", tables.UnprovenRuleReason}) {
		t.Errorf("advisory: %q", got)
	}
	for _, ruleID := range []string{"node-sync-fs-in-async", "prisma-query-in-loop", "unbounded-promise-all", "json-parse-unguarded",
		"ssrf-request-url", "open-redirect", "auth-route-without-rate-limit", "array-repeated-membership", "node-callback-api"} {
		kept := settings.Apply([]*jsv.Object{ruleSite(ruleID, "a.ts", confirmed("proven here")...)}, root)
		if !finish.IsDefaultHidingReason(kept[0].Str("contextualReason")) || kept[0].Str("confidence") != "confirmed" ||
			kept[0].Str("confidenceReason") != "proven here" {
			t.Errorf("%s: %q, confidence %q", ruleID, kept[0].Str("contextualReason"), kept[0].Str("confidence"))
		}
	}
}

func TestShowUnprovenRulesLeavesReviewFirstRulesHidden(t *testing.T) {
	const unproven = "array-repeated-membership"
	root, settings := settingsOfConfig(t, `{"showUnprovenRules":true}`)
	kept := settings.Apply([]*jsv.Object{ruleSite(unproven, "a.ts"), ruleSite("node-callback-api", "a.ts")}, root)
	if kept[0].Str("contextualReason") != "" || kept[0].Str("level") != "" || kept[1].Str("contextualReason") != data.Get().Rules.ReviewFirstReason {
		t.Errorf("got %q, %q", kept[0].Str("contextualReason"), kept[1].Str("contextualReason"))
	}
	if count := settings.ExitCount(kept, nil, nil); count != 1 {
		t.Errorf("exit count %d", count)
	}
	plain := writeSettingsProject(t, map[string]string{"loadwise.config.json": `{}`})
	for value, shown := range map[string]bool{"": false, "1": true} {
		_, settings = loadedSettings(t, plain, map[string]string{showUnprovenRulesVariable: value})
		if got := hidingReasons(settings, plain, ruleSite(unproven, "a.ts")); (got[0] == "") != shown {
			t.Errorf("%s=%q: %q", showUnprovenRulesVariable, value, got[0])
		}
	}
}

func TestAMissingFileUnderALinkedRootStaysRelativeToTheResolvedBase(t *testing.T) {
	root := writeSettingsProject(t, map[string]string{"real/policy/loadwise.config.json": `{"ignore":["../apps/web/ignored/**"]}`,
		"real/apps/web/a.ts": ""})
	linked := filepath.Join(root, "linked")
	linkFolder(t, filepath.Join(root, "real"), linked)
	loaded, settings := loadedSettings(t, filepath.Join(linked, "policy"), nil)
	for _, spelling := range []string{linked, filepath.Join(root, "real")} {
		web := filepath.Join(spelling, "apps", "web")
		if !loaded.IsIgnored(web, "ignored/generated.ts", false) || !settings.IsIgnoredIn(web, "ignored/generated.ts", false) {
			t.Errorf("not ignored under %s", spelling)
		}
	}
}
