// Port of lib/shared/project-models.ts.
//
// `security.models` in loadwise.config.json: the functions a project declares as sanitizers,
// validators, rate limiters, CSRF protections or authentication checks, modelled on CodeQL's
// Models-as-Data barriers. A declaration can only move an existing finding to the contextual list;
// it never creates one. This file holds the shape and its validation; lib/security/project-models.ts
// resolves the declarations against a program.
package authcryptoplaintext

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// ModelGroup is `(typeof modelGroups)[number]`.
type ModelGroup string

const (
	ModelGroupSanitizers      ModelGroup = "sanitizers"
	ModelGroupValidators      ModelGroup = "validators"
	ModelGroupRateLimiters    ModelGroup = "rateLimiters"
	ModelGroupCsrfProtections ModelGroup = "csrfProtections"
	ModelGroupAuthChecks      ModelGroup = "authChecks"
)

// A function, or a method of an exported class, interface or object, named by where it lives (hoisted to model).
type ModelTarget = model.SinkModelTarget

// A function whose return value is safe for the listed sink kinds (hoisted to model).
type SanitizerModel = model.SanitizerModel

// What a validator does with a safe value: returns true, returns false, or returns instead of throwing (hoisted).
type ValidatorResult = model.ValidatorResult

// A function that tells whether one argument is safe for the listed sink kinds (hoisted to model).
type ValidatorModel = model.ValidatorModel

type SecurityModels = model.SecurityModels

// Keyed by every SinkKind so a kind added to the taint engine fails to compile until it is listed.
var sinkKindNames = []model.SinkKind{
	model.SinkKindSQL,
	model.SinkKindNosql,
	model.SinkKindLdap,
	model.SinkKindShell,
	model.SinkKindExecutable,
	model.SinkKindSecretComparison,
	model.SinkKindCode,
	model.SinkKindRegex,
	model.SinkKindRegexSubject,
	model.SinkKindURL,
	model.SinkKindRedirect,
	model.SinkKindPath,
	model.SinkKindXpath,
	model.SinkKindArchivePath,
	model.SinkKindHTML,
	model.SinkKindHeader,
	model.SinkKindProtoKey,
	model.SinkKindMassAssignment,
	model.SinkKindTemplate,
	model.SinkKindTrustBoundary,
}

// ModelGroups is modelGroups: a function because Go has no constant slice.
func ModelGroups() []ModelGroup {
	return []ModelGroup{ModelGroupSanitizers, ModelGroupValidators, ModelGroupRateLimiters, ModelGroupCsrfProtections, ModelGroupAuthChecks}
}

// ModelSinkKinds is modelSinkKinds (Object.keys(sinkKindNames)).
func ModelSinkKinds() []string {
	kinds := make([]string, len(sinkKindNames))
	for index, kind := range sinkKindNames {
		kinds[index] = string(kind)
	}
	return kinds
}

func modelGroupNames() []string {
	groups := ModelGroups()
	names := make([]string, len(groups))
	for index, group := range groups {
		names[index] = string(group)
	}
	return names
}

// `~` and `$` start the path aliases bundlers commonly define (`~/utils`, `$lib/server`).
var modulePattern = jsre.MustCompile(`^[\w@~$./:#-]+$`, "")
var namePattern = jsre.MustCompile(`^[A-Za-z_$][\w$]*$`, "")
var driveLetterPath = jsre.MustCompile(`^[A-Za-z]:`, "")
var targetKeys = []string{"module", "export", "method"}

func keysByGroup(group ModelGroup) []string {
	switch group {
	case ModelGroupSanitizers:
		return append(slices.Clone(targetKeys), "kinds")
	case ModelGroupValidators:
		return append(slices.Clone(targetKeys), "kinds", "argument", "safeWhen")
	}
	return targetKeys
}

func groupHasKinds(group ModelGroup) bool {
	return group == ModelGroupSanitizers || group == ModelGroupValidators
}

func IsProjectPath(module string) bool {
	return strings.HasPrefix(module, "./")
}

// The decoded config is what `JSON.parse` returns: *rule.Object (keys in source order), []any, string, float64, bool
// and nil.

func asRecord(value any) (*rule.Object, bool) {
	object, isObject := value.(*rule.Object)
	return object, isObject && object != nil
}

// isArrayIndex is whether a key is a canonical array index, which JavaScript lists before the other keys.
func isArrayIndex(key string) bool {
	if key == "" || len(key) > 10 || (len(key) > 1 && key[0] == '0') {
		return false
	}
	number, err := strconv.ParseUint(key, 10, 64)
	return err == nil && number < 4294967295
}

// ownKeys is Object.keys: array indices ascending, then the other keys in insertion order.
func ownKeys(object *rule.Object) []string {
	indices := []string{}
	others := []string{}
	for _, key := range object.Keys() {
		if isArrayIndex(key) {
			indices = append(indices, key)
		} else {
			others = append(others, key)
		}
	}
	sort.SliceStable(indices, func(left int, right int) bool {
		leftNumber, _ := strconv.ParseUint(indices[left], 10, 64)
		rightNumber, _ := strconv.ParseUint(indices[right], 10, 64)
		return leftNumber < rightNumber
	})
	return append(indices, others...)
}

// hasOwn is Object.hasOwn(object, key): a key whose value is null counts.
func hasOwn(object *rule.Object, key string) bool {
	_, exists := object.Get(key)
	return exists
}

// property is `object[key]`: nil stands for both undefined and null.
func property(object *rule.Object, key string) any {
	value, _ := object.Get(key)
	return value
}

