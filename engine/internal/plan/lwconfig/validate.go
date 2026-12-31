package lwconfig

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var topLevelKeys = []string{
	"$schema", "extends", "checkers", "ignore", "rules", "showUnprovenRules", "overrides", "performance",
	"maintainability", "rulePacks", "security", "accessibility",
}

var levels = []string{"off", "warn", "error"}
var ruleSettingKeys = []string{"level", "options"}
var overrideKeys = []string{"files", "rules"}

func didYouMean(input string, candidates []string) string {
	return system.DidYouMean(input, candidates)
}

func stringList(value any, label string, problems *[]string) bool {
	items, isArray := value.([]any)
	valid := isArray
	for _, item := range items {
		if text, isString := item.(string); !isString || text == "" {
			valid = false
		}
	}
	if !valid {
		*problems = append(*problems, label+" must be an array of non-empty strings.")
	}
	return valid
}

func isIgnorePattern(value any) bool {
	if text, isString := value.(string); isString {
		return text != ""
	}
	object, isObject := asObject(value)
	if !isObject || len(ownKeys(object)) != 1 {
		return false
	}
	include, isString := get(object, "include").(string)
	return isString && include != ""
}

func isLevel(value any) bool {
	text, isString := value.(string)
	return isString && slices.Contains(levels, text)
}

func matchesOptionType(value any, kind string) bool {
	switch kind {
	case "integer":
		number, isNumber := value.(float64)
		return isNumber && !math.IsInf(number, 0) && number == math.Trunc(number)
	case "number":
		number, isNumber := value.(float64)
		return isNumber && !math.IsInf(number, 0)
	case "string-array":
		items, isArray := value.([]any)
		for _, item := range items {
			if _, isString := item.(string); !isString {
				return false
			}
		}
		return isArray
	case "boolean":
		_, isBool := value.(bool)
		return isBool
	case "string":
		_, isString := value.(string)
		return isString
	}
	return false
}

func normalizeAllowedOptionValues(options *rule.Object, option string, allowed []string, label string, problems *[]string) {
	items, isArray := get(options, option).([]any)
	if allowed == nil || !isArray {
		return
	}
	for _, item := range items {
		if text, isString := item.(string); !isString || !slices.Contains(allowed, text) {
			*problems = append(*problems, "option \""+option+"\" for "+label+" can contain only: "+strings.Join(allowed, ", ")+".")
			return
		}
	}
	unique := []any{}
	for _, item := range items {
		if !slices.Contains(unique, item) {
			unique = append(unique, item)
		}
	}
	options.Set(option, unique)
}

func checkRuleOptions(ruleID string, value any, label string, problems *[]string) {
	options, isObject := asObject(value)
	if !isObject {
		*problems = append(*problems, label+"."+ruleID+".options must be an object.")
		return
	}
	schema, hasSchema := registry().RuleOptionSchemas[ruleID]
	keys := ownKeys(options)
	if !hasSchema {
		if len(keys) == 0 {
			*problems = append(*problems, "rule \""+ruleID+"\" in "+label+" does not accept options.")
			return
		}
		for _, option := range keys {
			*problems = append(*problems, "unknown option \""+option+"\" for rule \""+ruleID+"\" in "+label+".")
		}
		return
	}
	for _, option := range keys {
		value := get(options, option)
		spec, known := schema[option]
		if !known {
			*problems = append(*problems, "unknown option \""+option+"\" for rule \""+ruleID+"\" in "+label+"."+
				didYouMean(option, registry().RuleOptionOrder[ruleID]))
			continue
		}
		if !matchesOptionType(value, spec.Type) {
			expected := "a " + spec.Type
			if spec.Type == "string-array" {
				expected = "an array of strings"
			}
			*problems = append(*problems, "option \""+option+"\" for rule \""+ruleID+"\" in "+label+" must be "+expected+".")
			continue
		}
		if number, isNumber := value.(float64); isNumber {
			if spec.Min != nil && number < *spec.Min {
				*problems = append(*problems, "option \""+option+"\" for rule \""+ruleID+"\" in "+label+" must be >= "+jsNumber(*spec.Min)+".")
			}
			if spec.Max != nil && number > *spec.Max {
				*problems = append(*problems, "option \""+option+"\" for rule \""+ruleID+"\" in "+label+" must be <= "+jsNumber(*spec.Max)+".")
			}
		}
		normalizeAllowedOptionValues(options, option, spec.Values, "rule \""+ruleID+"\" in "+label, problems)
	}
}

