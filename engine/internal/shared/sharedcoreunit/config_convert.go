package sharedcoreunit

import (
	"encoding/json"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// The TS keeps the validated config as the JSON object it parsed. The Go side reads the typed model.LoadwiseConfig, so
// the validated object is converted once. Everything here runs after validateConfig, which has rejected any shape the
// conversion does not expect.

func stringsOf(value any) []string {
	items, isArray := value.([]any)
	if !isArray {
		return nil
	}
	texts := make([]string, len(items))
	for index, item := range items {
		texts[index], _ = item.(string)
	}
	return texts
}

func ruleOptionValueOf(value any) model.RuleOptionValue {
	switch typed := value.(type) {
	case float64:
		return model.RuleOptionValue{Kind: model.RuleOptionKindNumber, Number: typed}
	case bool:
		return model.RuleOptionValue{Kind: model.RuleOptionKindBoolean, Boolean: typed}
	case []any:
		return model.RuleOptionValue{Kind: model.RuleOptionKindStrings, Strings: stringsOf(typed)}
	}
	text, _ := value.(string)
	return model.RuleOptionValue{Kind: model.RuleOptionKindString, String: text}
}

func ruleOptionsOf(options *rule.Object) model.RuleOptions {
	converted := jskit.NewMap[string, model.RuleOptionValue]()
	for _, option := range ownKeys(options) {
		converted.Set(option, ruleOptionValueOf(property(options, option)))
	}
	return converted
}

func ruleSettingOf(setting any) model.RuleSetting {
	if !isRecord(setting) {
		level, _ := setting.(string)
		return model.RuleSetting{Level: level}
	}
	object := asRecord(setting)
	level, _ := property(object, "level").(string)
	converted := model.RuleSetting{Level: level, HasObject: true}
	if hasOwn(object, "options") {
		converted.Options = ruleOptionsOf(asRecord(property(object, "options")))
	}
	return converted
}

func ruleSettingsOf(rules any) *jskit.Map[string, model.RuleSetting] {
	converted := jskit.NewMap[string, model.RuleSetting]()
	object := asRecord(rules)
	if object == nil {
		return converted
	}
	for _, ruleID := range ownKeys(object) {
		converted.Set(ruleID, ruleSettingOf(property(object, ruleID)))
	}
	return converted
}

func ignorePatternsOf(ignore any) []model.IgnorePattern {
	items, isArray := ignore.([]any)
	if !isArray {
		return nil
	}
	patterns := make([]model.IgnorePattern, len(items))
	for index, item := range items {
		if text, isString := item.(string); isString {
			patterns[index] = model.IgnorePattern{Pattern: text}
			continue
		}
		include, _ := property(asRecord(item), "include").(string)
		patterns[index] = model.IgnorePattern{Include: include, IsInclude: true}
	}
	return patterns
}

func overridesOf(overrides any) []model.ConfigOverride {
	items, isArray := overrides.([]any)
	if !isArray {
		return nil
	}
	converted := make([]model.ConfigOverride, len(items))
	for index, item := range items {
		object := asRecord(item)
		converted[index] = model.ConfigOverride{Files: stringsOf(property(object, "files")), Rules: ruleSettingsOf(property(object, "rules"))}
	}
	return converted
}

// policyOf is a policy section as the Go engine reads it: its plain values by key.
func policyOf(section any) *rule.Policy {
	object := asRecord(section)
	if object == nil {
		return nil
	}
	data := map[string]json.RawMessage{}
	for _, key := range ownKeys(object) {
		encoded, err := json.Marshal(property(object, key))
		if err == nil {
			data[key] = encoded
		}
	}
	return &rule.Policy{Data: data}
}

func modelTargetOf(entry any) model.SinkModelTarget {
	object := asRecord(entry)
	module, _ := property(object, "module").(string)
	exported, _ := property(object, "export").(string)
	method, _ := property(object, "method").(string)
	return model.SinkModelTarget{Module: module, Export: exported, Method: method}
}

func sinkKindsOf(kinds any) []model.SinkKind {
	texts := stringsOf(kinds)
	converted := make([]model.SinkKind, len(texts))
	for index, text := range texts {
		converted[index] = model.SinkKind(text)
	}
	return converted
}

func targetsOf(group any) []model.SinkModelTarget {
	items, _ := group.([]any)
	if items == nil {
		return nil
	}
	targets := make([]model.SinkModelTarget, len(items))
	for index, item := range items {
		targets[index] = modelTargetOf(item)
	}
	return targets
}

func securityModelsOf(models any) *model.SecurityModels {
	object := asRecord(models)
	if object == nil {
		return nil
	}
	converted := &model.SecurityModels{
		RateLimiters:    targetsOf(property(object, "rateLimiters")),
		CsrfProtections: targetsOf(property(object, "csrfProtections")),
		AuthChecks:      targetsOf(property(object, "authChecks")),
	}
	if sanitizers, isArray := property(object, "sanitizers").([]any); isArray {
		converted.Sanitizers = make([]model.SanitizerModel, len(sanitizers))
		for index, sanitizer := range sanitizers {
			converted.Sanitizers[index] = model.SanitizerModel{
				SinkModelTarget: modelTargetOf(sanitizer),
				Kinds:           sinkKindsOf(property(asRecord(sanitizer), "kinds")),
			}
		}
	}
	if validators, isArray := property(object, "validators").([]any); isArray {
		converted.Validators = make([]model.ValidatorModel, len(validators))
		for index, validator := range validators {
			validatorObject := asRecord(validator)
			converted.Validators[index] = model.ValidatorModel{
				SinkModelTarget: modelTargetOf(validator),
				Kinds:           sinkKindsOf(property(validatorObject, "kinds")),
			}
			if argument, isNumber := property(validatorObject, "argument").(float64); isNumber {
				argumentIndex := int(argument)
				converted.Validators[index].Argument = &argumentIndex
			}
			if hasOwn(validatorObject, "safeWhen") {
				safeWhen := property(validatorObject, "safeWhen")
				result := model.ValidatorResult{Returns: safeWhen == "returns"}
				result.Boolean, _ = safeWhen.(bool)
				converted.Validators[index].SafeWhen = &result
			}
		}
	}
	return converted
}

func securityPolicyOf(security any) *model.SecurityPolicy {
	object := asRecord(security)
	if object == nil {
		return nil
	}
	converted := &model.SecurityPolicy{Models: securityModelsOf(property(object, "models"))}
	if bindings, isArray := property(object, "trustedBindings").([]any); isArray {
		converted.TrustedBindings = make([]model.TrustedSecurityBinding, len(bindings))
		for index, binding := range bindings {
			bindingObject := asRecord(binding)
			module, _ := property(bindingObject, "module").(string)
			exported, _ := property(bindingObject, "export").(string)
			use, _ := property(bindingObject, "use").(string)
			converted.TrustedBindings[index] = model.TrustedSecurityBinding{Module: module, Export: exported, Use: model.TrustedBindingUse(use)}
		}
	}
	return converted
}

func accessibilityPolicyOf(accessibility any) *model.AccessibilityPolicy {
	object := asRecord(accessibility)
	if object == nil {
		return nil
	}
	converted := &model.AccessibilityPolicy{}
	if components := asRecord(property(object, "components")); components != nil {
		converted.Components = jskit.NewMap[string, string]()
		for _, name := range ownKeys(components) {
			element, _ := property(components, name).(string)
			converted.Components.Set(name, element)
		}
	}
	return converted
}

// loadwiseConfigOf converts a validated config object. showUnprovenRules is nil when the config leaves it out.
func loadwiseConfigOf(config *rule.Object) (model.LoadwiseConfig, *bool) {
	schema, _ := property(config, "$schema").(string)
	extends, _ := property(config, "extends").(string)
	converted := model.LoadwiseConfig{
		Schema:          schema,
		Extends:         extends,
		Checkers:        stringsOf(property(config, "checkers")),
		Ignore:          ignorePatternsOf(property(config, "ignore")),
		Overrides:       overridesOf(property(config, "overrides")),
		Performance:     policyOf(property(config, "performance")),
		Maintainability: policyOf(property(config, "maintainability")),
		RulePacks:       stringsOf(property(config, "rulePacks")),
		Security:        securityPolicyOf(property(config, "security")),
		Accessibility:   accessibilityPolicyOf(property(config, "accessibility")),
	}
	if hasOwn(config, "rules") {
		converted.Rules = ruleSettingsOf(property(config, "rules"))
	}
	var showUnprovenRules *bool
	if shown, isBoolean := property(config, "showUnprovenRules").(bool); isBoolean {
		showUnprovenRules = &shown
		converted.ShowUnprovenRules = shown
	}
	return converted, showUnprovenRules
}