// A path must stay inside the project: an absolute path or a `..` segment names a file the scan
// cannot tie to this configuration.
func checkModule(module any, label string, problems *[]string) {
	text, isString := module.(string)
	if !isString || !modulePattern.Test(text) {
		*problems = append(*problems, label+`.module must be a module specifier or a path starting with "./".`)
		return
	}
	escapesProject := slices.Contains(strings.Split(text, "/"), "..") || strings.HasPrefix(text, "/") || driveLetterPath.Test(text)
	if escapesProject {
		*problems = append(*problems, label+`.module "`+text+`" must be a module specifier as imports write it, or a path inside the project starting with "./".`)
	}
}

// distinctCount is `new Set(values).size`: scalars compare by value (SameValueZero), objects and arrays by identity.
func distinctCount(values []any) int {
	seen := map[string]bool{}
	for index, value := range values {
		switch typed := value.(type) {
		case string:
			seen["s:"+typed] = true
		case float64:
			seen["n:"+jskit.NumberToString(typed)] = true
		case bool:
			seen["b:"+strconv.FormatBool(typed)] = true
		case nil:
			seen["null"] = true
		default:
			seen["o:"+strconv.Itoa(index)] = true
		}
	}
	return len(seen)
}

func checkKinds(kinds any, label string, problems *[]string) {
	sinkKinds := ModelSinkKinds()
	list, isArray := kinds.([]any)
	if !isArray || len(list) == 0 {
		*problems = append(*problems, label+".kinds must be a non-empty array of sink kinds: "+strings.Join(sinkKinds, ", ")+".")
		return
	}
	for _, kind := range list {
		text, isString := kind.(string)
		if isString && slices.Contains(sinkKinds, text) {
			continue
		}
		suggestion := ""
		if isString {
			suggestion = system.DidYouMean(text, sinkKinds)
		}
		*problems = append(*problems, label+".kinds has unknown sink kind "+jskit.JSONStringify(kind)+"; use "+strings.Join(sinkKinds, ", ")+"."+suggestion)
	}
	if distinctCount(list) != len(list) {
		*problems = append(*problems, label+".kinds lists a sink kind twice.")
	}
}

// checkEntry: identity is "" with ok false where the TypeScript returns undefined.
func checkEntry(entry any, group ModelGroup, label string, problems *[]string) (identity string, ok bool) {
	allowed := keysByGroup(group)
	record, isRecord := asRecord(entry)
	if !isRecord {
		*problems = append(*problems, label+" must be an object with "+strings.Join(allowed, ", ")+".")
		return "", false
	}
	for _, key := range ownKeys(record) {
		if !slices.Contains(allowed, key) {
			*problems = append(*problems, `unknown key "`+key+`" in `+label+". Allowed keys: "+strings.Join(allowed, ", ")+"."+system.DidYouMean(key, allowed))
		}
	}
	checkModule(property(record, "module"), label, problems)
	if exported, isString := property(record, "export").(string); !isString || !namePattern.Test(exported) {
		*problems = append(*problems, label+`.export must be an exported name, or "default".`)
	}
	if hasOwn(record, "method") {
		if method, isString := property(record, "method").(string); !isString || !namePattern.Test(method) {
			*problems = append(*problems, label+".method must be a method name.")
		}
	}
	if groupHasKinds(group) {
		checkKinds(property(record, "kinds"), label, problems)
	}
	if hasOwn(record, "argument") {
		argument, isNumber := property(record, "argument").(float64)
		isInteger := isNumber && !math.IsInf(argument, 0) && !math.IsNaN(argument) && argument == math.Trunc(argument)
		if !isInteger || argument < 0 {
			*problems = append(*problems, label+".argument must be a zero-based argument index.")
		}
	}
	if hasOwn(record, "safeWhen") && !isValidatorResult(property(record, "safeWhen")) {
		*problems = append(*problems, label+`.safeWhen must be true, false or "returns".`)
	}
	method := property(record, "method")
	var argument any = float64(0)
	if given := property(record, "argument"); given != nil {
		argument = given
	}
	return jskit.JSONStringify([]any{property(record, "module"), property(record, "export"), method, argument}), true
}

// isValidatorResult is `validatorResults.includes(value)` for `[true, false, 'returns']`.
func isValidatorResult(value any) bool {
	switch typed := value.(type) {
	case bool:
		return true
	case string:
		return typed == "returns"
	}
	return false
}

// ValidateSecurityModels: `models` is `unknown`; `problems` is appended to in place. Adds one message per invalid part
// of `security.models` to `problems`. `models` is a decoded config value: a *rule.Object for an object.
func ValidateSecurityModels(models any, problems *[]string) {
	record, isRecord := asRecord(models)
	if !isRecord {
		*problems = append(*problems, "security.models must be an object.")
		return
	}
	groupNames := modelGroupNames()
	for _, group := range ownKeys(record) {
		entries := property(record, group)
		if !slices.Contains(groupNames, group) {
			*problems = append(*problems, `unknown key "`+group+`" in security.models. Allowed keys: `+strings.Join(groupNames, ", ")+"."+system.DidYouMean(group, groupNames))
			continue
		}
		list, isArray := entries.([]any)
		if !isArray {
			*problems = append(*problems, "security.models."+group+" must be an array.")
			continue
		}
		seen := map[string]bool{}
		for index, entry := range list {
			label := "security.models." + group + "[" + strconv.Itoa(index) + "]"
			identity, defined := checkEntry(entry, ModelGroup(group), label, problems)
			if defined && seen[identity] {
				*problems = append(*problems, label+" is a duplicate declaration.")
			}
			if defined {
				seen[identity] = true
			}
		}
	}
}