func checkRuleLevels(value any, label string, known *knownRuleSet, problems *[]string) {
	rules, isObject := asObject(value)
	if !isObject {
		*problems = append(*problems, label+" must be an object of rule ids.")
		return
	}
	for _, ruleID := range ownKeys(rules) {
		setting := get(rules, ruleID)
		if !known.has[ruleID] {
			*problems = append(*problems, "unknown rule id \""+ruleID+"\" in "+label+"."+didYouMean(ruleID, known.order))
		}
		settingObject, isRecord := asObject(setting)
		level := setting
		if isRecord {
			level = get(settingObject, "level")
		}
		if !isLevel(level) {
			*problems = append(*problems, label+"."+ruleID+" needs a level of "+strings.Join(levels, ", ")+".")
		}
		if !isRecord {
			continue
		}
		for _, option := range ownKeys(settingObject) {
			if !slices.Contains(ruleSettingKeys, option) {
				*problems = append(*problems, "unknown option \""+option+"\" for rule \""+ruleID+"\" in "+label+"."+
					didYouMean(option, ruleSettingKeys))
			}
		}
		if hasOwn(settingObject, "options") {
			checkRuleOptions(ruleID, get(settingObject, "options"), label, problems)
		}
	}
}

func checkOverrides(value any, known *knownRuleSet, problems *[]string) {
	overrides, isArray := value.([]any)
	if !isArray {
		*problems = append(*problems, "overrides must be an array.")
		return
	}
	for index, item := range overrides {
		label := "overrides[" + strconv.Itoa(index) + "]"
		override, isObject := asObject(item)
		if !isObject {
			*problems = append(*problems, label+" must be an object.")
			continue
		}
		for _, key := range ownKeys(override) {
			if !slices.Contains(overrideKeys, key) {
				*problems = append(*problems, "unknown key \""+key+"\" in "+label+". Allowed keys: "+strings.Join(overrideKeys, ", ")+".")
			}
		}
		if files, isList := get(override, "files").([]any); !isList || len(files) == 0 {
			*problems = append(*problems, label+".files must be a non-empty array.")
		} else {
			stringList(files, label+".files", problems)
		}
		checkRuleLevels(get(override, "rules"), label+".rules", known, problems)
	}
}

var moduleSpecifier = regexp.MustCompile(`^[\w@./:#-]+$`)
var exportName = regexp.MustCompile(`^[A-Za-z_$][\w$]*$`)
var trustedBindingKeys = []string{"module", "export", "use"}
var trustedBindingUses = []string{"auth-route-middleware", "redirect-target-predicate"}
var securityKeys = []string{"trustedBindings", "models"}

