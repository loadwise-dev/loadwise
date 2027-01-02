package lwconfig

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	editorScanVariable        = "LOADWISE_EDITOR_SCAN"
	showUnprovenRulesVariable = "LOADWISE_SHOW_UNPROVEN_RULES"
	// collectFixSignalsVariable marks a checker child of `loadwise check` (automatic-fix-signal.ts).
	collectFixSignalsVariable = "LOADWISE_INTERNAL_COLLECT_FIX_SIGNALS"
)

var showUnprovenValue = regexp.MustCompile(`(?i)^(?:1|true)$`)

// Layer is one config of the extends chain, outermost first: what createSettings keeps of each file.
type Layer struct {
	Directory string
	// Rules is the file's own "rules" object; nil when it has none.
	Rules *rule.Object
	// Overrides are the file's own "overrides" entries as written.
	Overrides []*rule.Object
	Ignore    []model.IgnorePattern
	// ShowUnprovenRules is the file's own setting; nil when it does not set one.
	ShowUnprovenRules *bool

	overridesByRule map[string][]ruleOverride
	isIgnored       func(relativeFile string, subtree bool) bool
}

type ruleOverride struct {
	matches func(relativeFile string) bool
	level   string
	options *rule.Object
}

// Keep the declared order for the engine request and the matching subsequence for each rule.
func (layer *Layer) addOverride(override *rule.Object) {
	layer.Overrides = append(layer.Overrides, override)
	if layer.overridesByRule == nil {
		layer.overridesByRule = make(map[string][]ruleOverride)
	}
	matches := system.CreateGlobMatcher(stringsOf(get(override, "files")))
	rules, _ := asObject(get(override, "rules"))
	for _, ruleID := range rules.Keys() {
		setting := get(rules, ruleID)
		layer.overridesByRule[ruleID] = append(layer.overridesByRule[ruleID], ruleOverride{
			matches: matches, level: levelOf(setting), options: optionsOf(setting),
		})
	}
}

// Settings is LoadwiseSettings of lib/shared/config.ts: the loaded config chain and the questions checkers ask it.
type Settings struct {
	// Filename and Directory name the loaded config; both are "" without one.
	Filename  string
	Directory string
	// Performance, Maintainability, Security and Accessibility are the policy sections as written (inherited along
	// the chain); nil when absent.
	Performance     any
	Maintainability any
	Security        any
	Accessibility   any
	// Checkers is the config's checker selection; nil when absent.
	Checkers []string
	// DeclarativeRules are the chain's rule-pack rules; nil when no file names a rule pack.
	DeclarativeRules []DeclarativeImportRule
	Layers           []*Layer
	// Notes are the stderr lines loading printed (the ignored loadwise.config.jsonc note).
	Notes []string

	loaded            *Loaded
	cliOff            map[string]bool
	showUnprovenRules bool
}

// LoadOptions are the inputs of loadSettings.
type LoadOptions struct {
	// Directory is the project folder whose config is read when Explicit is nil.
	Directory string
	// Explicit is --config (check) or --loadwise-config (a checker); nil when absent.
	Explicit *string
	// Ignore holds the --ignore rule ids, which turn their rules off and must be known.
	Ignore []string
	// ConfigFlag names the flag in the jsonc note: "--config" for check; "" means "--loadwise-config".
	ConfigFlag string
	// Cwd resolves a relative Explicit; "" is the process's working directory.
	Cwd string
	// Getenv reads the environment; nil is os.Getenv.
	Getenv func(string) string
}

// Load is loadSettings({ directory, explicit }) of lib/shared/config.ts.
func Load(directory string, explicit *string) (*Settings, error) {
	return LoadWith(LoadOptions{Directory: directory, Explicit: explicit})
}

// Explicit config paths resolve from the invocation directory, even when the project is elsewhere.
func jsoncArgument(directory, cwd string) string {
	filename := filepath.Join(directory, JSONCConfigFileName)
	if absolute, err := filepath.Abs(filename); err == nil {
		filename = absolute
	}
	if relative, err := filepath.Rel(cwd, filename); err == nil {
		filename = relative
	}
	if strings.HasPrefix(filename, "-") {
		filename = "./" + filename
	}
	return system.TerminalSafe(text.QuoteArgument(filepath.ToSlash(filename), runtime.GOOS == "windows"))
}

