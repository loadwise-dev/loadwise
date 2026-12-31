package lwconfig

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/orm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// DeclarativeImportRule is a rule-pack rule of lib/shared/declarative-rule-packs.ts.
type DeclarativeImportRule struct {
	RuleID  string `json:"ruleId"`
	Module  string `json:"module"`
	Message string `json:"message"`
	Level   string `json:"level"`
}

var packedFilename = regexp.MustCompile(`\.loadwise-rules\.json$`)
var ruleSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

const maxPackBytes = 1024 * 1024

// jsTrim is String.prototype.trim.
func jsTrim(text string) string {
	return strings.TrimFunc(text, func(character rune) bool {
		return (unicode.IsSpace(character) && character != '\u0085') || character == '\uFEFF'
	})
}

func utf16Length(text string) int { return len(utf16.Encode([]rune(text))) }

func loadRulePacks(directory string, paths []string, builtIn map[string]bool) ([]DeclarativeImportRule, error) {
	rules := []DeclarativeImportRule{}
	seen := map[string]bool{}
	for _, requested := range paths {
		candidate := resolvePath(directory, requested)
		if filepath.IsAbs(requested) || strings.HasPrefix(requested, `\`) || strings.HasPrefix(requested, "/") ||
			!system.IsPathInside(directory, candidate) {
			return nil, newError("Rule pack paths must be relative and stay within the config directory: " + requested)
		}
		if !packedFilename.MatchString(requested) {
			return nil, newError("Expected a .loadwise-rules.json file: " + requested)
		}
		real, err := jsRealpath(candidate)
		if err != nil {
			return nil, newError("Cannot find rule pack " + candidate)
		}
		if !system.IsPathInside(realpath(directory), real) {
			return nil, newError("Rule pack paths must stay within the config directory: " + requested)
		}
		info, err := inspectPolicy(real)
		invalid := newError("Rule pack must be a regular JSON file of at most 1 MiB: " + requested)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxPackBytes {
			return nil, invalid
		}
		contents, reading, err := readPolicy(real, info, maxPackBytes)
		switch {
		case err != nil:
			return nil, newError(err.Error())
		case reading == policyChanged:
			return nil, newError("Rule pack changed while opening: " + requested)
		case reading == policyTooLarge:
			return nil, invalid
		}
		if err := addPackRules(string(contents), real, &rules, seen, builtIn); err != nil {
			return nil, err
		}
	}
	return rules, nil
}

func validSlug(value any) bool {
	text, isString := value.(string)
	return isString && utf16Length(text) <= 64 && ruleSlug.MatchString(text)
}

func cleanText(value any) bool {
	text, isString := value.(string)
	return isString && utf16Length(text) <= 500 && jsTrim(text) != "" && !strings.ContainsAny(text, "\r\n")
}

func addPackRules(source, filename string, rules *[]DeclarativeImportRule, seen, builtIn map[string]bool) error {
	text := strings.TrimPrefix(source, "\uFEFF")
	parsed, err := parseJSON(text)
	if err == nil {
		err = orm.RejectDuplicateKeys(text, "rule pack key")
	}
	if err != nil {
		return newError("Invalid JSON rule pack " + filename)
	}
	pack, isObject := asObject(ordered(parsed))
	packRules, isArray := []any(nil), false
	valid := isObject
	if isObject {
		packRules, isArray = get(pack, "rules").([]any)
		version, _ := get(pack, "version").(float64)
		valid = hasOwn(pack, "version") && version == 1 && validSlug(get(pack, "namespace")) && isArray && len(packRules) > 0
		for _, key := range ownKeys(pack) {
			valid = valid && slices.Contains([]string{"version", "namespace", "rules"}, key)
		}
	}
	if !valid {
		return newError(filename + " needs a version 1 rule pack with a namespace and at least one rule.")
	}
	namespace, _ := get(pack, "namespace").(string)
	for index, value := range packRules {
		label := filename + " rules[" + strconv.Itoa(index) + "]"
		packRule, err := validateImportRule(value, namespace, label)
		if err != nil {
			return err
		}
		if builtIn[packRule.RuleID] || seen[packRule.RuleID] {
			return newError(filename + ": duplicate rule ID " + packRule.RuleID)
		}
		seen[packRule.RuleID] = true
		*rules = append(*rules, packRule)
	}
	return nil
}

func validateImportRule(value any, namespace, label string) (DeclarativeImportRule, error) {
	object, isObject := asObject(value)
	if !isObject || !validSlug(get(object, "id")) {
		return DeclarativeImportRule{}, newError(label + " needs a lower-case hyphenated rule ID.")
	}
	if kind, _ := get(object, "kind").(string); kind != "forbid-static-import" {
		return DeclarativeImportRule{}, newError(label + " has an unsupported rule kind.")
	}
	for _, key := range ownKeys(object) {
		if !slices.Contains([]string{"id", "kind", "module", "message", "level"}, key) {
			return DeclarativeImportRule{}, newError(label + " contains unsupported rule fields.")
		}
	}
	module, _ := get(object, "module").(string)
	if !cleanText(get(object, "module")) || module != jsTrim(module) || !cleanText(get(object, "message")) {
		return DeclarativeImportRule{}, newError(label + " needs a literal module specifier and a single-line message.")
	}
	level := any("warn")
	if levelValue, present := object.Get("level"); present && levelValue != nil {
		level = levelValue
	}
	if level != "warn" && level != "error" {
		return DeclarativeImportRule{}, newError(label + " level must be \"warn\" or \"error\".")
	}
	id, _ := get(object, "id").(string)
	message, _ := get(object, "message").(string)
	return DeclarativeImportRule{RuleID: "project-" + namespace + "--" + id, Module: module, Message: message, Level: level.(string)}, nil
}
