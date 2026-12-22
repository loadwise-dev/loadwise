package lwconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const (
	engineVariable           = "LOADWISE_ENGINE"
	runHiddenRulesVariable   = "LOADWISE_INTERNAL_RUN_HIDDEN_RULES"
	defaultBaselineFileName  = "loadwise-baseline.json"
	skipHiddenRulesFlag      = "--skip-hidden-rules"
	performanceSectionPrefix = "Cannot load the \"performance\" section of "
)

// SkipsHiddenRules is skipsHiddenRules of lib/shared/check.ts: whether check asks its source checkers to leave the
// rules a default report hides unrun.
func SkipsHiddenRules(options *CheckOptions, getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	values := options.Values
	// A scan for fixes runs every rule, as scanForFixes does; a standalone checker does too.
	return options.Standalone == nil && getenv(engineVariable) == "go" && options.FixSelection == nil && !options.Runs &&
		(options.Format == "text" || options.Format == "json") &&
		!values.IncludeContextual && !values.Confidence && !values.Review && !values.ReportUnusedDismissals &&
		(values.FailOn == nil || *values.FailOn != "contract") &&
		options.Baseline.Baseline == nil && options.Baseline.WriteBaseline == nil &&
		getenv(editorScanVariable) != "1" && getenv(runHiddenRulesVariable) != "1"
}

// SkipRules is request.skipRules of a source checker child of check (selectSkippedRules and skipFilter): the
// unrunnable hidden rules sorted, or nil when the child runs every rule. The child checks the same config, so the
// check settings answer mayShowHiddenRule.
func SkipRules(settings *Settings, options *CheckOptions, getenv func(string) string) []string {
	if !SkipsHiddenRules(options, getenv) || options.Values.Watch {
		return nil
	}
	rules := unrunnableHiddenRules(settings.MayShowHiddenRule)
	if len(rules) == 0 {
		return nil
	}
	sort.Strings(rules)
	return rules
}

// optionArguments is optionArguments of lib/shared/system/shell-argument.ts: a value that starts with a dash is
// attached with `=` so the child does not read it as an option.
func optionArguments(flag, value string) []string {
	if strings.HasPrefix(value, "-") {
		return []string{flag + "=" + value}
	}
	return []string{flag, value}
}

// baselineFile is resolveBaselineFile: the named file from the working directory, or loadwise-baseline.json in the
// project.
func baselineFile(option *BaselineFlag, directory, cwd string) string {
	if option.File == nil {
		return filepath.Join(directory, defaultBaselineFileName)
	}
	return resolvePath(cwd, *option.File)
}

// SharedArgs is sharedArgs of lib/shared/check.ts: the flags every checker child of check receives.
func SharedArgs(options *CheckOptions) []string {
	values := options.Values
	var args []string
	if options.Settings.Filename != "" {
		args = append(args, "--loadwise-config", options.Settings.Filename)
	}
	if options.Baseline.WriteBaseline != nil {
		args = append(args, "--write-baseline="+baselineFile(options.Baseline.WriteBaseline, options.Directory, options.Cwd))
	} else if options.Baseline.Baseline != nil {
		args = append(args, "--baseline="+baselineFile(options.Baseline.Baseline, options.Directory, options.Cwd))
	}
	if options.Format != "text" {
		args = append(args, "--json")
	}
	if values.IncludeContextual {
		args = append(args, "--include-contextual")
	}
	if values.Staged {
		args = append(args, "--staged")
	}
	if values.ChangedSince != nil {
		args = append(args, optionArguments("--changed-since", *values.ChangedSince)...)
	}
	if values.FailOn != nil {
		args = append(args, "--fail-on", *values.FailOn)
	}
	if values.MinImpact != nil {
		args = append(args, "--min-impact", *values.MinImpact)
	}
	return args
}

// IgnoredRules are the --ignore ids check hands to one checker (ignoreArgs): those of its own rules, and for maint
// also the project's rule-pack rules.
func IgnoredRules(options *CheckOptions, checker string) []string {
	// A standalone checker takes every id, which loading its settings has validated.
	if options.Standalone != nil {
		return slices.Clone(options.Values.Ignore)
	}
	own := setOf(KnownRules(PillarName(checker)))
	var ignored []string
	for _, ruleID := range options.Values.Ignore {
		if own[ruleID] || (checker == "maint" && slices.ContainsFunc(options.Settings.DeclarativeRules,
			func(rule DeclarativeImportRule) bool { return rule.RuleID == ruleID })) {
			ignored = append(ignored, ruleID)
		}
	}
	return ignored
}

// ChildFlags are the flags of one checker's child after its directory and --workspace arguments (optionsFor in
// scanCheck): the shared flags, its --ignore ids and --skip-hidden-rules for a source checker.
func ChildFlags(options *CheckOptions, checker string, getenv func(string) string) []string {
	flags := SharedArgs(options)
	for _, ruleID := range IgnoredRules(options, checker) {
		flags = append(flags, optionArguments("--ignore", ruleID)...)
	}
	if checker != "maint" && SkipsHiddenRules(options, getenv) {
		flags = append(flags, skipHiddenRulesFlag)
	}
	return flags
}

// SharedChildIgnores are the --ignore ids of the child that runs several source checkers together
// (runSharedSourceCheck): the primary checker's, then those of each other checker in order.
func SharedChildIgnores(options *CheckOptions, primary string, others []string) []string {
	ignored := IgnoredRules(options, primary)
	for _, other := range others {
		ignored = append(ignored, IgnoredRules(options, other)...)
	}
	return ignored
}