// LoadWith is loadSettings of lib/shared/config.ts.
func LoadWith(options LoadOptions) (*Settings, error) {
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	cwd := options.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	configFlag := options.ConfigFlag
	if configFlag == "" {
		configFlag = "--loadwise-config"
	}
	loaded, err := LoadConfig(options.Directory, options.Explicit, cwd, getenv)
	if err != nil {
		return nil, err
	}
	var notes []string
	if options.Explicit == nil && getenv(collectFixSignalsVariable) == "" &&
		isFile(filepath.Join(options.Directory, ConfigFileName)) && isFile(filepath.Join(options.Directory, JSONCConfigFileName)) {
		notes = append(notes, "Note: "+JSONCConfigFileName+" is ignored because "+ConfigFileName+
			" in the same folder takes precedence. Remove one of them, or select "+JSONCConfigFileName+" with "+
			configFlag+" "+jsoncArgument(options.Directory, cwd)+".")
	}
	var declarative []DeclarativeImportRule
	if loaded != nil {
		declarative = loaded.DeclarativeRules
	}
	if unknown := unknownRuleIDs(options.Ignore, declarative); len(unknown) > 0 {
		return nil, newError("Unknown rule id: " + strings.Join(unknown, ", ") + didYouMean(unknown[0], newKnownRules(declarative).order))
	}
	settings := createSettings(loaded, options.Ignore, getenv)
	settings.Notes = notes
	return settings, nil
}

// LoadSourceSettings is loadSourceSettings: the settings a source checker child loads, which reports the first
// unknown --ignore id in its own words.
func LoadSourceSettings(directory string, explicit *string, ignore []string, getenv func(string) string) (*Settings, error) {
	settings, err := LoadWith(LoadOptions{Directory: directory, Explicit: explicit, Getenv: getenv})
	if err != nil {
		return nil, err
	}
	if unknown := unknownRuleIDs(ignore, settings.DeclarativeRules); len(unknown) > 0 {
		return nil, newError("Unknown source rule: " + unknown[0])
	}
	return settings, nil
}

func unknownRuleIDs(ignore []string, declarative []DeclarativeImportRule) []string {
	if len(ignore) == 0 {
		return nil
	}
	known := newKnownRules(declarative)
	var unknown []string
	for _, ruleID := range ignore {
		if !known.has[ruleID] {
			unknown = append(unknown, ruleID)
		}
	}
	return unknown
}

func ignorePatterns(value any) []model.IgnorePattern {
	items, _ := value.([]any)
	patterns := []model.IgnorePattern{}
	for _, item := range items {
		if text, isString := item.(string); isString {
			patterns = append(patterns, model.IgnorePattern{Pattern: text})
		} else if object, isObject := asObject(item); isObject {
			include, _ := get(object, "include").(string)
			patterns = append(patterns, model.IgnorePattern{Include: include, IsInclude: true})
		}
	}
	return patterns
}

func createSettings(loaded *Loaded, cliIgnore []string, getenv func(string) string) *Settings {
	settings := &Settings{loaded: loaded, cliOff: map[string]bool{}}
	for _, ruleID := range cliIgnore {
		settings.cliOff[ruleID] = true
	}
	var sources []*Loaded
	for source := loaded; source != nil; source = source.Parent {
		sources = append([]*Loaded{source}, sources...)
	}
	for _, source := range sources {
		layer := &Layer{Directory: source.Directory, Ignore: ignorePatterns(get(source.Config, "ignore"))}
		layer.Rules, _ = asObject(get(source.Config, "rules"))
		overrides, _ := get(source.Config, "overrides").([]any)
		for _, item := range overrides {
			override, _ := asObject(item)
			layer.addOverride(override)
		}
		if shown, isBool := get(source.Config, "showUnprovenRules").(bool); isBool {
			layer.ShowUnprovenRules = &shown
		}
		layer.isIgnored = system.CreateIgnoreMatcher(layer.Ignore)
		settings.Layers = append(settings.Layers, layer)
	}
	settings.showUnprovenRules = showUnprovenValue.MatchString(getenv(showUnprovenRulesVariable))
	if !settings.showUnprovenRules {
		for _, layer := range settings.Layers {
			if layer.ShowUnprovenRules != nil {
				settings.showUnprovenRules = *layer.ShowUnprovenRules
			}
		}
	}
	if loaded == nil {
		return settings
	}
	settings.Filename, settings.Directory = loaded.Filename, loaded.Directory
	settings.Performance, _ = loaded.Config.Get("performance")
	settings.Maintainability, _ = loaded.Config.Get("maintainability")
	settings.Security, _ = loaded.Config.Get("security")
	settings.Accessibility, _ = loaded.Config.Get("accessibility")
	if checkers, present := loaded.Config.Get("checkers"); present {
		settings.Checkers = stringsOf(checkers)
	}
	settings.DeclarativeRules = loaded.DeclarativeRules
	return settings
}

// Loaded is the config chain the settings came from; nil without a config.
func (s *Settings) Loaded() *Loaded { return s.loaded }

// levelOf is levelOf of config.ts: the level of a setting, a level string or an object with one.
func levelOf(setting any) string {
	if object, isObject := asObject(setting); isObject {
		level, _ := get(object, "level").(string)
		return level
	}
	level, _ := setting.(string)
	return level
}

