package engine

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// A golden's policy can carry functions (ruleOptions, isRuleEnabled, performanceRuleEnabled). The exporter records the
// calls the test's analysis made as `{"$function": name, "calls": [{"args": [...], "result": ...}]}`; the replay
// answers each call from that list, so a rule sees the settings the JavaScript test gave it.

// settingsFunctions are the policy functions rule.Policy answers: createSettings of lib/shared/config.ts.
var settingsFunctions = map[string]bool{"ruleOptions": true, "isRuleEnabled": true, "performanceRuleEnabled": true}

type recordedCall struct {
	Args              []json.RawMessage `json:"args"`
	Result            json.RawMessage   `json:"result"`
	ReturnedUndefined bool              `json:"returnedUndefined"`
}

type recordedFunction struct {
	Name  string         `json:"$function"`
	Calls []recordedCall `json:"calls"`
}

// replayedSettings is rule.RuleSettings over the recorded calls.
type replayedSettings struct {
	layout    *fixtureLayout
	functions map[string][]recordedCall
}

// replayedPolicy builds the scan policy of a golden: its data, its function keys, and the settings that answer them.
func replayedPolicy(layout *fixtureLayout, policy map[string]json.RawMessage) (*rule.Policy, error) {
	replayed := &rule.Policy{Data: map[string]json.RawMessage{}}
	settings := &replayedSettings{layout: layout, functions: map[string][]recordedCall{}}
	for key, value := range policy {
		if !bytes.Contains(value, []byte(`"$function"`)) {
			if key == "projectDirectory" {
				value = layout.resolvedProjectDirectory(value)
			}
			replayed.Data[key] = value
			continue
		}
		var function recordedFunction
		if err := json.Unmarshal(value, &function); err != nil || function.Name == "" {
			// A function nested in a value (a map or list holding one) cannot be told apart from data.
			return nil, unsupported("the policy value %s carries a function the replay cannot read", key)
		}
		if !settingsFunctions[key] {
			return nil, unsupported("the policy function %s is not one the engine's rules read", key)
		}
		if replayed.Functions == nil {
			replayed.Functions = map[string]bool{}
		}
		replayed.Functions[key] = true
		settings.functions[key] = function.Calls
	}
	if replayed.Functions != nil {
		replayed.Settings = settings
	}
	return replayed, nil
}

// resolvedProjectDirectory is a relative projectDirectory resolved like path.resolve in the JavaScript test, whose
// working directory was the checkout: a golden recorded without its cwd names the root by its path below it.
func (layout *fixtureLayout) resolvedProjectDirectory(value json.RawMessage) json.RawMessage {
	var directory string
	if json.Unmarshal(value, &directory) != nil || directory == "" || tspath.IsRootedDiskPath(directory) {
		return value
	}
	directory = tspath.RemoveTrailingDirectorySeparator(tspath.NormalizeSlashes(directory))
	resolved := layout.mapOriginal(tspath.GetNormalizedAbsolutePath(directory, layout.cwd))
	if strings.HasSuffix(strings.ToLower(layout.original), "/"+strings.ToLower(directory)) {
		resolved = layout.root
	}
	encoded, err := json.Marshal(resolved)
	if err != nil {
		return value
	}
	return encoded
}

// find is the recorded call for a rule and file. A call the test never made (the engine may ask for a rule the
// JavaScript analysis skipped first) is answered like the rule's other observed calls, else not at all.
func (settings *replayedSettings) find(function string, ruleID string, fileName string) *recordedCall {
	calls := settings.functions[function]
	var sameRule *recordedCall
	for index := range calls {
		call := &calls[index]
		if len(call.Args) < 2 || recordedString(call.Args[0]) != ruleID {
			continue
		}
		if settings.sameFile(recordedString(call.Args[1]), fileName) {
			return call
		}
		if sameRule == nil {
			sameRule = call
		}
	}
	return sameRule
}

func recordedString(raw json.RawMessage) string {
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

// sameFile compares a recorded file argument with the one the engine passes, either relative to the root or absolute
// below the golden's original root.
func (settings *replayedSettings) sameFile(recorded string, actual string) bool {
	normalize := func(name string) string {
		return strings.ToLower(settings.layout.mapOriginal(tspath.NormalizeSlashes(name)))
	}
	if normalize(recorded) == normalize(actual) {
		return true
	}
	return strings.EqualFold(settings.layout.absolute(tspath.NormalizeSlashes(recorded)), settings.layout.absolute(tspath.NormalizeSlashes(actual)))
}

func (settings *replayedSettings) RuleOptions(ruleID string, relativeFile string) map[string]json.RawMessage {
	call := settings.find("ruleOptions", ruleID, relativeFile)
	if call == nil || call.ReturnedUndefined || len(call.Result) == 0 {
		return nil
	}
	var options map[string]json.RawMessage
	if json.Unmarshal(call.Result, &options) != nil {
		return nil
	}
	return options
}

// enabled is `function?.(ruleId, fileName) !== false`.
func (settings *replayedSettings) enabled(function string, ruleID string, fileName string) bool {
	call := settings.find(function, ruleID, fileName)
	return call == nil || string(call.Result) != "false"
}

func (settings *replayedSettings) IsRuleEnabled(ruleID string, fileName string) bool {
	return settings.enabled("isRuleEnabled", ruleID, fileName)
}

func (settings *replayedSettings) PerformanceRuleEnabled(ruleID string, fileName string) bool {
	return settings.enabled("performanceRuleEnabled", ruleID, fileName)
}
