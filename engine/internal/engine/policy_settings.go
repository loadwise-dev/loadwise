package engine

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Port of the rule filters of createSettings (lib/shared/config.ts: ruleSettings, levelFor, ruleOptions,
// isRuleEnabled), of relativeToBase (lib/shared/project-root.ts) and of performanceRuleFilter
// (lib/performance/parallel/worker-policy.ts). Node sends the layers of the loaded config chain; the three functions
// of a policy are answered here as a worker thread's rebuilt policy answers them (rebuildPolicy), so command-line
// --ignore ids reach them only through the performance scope.

// ruleSetting is RuleSetting: a level alone, or a level with options.
type ruleSetting struct {
	level   string
	options map[string]json.RawMessage
}

type settingsOverride struct {
	matches func(relativeFile string) bool
	rules   map[string]ruleSetting
}

type settingsLayer struct {
	directory string
	rules     map[string]ruleSetting
	overrides []settingsOverride
}

// performanceRuleScope is PerformanceRuleScope of worker-policy.ts.
type performanceRuleScope struct {
	RunsPerformance bool     `json:"runsPerformance"`
	Ignore          []string `json:"ignore"`
	Directory       string   `json:"directory"`
	Watch           bool     `json:"watch"`
}

// policyRecipe is the part of PolicyRecipe the engine reads.
type policyRecipe struct {
	PerformanceRules *performanceRuleScope `json:"performanceRules"`
}

type ruleSettings struct {
	// The scan's file system: the policy functions take no context, so the links relativeToBase resolves for a file
	// outside its config's folder are not among the job's recorded inputs.
	fileSystem       vfs.FS
	currentDirectory string
	// directory is the folder of the loaded config, "" without one.
	directory        string
	layers           []settingsLayer
	performanceRules *performanceRuleScope
}

var _ rule.RuleSettings = (*ruleSettings)(nil)

func parseRuleSetting(raw json.RawMessage) ruleSetting {
	var level string
	if json.Unmarshal(raw, &level) == nil {
		return ruleSetting{level: level}
	}
	var detailed struct {
		Level   string                     `json:"level"`
		Options map[string]json.RawMessage `json:"options"`
	}
	_ = json.Unmarshal(raw, &detailed)
	return ruleSetting{level: detailed.Level, options: detailed.Options}
}

func parseRuleSettings(rules map[string]json.RawMessage) map[string]ruleSetting {
	parsed := make(map[string]ruleSetting, len(rules))
	for ruleID, raw := range rules {
		parsed[ruleID] = parseRuleSetting(raw)
	}
	return parsed
}

// newRuleSettings builds the settings of a request's policy, or nil when Node sent no layers (a CLI of protocol 1),
// which leaves every rule enabled without options, as before.
func newRuleSettings(policy *protocol.Policy, fileSystem vfs.FS, currentDirectory string) rule.RuleSettings {
	if policy.RuleSettings == nil {
		return nil
	}
	settings := &ruleSettings{
		fileSystem:       fileSystem,
		currentDirectory: currentDirectory,
		directory:        policy.RuleSettings.Directory,
	}
	for _, layer := range policy.RuleSettings.Layers {
		// Node sends the folder as path.resolve spells it, with backslashes on Windows.
		parsed := settingsLayer{directory: settings.resolve(layer.Directory), rules: parseRuleSettings(layer.Rules)}
		for _, override := range layer.Overrides {
			parsed.overrides = append(parsed.overrides, settingsOverride{
				matches: system.CreateGlobMatcher(override.Files),
				rules:   parseRuleSettings(override.Rules),
			})
		}
		settings.layers = append(settings.layers, parsed)
	}
	var recipe policyRecipe
	if len(policy.Recipe) > 0 && json.Unmarshal(policy.Recipe, &recipe) == nil {
		settings.performanceRules = recipe.PerformanceRules
	}
	return settings
}

// resolve is path.resolve(parts...) with forward slashes.
func (s *ruleSettings) resolve(parts ...string) string {
	return tspath.ResolvePath(s.currentDirectory, parts...)
}

func (s *ruleSettings) exists(path string) bool {
	return s.fileSystem.DirectoryExists(path) || s.fileSystem.FileExists(path)
}

func (s *ruleSettings) realDirectory(directory string) string {
	if s.exists(directory) {
		return s.fileSystem.Realpath(directory)
	}
	return s.resolve(directory)
}

// A path that does not exist yet, such as a file an ignore rule is asked about, keeps the real
// spelling of its nearest existing ancestor so it compares with a resolved base.
func (s *ruleSettings) realExistingPrefix(target string) string {
	var missing []string
	for current := s.resolve(target); ; current = tspath.GetDirectoryPath(current) {
		if s.exists(current) {
			slices.Reverse(missing)
			return tspath.CombinePaths(s.fileSystem.Realpath(current), missing...)
		}
		if current == tspath.GetDirectoryPath(current) {
			return s.resolve(target)
		}
		missing = append(missing, tspath.GetBaseFileName(current))
	}
}

// Keep a named symlink under the base. Compare real parent directories only when the
// base and file use different spellings, such as a symlinked macOS temporary root.
func (s *ruleSettings) relativeToBase(base string, file string) string {
	relativeFile := rule.RelativePosix(base, file)
	if strings.HasPrefix(relativeFile, "..") || tspath.IsRootedDiskPath(relativeFile) {
		realFileParent := s.realExistingPrefix(tspath.GetDirectoryPath(file))
		relativeFile = rule.RelativePosix(s.realDirectory(base), tspath.CombinePaths(realFileParent, tspath.GetBaseFileName(file)))
	}
	return relativeFile
}

// levelFor is the level of the last setting that names the rule for the file: each layer's own rules, then its
// overrides whose globs match. ok is false when no setting names the rule.
func (s *ruleSettings) levelFor(ruleID string, file string) (level string, ok bool) {
	for _, layer := range s.layers {
		if setting, own := layer.rules[ruleID]; own {
			level, ok = setting.level, true
		}
		if len(layer.overrides) == 0 {
			continue
		}
		relative := s.relativeToBase(layer.directory, file)
		for _, override := range layer.overrides {
			if setting, own := override.rules[ruleID]; own && override.matches(relative) {
				level, ok = setting.level, true
			}
		}
	}
	return level, ok
}

func (s *ruleSettings) isRuleEnabled(ruleID string, fileBaseOrFilename string, file string) bool {
	level, _ := s.levelFor(ruleID, s.resolve(fileBaseOrFilename, file))
	return level != "off"
}

// IsRuleEnabled is settings.isRuleEnabled(ruleId, filename).
func (s *ruleSettings) IsRuleEnabled(ruleID string, fileName string) bool {
	return s.isRuleEnabled(ruleID, fileName, "")
}

// PerformanceRuleEnabled is the function performanceRuleFilter returns. The engine scans one-shot runs only, which
// omit ignored roots before any analyzer runs, so the watch-only ignore test has nothing to add.
func (s *ruleSettings) PerformanceRuleEnabled(ruleID string, fileName string) bool {
	scope := s.performanceRules
	if scope == nil {
		return true
	}
	return scope.RunsPerformance && !slices.Contains(scope.Ignore, ruleID) && s.isRuleEnabled(ruleID, scope.Directory, fileName)
}

// RuleOptions is settings.ruleOptions(ruleId, relativeFile); nil stands for undefined.
func (s *ruleSettings) RuleOptions(ruleID string, relativeFile string) map[string]json.RawMessage {
	var merged map[string]json.RawMessage
	merge := func(options map[string]json.RawMessage) {
		if merged == nil {
			merged = make(map[string]json.RawMessage, len(options))
		}
		for name, value := range options {
			merged[name] = value
		}
	}
	file := ""
	if s.directory != "" && relativeFile != "" {
		file = s.resolve(s.directory, relativeFile)
	}
	for _, layer := range s.layers {
		if setting, own := layer.rules[ruleID]; own && setting.options != nil {
			merge(setting.options)
		}
		if file == "" {
			continue
		}
		relative := ""
		relativeKnown := false
		for _, override := range layer.overrides {
			setting, own := override.rules[ruleID]
			if !own || setting.options == nil {
				continue
			}
			if !relativeKnown {
				relative, relativeKnown = s.relativeToBase(layer.directory, file), true
			}
			if override.matches(relative) {
				merge(setting.options)
			}
		}
	}
	return merged
}