func optionsOf(setting any) *rule.Object {
	if object, isObject := asObject(setting); isObject {
		options, _ := asObject(get(object, "options"))
		return options
	}
	return nil
}

func (s *Settings) relativeTo(base, file string) string {
	return sharedcore.RelativeToBase(observed.FS(), base, file)
}

// levelFor is the level a file's findings of the rule get: "" when no config names it.
func (s *Settings) levelFor(ruleID string, file *string) string {
	if s.cliOff[ruleID] {
		return "off"
	}
	level := ""
	for _, layer := range s.Layers {
		if layer.Rules != nil && hasOwn(layer.Rules, ruleID) {
			level = levelOf(get(layer.Rules, ruleID))
		}
		overrides := layer.overridesByRule[ruleID]
		if file == nil || len(overrides) == 0 {
			continue
		}
		relative := s.relativeTo(layer.Directory, *file)
		for _, override := range overrides {
			if override.matches(relative) {
				level = override.level
			}
		}
	}
	return level
}

// IsRuleEnabled is isRuleEnabled(ruleId, fileBase, file): false when the rule is off for that file.
func (s *Settings) IsRuleEnabled(ruleID, fileBase, file string) bool {
	resolved := resolvePath(fileBase, file)
	return s.levelFor(ruleID, &resolved) != "off"
}

// IsRuleOffEverywhere is true when no file can turn the rule back on.
func (s *Settings) IsRuleOffEverywhere(ruleID string) bool {
	if s.cliOff[ruleID] {
		return true
	}
	disabled := false
	for _, layer := range s.Layers {
		if layer.Rules != nil && hasOwn(layer.Rules, ruleID) {
			disabled = levelOf(get(layer.Rules, ruleID)) == "off"
		}
		if !disabled {
			continue
		}
		for _, override := range layer.overridesByRule[ruleID] {
			if override.level != "off" {
				disabled = false
				break
			}
		}
	}
	return disabled
}

// MayEnableRule is mayEnableRule: false only when the rule is off everywhere.
func (s *Settings) MayEnableRule(ruleID string) bool { return !s.IsRuleOffEverywhere(ruleID) }

// MayShowHiddenRule is true when the config can show a rule the strict default hides: showUnprovenRules, or a "warn"
// or "error" level for it anywhere in the chain.
func (s *Settings) MayShowHiddenRule(ruleID string) bool {
	if s.showUnprovenRules {
		return true
	}
	shows := func(setting any) bool {
		level := levelOf(setting)
		return level == "warn" || level == "error"
	}
	for _, layer := range s.Layers {
		if layer.Rules != nil && hasOwn(layer.Rules, ruleID) && shows(get(layer.Rules, ruleID)) {
			return true
		}
		for _, override := range layer.overridesByRule[ruleID] {
			if shows(override.level) {
				return true
			}
		}
	}
	return false
}

// ShowsUnprovenRules is the effective showUnprovenRules: the environment variable or the nearest config's setting.
func (s *Settings) ShowsUnprovenRules() bool { return s.showUnprovenRules }

// RuleOptions is ruleOptions(ruleId, relativeFile): the rule's options merged along the chain, then those of every
// override matching the file (relative to the config folder); nil when none apply. An empty relativeFile reads the
// rules sections only.
func (s *Settings) RuleOptions(ruleID, relativeFile string) *rule.Object {
	var merged *rule.Object
	merge := func(options *rule.Object) {
		if merged == nil {
			merged = rule.NewObject()
		}
		merged.Assign(options)
	}
	var file string
	for _, layer := range s.Layers {
		if layer.Rules != nil && hasOwn(layer.Rules, ruleID) {
			if options := optionsOf(get(layer.Rules, ruleID)); options != nil {
				merge(options)
			}
		}
		if s.loaded == nil || relativeFile == "" {
			continue
		}
		relative := ""
		computed := false
		for _, override := range layer.overridesByRule[ruleID] {
			if override.options == nil {
				continue
			}
			if file == "" {
				file = resolvePath(s.loaded.Directory, relativeFile)
			}
			if !computed {
				relative, computed = s.relativeTo(layer.Directory, file), true
			}
			if override.matches(relative) {
				merge(override.options)
			}
		}
	}
	return merged
}

// HasIgnore is true when some config of the chain ignores paths (settings.isIgnored is defined).
func (s *Settings) HasIgnore() bool {
	return slices.ContainsFunc(s.Layers, func(layer *Layer) bool { return len(layer.Ignore) > 0 })
}

// IsIgnored is isIgnored(fileBase, file, subtree): whether a config of the chain ignores the file.
func (s *Settings) IsIgnored(fileBase, file string, subtree bool) bool {
	absolute := resolvePath(fileBase, file)
	for _, layer := range s.Layers {
		if len(layer.Ignore) > 0 && layer.isIgnored(s.relativeTo(layer.Directory, absolute), subtree) {
			return true
		}
	}
	return false
}