func validateSecurityPolicy(value any, problems *[]string) {
	security, isObject := asObject(value)
	if !isObject {
		*problems = append(*problems, "security must be an object.")
		return
	}
	for _, key := range ownKeys(security) {
		if !slices.Contains(securityKeys, key) {
			*problems = append(*problems, "unknown key \""+key+"\" in security.")
		}
	}
	if hasOwn(security, "models") {
		authcryptoplaintext.ValidateSecurityModels(get(security, "models"), problems)
	}
	if !hasOwn(security, "trustedBindings") {
		return
	}
	bindings, isArray := get(security, "trustedBindings").([]any)
	if !isArray {
		*problems = append(*problems, "security.trustedBindings must be an array.")
		return
	}
	seen := map[string]bool{}
	for index, item := range bindings {
		label := "security.trustedBindings[" + strconv.Itoa(index) + "]"
		binding, isObject := asObject(item)
		if !isObject || !hasOnlyKeys(binding, trustedBindingKeys) {
			*problems = append(*problems, label+" must be an object with module, export and use.")
			continue
		}
		module, exported, use := get(binding, "module"), get(binding, "export"), get(binding, "use")
		if text, isString := module.(string); !isString || !moduleSpecifier.MatchString(text) {
			*problems = append(*problems, label+".module must be an exact module specifier.")
		}
		if text, isString := exported.(string); !isString || !exportName.MatchString(text) {
			*problems = append(*problems, label+".export must be an exact export name.")
		}
		if text, isString := use.(string); !isString || !slices.Contains(trustedBindingUses, text) {
			*problems = append(*problems, label+".use must be one of "+strings.Join(trustedBindingUses, ", ")+".")
		}
		identity, _ := json.Marshal([]any{module, exported, use})
		if seen[string(identity)] {
			*problems = append(*problems, label+" is a duplicate binding.")
		}
		seen[string(identity)] = true
	}
}

func hasOnlyKeys(object *rule.Object, allowed []string) bool {
	for _, key := range ownKeys(object) {
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

func validateConfiguredCheckers(config *rule.Object, problems *[]string) {
	if !hasOwn(config, "checkers") {
		return
	}
	checkers := get(config, "checkers")
	names, _ := checkers.([]any)
	if stringList(checkers, "checkers", problems) && len(names) == 0 {
		*problems = append(*problems, "checkers needs at least one name.")
	}
	for _, name := range names {
		if text, isString := name.(string); !isString || !slices.Contains(CheckerNames, text) {
			*problems = append(*problems, "unknown checker \""+jsString(name)+"\"; use "+strings.Join(CheckerNames, ", ")+".")
		}
	}
}

func validateConfig(config *rule.Object, filename string, known *knownRuleSet) error {
	problems := []string{}
	for _, key := range ownKeys(config) {
		if !slices.Contains(topLevelKeys, key) {
			problems = append(problems, "unknown key \""+key+"\". Allowed keys: "+strings.Join(topLevelKeys, ", ")+"."+
				didYouMean(key, topLevelKeys))
		}
	}
	if hasOwn(config, "$schema") {
		if _, isString := get(config, "$schema").(string); !isString {
			problems = append(problems, "$schema must be a string.")
		}
	}
	validateConfiguredCheckers(config, &problems)
	if hasOwn(config, "ignore") {
		patterns, isArray := get(config, "ignore").([]any)
		valid := isArray
		for _, pattern := range patterns {
			valid = valid && isIgnorePattern(pattern)
		}
		if !valid {
			problems = append(problems, "ignore must be an array of non-empty strings or objects with one non-empty include glob.")
		}
	}
	if hasOwn(config, "rules") {
		checkRuleLevels(get(config, "rules"), "rules", known, &problems)
	}
	if hasOwn(config, "showUnprovenRules") {
		if _, isBool := get(config, "showUnprovenRules").(bool); !isBool {
			problems = append(problems, "showUnprovenRules must be true or false.")
		}
	}
	if hasOwn(config, "overrides") {
		checkOverrides(get(config, "overrides"), known, &problems)
	}
	for _, section := range []string{"performance", "maintainability"} {
		if hasOwn(config, section) {
			if _, isObject := asObject(get(config, section)); !isObject {
				problems = append(problems, section+" must be an object.")
			}
		}
	}
	if hasOwn(config, "security") {
		validateSecurityPolicy(get(config, "security"), &problems)
	}
	if hasOwn(config, "accessibility") {
		a11ycore.ValidateAccessibilityPolicy(get(config, "accessibility"), &problems)
	}
	if len(problems) == 0 {
		return nil
	}
	lines := make([]string, len(problems))
	for index, problem := range problems {
		lines[index] = "  - " + problem
	}
	return newError("Invalid " + filename + ":\n" + strings.Join(lines, "\n"))
}