// SourcePolicyInput is what a source checker child (lib/performance/cli/cli-scan.ts) builds its engine policy from.
type SourcePolicyInput struct {
	// Settings are the child's settings: the check settings, as the child loads the same config.
	Settings *Settings
	// Directory is the child's scan directory: the project folder, or a workspace's.
	Directory string
	// ExplicitConfig is the child's --loadwise-config; nil without one.
	ExplicitConfig *string
	// Ignore are the child's --ignore ids.
	Ignore []string
	// MinImpact is the --min-impact the analyzers read; "" leaves them unnarrowed.
	MinImpact string
	// RunsPerformance is true when performance is the child's command or in its --with list.
	RunsPerformance bool
	// CompleteScan is true without --staged, --changed-since, --workspace or named files.
	CompleteScan bool
	Watch        bool
	// PolicyFile is --policy, which replaces the "performance" section of the config.
	PolicyFile string
}

// SourcePolicyInputFor is the policy input of the source child of check that runs the given checkers (the first is
// the child's command), scanning directory.
func SourcePolicyInputFor(options *CheckOptions, checkers []string, directory string) SourcePolicyInput {
	input := SourcePolicyInput{
		Settings:        options.Settings,
		Directory:       directory,
		Ignore:          SharedChildIgnores(options, checkers[0], checkers[1:]),
		RunsPerformance: slices.Contains(checkers, "perf"),
		CompleteScan: !options.Values.Staged && options.Values.ChangedSince == nil &&
			len(options.Values.Workspace) == 0,
	}
	if input.Ignore == nil {
		input.Ignore = []string{}
	}
	if options.Settings.Filename != "" {
		filename := options.Settings.Filename
		input.ExplicitConfig = &filename
	}
	if standalone := options.Standalone; standalone != nil {
		input.PolicyFile = standalone.PolicyFile
		input.CompleteScan = input.CompleteScan && !standalone.NamedFiles
	}
	return input
}

// SourcePolicy is request.policy of the engine request a source checker sends: { data, functions, recipe,
// ruleSettings } as JSON.stringify writes it (policyForSettings, portablePolicy, engineRequest).
func SourcePolicy(input SourcePolicyInput) (*rule.Object, error) {
	settings := input.Settings
	data := rule.NewObject()
	if input.PolicyFile != "" {
		policy, err := LoadQueryPolicy(input.PolicyFile)
		if err != nil {
			return nil, err
		}
		data.Assign(policy)
	} else if settings.Filename != "" && isTruthy(settings.Performance) {
		policy, err := performanceSection(settings.Filename)
		if err != nil {
			return nil, newError(performanceSectionPrefix + settings.Filename + ": " + err.Error())
		}
		data.Assign(policy)
	}
	projectDirectory := input.Directory
	if settings.Filename != "" {
		projectDirectory = filepath.Dir(settings.Filename)
	}
	data.Set("projectDirectory", projectDirectory)
	if settings.Security != nil {
		data.Set("security", ordered(settings.Security))
	}
	if settings.Accessibility != nil {
		data.Set("accessibility", ordered(settings.Accessibility))
	}
	data.Set("ignoredRules", stringItems(input.Ignore))
	if input.MinImpact != "" {
		data.Set("minImpact", input.MinImpact)
	}
	data.Set("completeScan", input.CompleteScan)

	performanceRules := rule.NewObject().
		Set("runsPerformance", input.RunsPerformance).
		Set("ignore", stringItems(input.Ignore)).
		Set("directory", input.Directory)
	if input.Watch {
		performanceRules.Set("watch", true)
	}
	recipe := rule.NewObject().Set("settingsDirectory", input.Directory)
	if input.ExplicitConfig != nil {
		recipe.Set("explicitConfig", *input.ExplicitConfig)
	}
	recipe.Set("performanceRules", performanceRules)

	return rule.NewObject().
		Set("data", data).
		Set("functions", []any{"ruleOptions", "isRuleEnabled", "performanceRuleEnabled"}).
		Set("recipe", recipe).
		Set("ruleSettings", RuleSettingsObject(settings)), nil
}

// ProtocolPolicy decodes a SourcePolicy result into the engine's protocol type.
func ProtocolPolicy(policy *rule.Object) (*protocol.Policy, error) {
	encoded, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	decoded := &protocol.Policy{}
	return decoded, json.Unmarshal(encoded, decoded)
}

// RuleSettingsObject is ruleSettingsOf of lib/performance/engine/go-engine.ts: the config folder and the rule layers
// of the chain, outermost first.
func RuleSettingsObject(settings *Settings) *rule.Object {
	result := rule.NewObject()
	if settings.Filename != "" {
		result.Set("directory", absolute(settings.Directory))
	}
	layers := []any{}
	for _, layer := range settings.Layers {
		object := rule.NewObject().Set("directory", absolute(layer.Directory))
		if layer.Rules != nil {
			object.Set("rules", ordered(layer.Rules))
		}
		overrides := []any{}
		for _, override := range layer.Overrides {
			overrides = append(overrides, ordered(override))
		}
		object.Set("overrides", overrides)
		layers = append(layers, object)
	}
	return result.Set("layers", layers)
}

func absolute(path string) string {
	resolved, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return resolved
}

func stringItems(values []string) []any {
	items := make([]any, len(values))
	for index, value := range values {
		items[index] = value
	}
	return items
}

// isTruthy is JavaScript truthiness for a parsed JSON value.
func isTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case float64:
		return typed != 0
	case string:
		return typed != ""
	}
	return true
}

// performanceSection is configPolicySource(filename).read(): the config loaded again from that file and its
// "performance" section validated as a query policy.
func performanceSection(filename string) (*rule.Object, error) {
	loaded, err := LoadConfig(filepath.Dir(filename), &filename, filepath.Dir(filename), os.Getenv)
	if err != nil {
		return nil, err
	}
	section, _ := loaded.Config.Get("performance")
	return ValidateQueryPolicy(section)
}
