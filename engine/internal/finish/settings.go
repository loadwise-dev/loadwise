package finish

import (
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// ConfigLayer is one loaded config file of the chain createSettings walks: its folder and parsed contents.
type ConfigLayer struct {
	Filename  string
	Directory string
	Config    *jsv.Object
}

// SettingsInput is what createSettings is made from: the config chain, outermost first, the --ignore rule ids and
// LOADWISE_SHOW_UNPROVEN_RULES.
type SettingsInput struct {
	Chain                     []ConfigLayer
	CLIIgnore                 []string
	ShowUnprovenRulesVariable string
}

type settingsOverride struct {
	matches func(string) bool
	rules   *jsv.Object
}

type settingsLayer struct {
	directory string
	config    *jsv.Object
	ignores   bool
	isIgnored func(string, bool) bool
	overrides []settingsOverride
}

// Settings is the part of LoadwiseSettings the finisher calls: apply, exitCount, warningNote and the rule visibility
// queries.
type Settings struct {
	env               *Env
	layers            []settingsLayer
	fileDependent     bool
	cliOff            map[string]bool
	showUnprovenRules bool
	// Filename is the nearest config file, "" without one.
	Filename string
}

var showUnprovenRulesVariable = regexp.MustCompile(`(?i)^(?:1|true)$`)

// NewSettings is createSettings.
func NewSettings(env *Env, input SettingsInput) *Settings {
	settings := &Settings{env: env, cliOff: map[string]bool{}}
	for _, ruleID := range input.CLIIgnore {
		settings.cliOff[ruleID] = true
	}
	shown := false
	for _, source := range input.Chain {
		config := source.Config
		if config == nil {
			config = jsv.NewObject()
		}
		layer := settingsLayer{directory: source.Directory, config: config}
		ignore := ignorePatterns(config.Get("ignore"))
		layer.ignores = len(ignore) > 0
		layer.isIgnored = system.CreateIgnoreMatcher(ignore)
		for _, item := range arrayOf(config.Get("overrides")) {
			override, _ := item.(*jsv.Object)
			if override == nil {
				continue
			}
			rulesObject := override.Object("rules")
			if rulesObject == nil {
				rulesObject = jsv.NewObject()
			}
			layer.overrides = append(layer.overrides, settingsOverride{
				matches: system.CreateGlobMatcher(stringsOf(override.Get("files"))),
				rules:   rulesObject,
			})
		}
		if value, ok := config.Get("showUnprovenRules").(bool); ok {
			shown = value
		}
		settings.layers = append(settings.layers, layer)
		settings.fileDependent = settings.fileDependent || layer.ignores || len(layer.overrides) != 0
		settings.Filename = source.Filename
	}
	settings.showUnprovenRules = showUnprovenRulesVariable.MatchString(input.ShowUnprovenRulesVariable) || shown
	return settings
}

func arrayOf(value jsv.Value) []any {
	items, _ := value.([]any)
	return items
}

func stringsOf(value jsv.Value) []string {
	var texts []string
	for _, item := range arrayOf(value) {
		texts = append(texts, JSString(item))
	}
	return texts
}

func ignorePatterns(value jsv.Value) []model.IgnorePattern {
	var patterns []model.IgnorePattern
	for _, item := range arrayOf(value) {
		if object, ok := item.(*jsv.Object); ok {
			patterns = append(patterns, model.IgnorePattern{IsInclude: true, Include: object.Str("include")})
		} else {
			patterns = append(patterns, model.IgnorePattern{Pattern: JSString(item)})
		}
	}
	return patterns
}

// levelOf is levelOf: a setting's level, "" for undefined.
func levelOf(setting jsv.Value) string {
	if object, ok := setting.(*jsv.Object); ok {
		return object.Str("level")
	}
	text, _ := setting.(string)
	return text
}

func ownSetting(rulesObject *jsv.Object, ruleID string) (jsv.Value, bool) {
	if rulesObject == nil || !rulesObject.Has(ruleID) {
		return nil, false
	}
	return rulesObject.Get(ruleID), true
}

// relativeToBase is project-root relativeToBase: file relative to base with "/" separators, compared through real
// paths when the plain relative path leaves base.
func (e *Env) relativeToBase(base, file string) string {
	relative := e.Path.Relative(e.Cwd, base, file)
	if system.IsParentRelative(relative) || e.Path.IsAbsolute(relative) {
		parent := e.realExistingPrefix(e.Path.Dirname(file))
		relative = e.Path.Relative(e.Cwd, e.realDirectory(base), e.Path.Join(parent, e.Path.Basename(file)))
	}
	return e.Path.ToPosix(relative)
}

func (e *Env) realpath(path string) (string, bool) {
	if e.Realpath == nil {
		return e.Resolve(path), true
	}
	return e.Realpath(path)
}

func (e *Env) realDirectory(directory string) string {
	if real, ok := e.realpath(directory); ok {
		return real
	}
	return e.Resolve(directory)
}

func (e *Env) realExistingPrefix(target string) string {
	var missing []string
	for current := e.Resolve(target); ; current = e.Path.Dirname(current) {
		if real, ok := e.realpath(current); ok {
			slices.Reverse(missing)
			return e.Path.Join(append([]string{real}, missing...)...)
		}
		if current == e.Path.Dirname(current) {
			return e.Resolve(target)
		}
		missing = append(missing, e.Path.Basename(current))
	}
}

type fileSettings struct {
	ignored bool
	rules   []*jsv.Object
}

// Match each layer once per file. Keep the matching rules in precedence order.
func (s *Settings) settingsForFile(absolute string) fileSettings {
	var matched fileSettings
	for _, layer := range s.layers {
		if rules := layer.config.Object("rules"); rules != nil {
			matched.rules = append(matched.rules, rules)
		}
		if absolute == "" || (!layer.ignores && len(layer.overrides) == 0) {
			continue
		}
		relative := s.env.relativeToBase(layer.directory, absolute)
		if layer.ignores && layer.isIgnored(relative, false) {
			return fileSettings{ignored: true}
		}
		for _, override := range layer.overrides {
			if override.matches(relative) {
				matched.rules = append(matched.rules, override.rules)
			}
		}
	}
	return matched
}

func (matched fileSettings) levelFor(ruleID string) string {
	for index := len(matched.rules) - 1; index >= 0; index-- {
		if setting, ok := ownSetting(matched.rules[index], ruleID); ok {
			return levelOf(setting)
		}
	}
	return ""
}

// IsRuleOffEverywhere is isRuleOffEverywhere.
func (s *Settings) IsRuleOffEverywhere(ruleID string) bool {
	if s.cliOff[ruleID] {
		return true
	}
	disabled := false
	for _, layer := range s.layers {
		if setting, ok := ownSetting(layer.config.Object("rules"), ruleID); ok {
			disabled = levelOf(setting) == "off"
		}
		if !disabled {
			continue
		}
		for _, override := range layer.overrides {
			if setting, ok := ownSetting(override.rules, ruleID); ok && levelOf(setting) != "off" {
				disabled = false
				break
			}
		}
	}
	return disabled
}

// MayEnableRule is mayEnableRule.
func (s *Settings) MayEnableRule(ruleID string) bool { return !s.IsRuleOffEverywhere(ruleID) }

// MayShowHiddenRule is mayShowHiddenRule: showUnprovenRules, or a "warn" or "error" level for the rule anywhere.
func (s *Settings) MayShowHiddenRule(ruleID string) bool {
	if s.showUnprovenRules {
		return true
	}
	shows := func(setting jsv.Value) bool {
		level := levelOf(setting)
		return level == "warn" || level == "error"
	}
	for _, layer := range s.layers {
		if setting, ok := ownSetting(layer.config.Object("rules"), ruleID); ok && shows(setting) {
			return true
		}
		for _, override := range layer.overrides {
			if setting, ok := ownSetting(override.rules, ruleID); ok && shows(setting) {
				return true
			}
		}
	}
	return false
}

// IsIgnoredIn is isIgnoredIn.
func (s *Settings) IsIgnoredIn(fileBase, file string, subtree bool) bool {
	absolute := s.env.Resolve(fileBase, file)
	for _, layer := range s.layers {
		if layer.ignores && layer.isIgnored(s.env.relativeToBase(layer.directory, absolute), subtree) {
			return true
		}
	}
	return false
}

// Apply is settings.apply: it drops ignored paths and "off" rules, tags the rest with their "warn" or "error" level and
// gives hidden rules their contextual reason. fileBase is the folder the findings' paths are relative to.
func (s *Settings) Apply(findings []*jsv.Object, fileBase string) []*jsv.Object {
	var remembered func(*jsv.Object) string
	if s.env.Remembered != nil {
		remembered = s.env.Remembered(fileBase, findings...)
	}
	kept := []*jsv.Object{}
	defaults := s.settingsForFile("")
	byFile := map[string]fileSettings{}
	settingsForFinding := func(finding *jsv.Object) fileSettings {
		if !s.fileDependent {
			return defaults
		}
		file, hasFile := truthyString(finding.Get("file"))
		if !hasFile {
			return defaults
		}
		if matched, known := byFile[file]; known {
			return matched
		}
		matched := s.settingsForFile(s.env.Resolve(fileBase, file))
		byFile[file] = matched
		return matched
	}
	for _, finding := range findings {
		ruleID := finding.Str("ruleId")
		if s.cliOff[ruleID] {
			continue
		}
		matched := settingsForFinding(finding)
		if matched.ignored {
			continue
		}
		level := matched.levelFor(ruleID)
		if level == "off" {
			continue
		}
		if level != "" {
			finding.Set("level", level)
		}
		if !jsv.Truthy(finding.Get("contextualReason")) && remembered != nil {
			if verdict := remembered(finding); verdict != "" {
				finding.Set("contextualReason", verdict)
			}
		}
		hidingReason := ""
		if level != "warn" && level != "error" {
			hidingReason = DefaultHidingReason(finding)
		}
		if hidingReason == rules().UnprovenRuleReason && s.showUnprovenRules {
			hidingReason = ""
		}
		if !jsv.Truthy(finding.Get("contextualReason")) && hidingReason != "" {
			finding.Set("contextualReason", hidingReason)
		}
		if jsv.Truthy(finding.Get("contextualReason")) {
			WithdrawConfirmation(finding)
		}
		kept = append(kept, finding)
	}
	return kept
}

func truthyString(value jsv.Value) (string, bool) {
	if !jsv.Truthy(value) {
		return "", false
	}
	return JSString(value), true
}

// ExitCount is settings.exitCount: a contextual finding counts only when shownWithoutContextual allows it; "warn" never
// counts, "error" always does, and the rest count when isContract allows them. Nil functions are the defaults (every
// finding is a contract; none shows without --include-contextual).
func (s *Settings) ExitCount(findings []*jsv.Object, isContract, shownWithoutContextual func(*jsv.Object) bool) int {
	count := 0
	for _, finding := range findings {
		if jsv.Truthy(finding.Get("contextualReason")) && (shownWithoutContextual == nil || !shownWithoutContextual(finding)) {
			continue
		}
		level := finding.Get("level")
		if level == "warn" {
			continue
		}
		if level == "error" || isContract == nil || isContract(finding) {
			count++
		}
	}
	return count
}

// WarningNote is settings.warningNote.
func (s *Settings) WarningNote(findings []*jsv.Object) string {
	count := 0
	for _, finding := range findings {
		if finding.Get("level") == "warn" {
			count++
		}
	}
	if count == 0 {
		return ""
	}
	return strconv.Itoa(count) + " finding(s) are warnings and do not affect the exit code."
}
