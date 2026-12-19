// Port of lib/shared/config-rule-validation.ts.
package sharedcoreunit

import (
	"math"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// Validation of the rules, overrides and per-rule options sections of loadwise.config.json.

var overrideKeys = []string{"files", "rules"}
var ruleSettingKeys = []string{"level", "options"}
var levels = []string{"off", "warn", "error"}

type ruleOptionType string

const (
	ruleOptionInteger     ruleOptionType = "integer"
	ruleOptionNumber      ruleOptionType = "number"
	ruleOptionBoolean     ruleOptionType = "boolean"
	ruleOptionString      ruleOptionType = "string"
	ruleOptionStringArray ruleOptionType = "string-array"
)

// ruleOptionSpec is RuleOptionSpec; min and max are nil when undefined. name is the key of the schema's record.
type ruleOptionSpec struct {
	name   string
	kind   ruleOptionType
	min    *float64
	max    *float64
	values []string
}

// ruleOptionsSchema is RuleOptionsSchema as a list: the record's insertion order feeds the did-you-mean candidates.
type ruleOptionsSchema []ruleOptionSpec

type ruleOptionSchemaEntry struct {
	ruleID string
	schema ruleOptionsSchema
}

func bound(value float64) *float64 {
	return &value
}

func integerOption(name string, min float64, max ...float64) ruleOptionSpec {
	spec := ruleOptionSpec{name: name, kind: ruleOptionInteger, min: bound(min)}
	if len(max) > 0 {
		spec.max = bound(max[0])
	}
	return spec
}

// strayConsoleMethods of reporting/stray-console-methods.ts, which stays in Node.
var strayConsoleMethods = []string{"log", "info", "debug", "warn", "error", "trace", "dir", "table"}

// ruleOptionSchemas is read-only after start-up.
var ruleOptionSchemas = []ruleOptionSchemaEntry{
	{"stray-console", ruleOptionsSchema{{name: "allowedMethods", kind: ruleOptionStringArray, values: strayConsoleMethods}}},
	{"deep-control-flow", ruleOptionsSchema{integerOption("maxDepth", 1)}},
	{"high-branch-complexity", ruleOptionsSchema{integerOption("maxComplexity", 1)}},
	{"duplicate-implementation", ruleOptionsSchema{integerOption("minNodes", 1, 8192)}},
	{"long-parameter-list", ruleOptionsSchema{integerOption("maxParams", 1)}},
	{"large-module", ruleOptionsSchema{integerOption("maxLines", 1)}},
	{"large-class", ruleOptionsSchema{integerOption("maxMethods", 1), integerOption("maxLines", 1)}},
	{"bcrypt-low-cost", ruleOptionsSchema{integerOption("minCost", 1, 31)}},
	{"orm-deep-offset", ruleOptionsSchema{integerOption("maxOffset", 1)}},
	{"upload-without-size-limit", ruleOptionsSchema{integerOption("maxBytes", 1)}},
	{"pool-without-connection-timeout", ruleOptionsSchema{integerOption("connectionTimeoutMillis", 1, math.Pow(2, 31)-1)}},
	{"llm-call-without-max-tokens", ruleOptionsSchema{integerOption("maxOutputTokens", 1, 9007199254740991)}},
	{"weak-password-hash", ruleOptionsSchema{
		integerOption("minArgon2MemoryCost", 8, math.Pow(2, 32)-1),
		integerOption("minPbkdf2Iterations", 1, math.Pow(2, 32)-1),
		integerOption("minScryptCost", 2, math.Pow(2, 32)-1),
	}},
}

func (schema ruleOptionsSchema) keys() []string {
	keys := make([]string, len(schema))
	for index, spec := range schema {
		keys[index] = spec.name
	}
	return keys
}

// lookup is `Object.hasOwn(schema, option) ? schema[option] : undefined`.
func (schema ruleOptionsSchema) lookup(option string) *ruleOptionSpec {
	for index := range schema {
		if schema[index].name == option {
			return &schema[index]
		}
	}
	return nil
}

// schemaOf is `Object.hasOwn(ruleOptionSchemas, ruleId) ? ruleOptionSchemas[ruleId] : undefined`.
func schemaOf(ruleID string) ruleOptionsSchema {
	for _, entry := range ruleOptionSchemas {
		if entry.ruleID == ruleID {
			return entry.schema
		}
	}
	return nil
}

func stringList(value any, label string, problems *[]string) bool {
	entries, isArray := value.([]any)
	if isArray {
		for _, entry := range entries {
			text, isString := entry.(string)
			if !isString || text == "" {
				isArray = false
				break
			}
		}
	}
	if !isArray {
		*problems = append(*problems, label+" must be an array of non-empty strings.")
		return false
	}
	return true
}

func isIgnorePattern(value any) bool {
	if text, isString := value.(string); isString {
		return len(text) > 0
	}
	if !isRecord(value) {
		return false
	}
	object := asRecord(value)
	include, isString := property(object, "include").(string)
	return len(ownKeys(object)) == 1 && isString && len(include) > 0
}

func isLevel(value any) bool {
	text, isString := value.(string)
	return isString && containsString(levels, text)
}

func matchesOptionType(value any, kind ruleOptionType) bool {
	switch kind {
	case ruleOptionInteger:
		return isNumberInteger(value)
	case ruleOptionNumber:
		number, isNumber := value.(float64)
		return isNumber && !math.IsInf(number, 0) && !math.IsNaN(number)
	case ruleOptionStringArray:
		items, isArray := value.([]any)
		if !isArray {
			return false
		}
		for _, item := range items {
			if _, isString := item.(string); !isString {
				return false
			}
		}
		return true
	case ruleOptionBoolean:
		_, isBoolean := value.(bool)
		return isBoolean
	}
	_, isString := value.(string)
	return isString
}

func normalizeAllowedOptionValues(options *rule.Object, option string, allowed []string, label string, problems *[]string) {
	value, isArray := property(options, option).([]any)
	if allowed == nil || !isArray {
		return
	}
	for _, item := range value {
		text, isString := item.(string)
		if !isString || !containsString(allowed, text) {
			*problems = append(*problems, "option \""+option+"\" for "+label+" can contain only: "+strings.Join(allowed, ", ")+".")
			return
		}
	}
	unique := []any{}
	seen := jskit.NewSet[string]()
	for _, item := range value {
		text := item.(string)
		if !seen.Has(text) {
			seen.Add(text)
			unique = append(unique, text)
		}
	}
	options.Set(option, unique)
}

func checkRuleOptions(ruleID string, options any, label string, problems *[]string) {
	if !isRecord(options) {
		*problems = append(*problems, label+"."+ruleID+".options must be an object.")
		return
	}
	record := asRecord(options)
	schema := schemaOf(ruleID)
	if schema == nil {
		keys := ownKeys(record)
		if len(keys) == 0 {
			*problems = append(*problems, "rule \""+ruleID+"\" in "+label+" does not accept options.")
			return
		}
		for _, option := range keys {
			*problems = append(*problems, "unknown option \""+option+"\" for rule \""+ruleID+"\" in "+label+".")
		}
		return
	}
	for _, option := range ownKeys(record) {
		value := property(record, option)
		spec := schema.lookup(option)
		if spec == nil {
			*problems = append(*problems, "unknown option \""+option+"\" for rule \""+ruleID+"\" in "+label+"."+system.DidYouMean(option, schema.keys()))
			continue
		}
		if !matchesOptionType(value, spec.kind) {
			expected := "a " + string(spec.kind)
			if spec.kind == ruleOptionStringArray {
				expected = "an array of strings"
			}
			*problems = append(*problems, "option \""+option+"\" for rule \""+ruleID+"\" in "+label+" must be "+expected+".")
			continue
		}
		if number, isNumber := value.(float64); isNumber {
			if spec.min != nil && number < *spec.min {
				*problems = append(*problems, "option \""+option+"\" for rule \""+ruleID+"\" in "+label+" must be >= "+jskit.NumberToString(*spec.min)+".")
			}
			if spec.max != nil && number > *spec.max {
				*problems = append(*problems, "option \""+option+"\" for rule \""+ruleID+"\" in "+label+" must be <= "+jskit.NumberToString(*spec.max)+".")
			}
		}
		normalizeAllowedOptionValues(record, option, spec.values, "rule \""+ruleID+"\" in "+label, problems)
	}
}

func checkRuleLevels(rules any, label string, knownRules *jskit.Set[string], problems *[]string) {
	if !isRecord(rules) {
		*problems = append(*problems, label+" must be an object of rule ids.")
		return
	}
	ruleObject := asRecord(rules)
	for _, ruleID := range ownKeys(ruleObject) {
		setting := property(ruleObject, ruleID)
		if !knownRules.Has(ruleID) {
			*problems = append(*problems, "unknown rule id \""+ruleID+"\" in "+label+"."+system.DidYouMean(ruleID, knownRules.Values()))
		}
		level := setting
		if isRecord(setting) {
			level = property(asRecord(setting), "level")
		}
		if !isLevel(level) {
			*problems = append(*problems, label+"."+ruleID+" needs a level of "+strings.Join(levels, ", ")+".")
		}
		if !isRecord(setting) {
			continue
		}
		settingObject := asRecord(setting)
		for _, option := range ownKeys(settingObject) {
			if containsString(ruleSettingKeys, option) {
				continue
			}
			*problems = append(*problems, "unknown option \""+option+"\" for rule \""+ruleID+"\" in "+label+"."+system.DidYouMean(option, ruleSettingKeys))
		}
		if hasOwn(settingObject, "options") {
			checkRuleOptions(ruleID, property(settingObject, "options"), label, problems)
		}
	}
}

func checkOverrides(overrides any, knownRules *jskit.Set[string], problems *[]string) {
	entries, isArray := overrides.([]any)
	if !isArray {
		*problems = append(*problems, "overrides must be an array.")
		return
	}
	for index, override := range entries {
		label := "overrides[" + strconv.Itoa(index) + "]"
		if !isRecord(override) {
			*problems = append(*problems, label+" must be an object.")
			continue
		}
		overrideObject := asRecord(override)
		for _, key := range ownKeys(overrideObject) {
			if containsString(overrideKeys, key) {
				continue
			}
			*problems = append(*problems, "unknown key \""+key+"\" in "+label+". Allowed keys: "+strings.Join(overrideKeys, ", ")+".")
		}
		files, filesIsArray := property(overrideObject, "files").([]any)
		if !filesIsArray || len(files) == 0 {
			*problems = append(*problems, label+".files must be a non-empty array.")
		} else {
			stringList(files, label+".files", problems)
		}
		checkRuleLevels(property(overrideObject, "rules"), label+".rules", knownRules, problems)
	}
}
