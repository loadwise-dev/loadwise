// Port of lib/shared/types/settings.ts.
package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// RuleOptionValue is a number, boolean, string or list of strings; exactly one member is set, `Kind` says which.
type RuleOptionValue struct {
	Kind    RuleOptionKind
	Number  float64
	Boolean bool
	String  string
	Strings []string
}

type RuleOptionKind string

type RuleOptions = *jskit.Map[string, RuleOptionValue]

// RuleSetting is a rule's level in loadwise.config.json: the level alone or an object holding it and optional
// per-rule options. `Options` is nil when undefined, and the level alone has `HasObject` false.
type RuleSetting struct {
	Level     string
	HasObject bool
	Options   RuleOptions
}

type ConfigOverride struct {
	Files []string
	Rules *jskit.Map[string, RuleSetting]
}

// IgnorePattern is `string | { include: string }` of lib/shared/system/glob.ts: Include is set for the object form.
type IgnorePattern struct {
	Pattern   string
	Include   string
	IsInclude bool
}

// DeclarativeImportRule is lib/shared/declarative-rule-packs.ts DeclarativeImportRule, hoisted here because the
// config types and the maintainability policy both name it. Level is 'warn' or 'error'.
type DeclarativeImportRule struct {
	RuleID  string
	Module  string
	Message string
	Level   string
}

// SinkModelTarget is a function, or a method of an exported class, interface or object, named by where it lives
// (ModelTarget of lib/shared/project-models.ts, hoisted here because SecurityPolicy names SecurityModels).
type SinkModelTarget struct {
	// Module is a module specifier as imports write it, or a path from the config file's folder starting with `./`.
	Module string
	// Export is the exported name, or `default`. With `Method`, the class, interface or object that owns it.
	Export string
	// Method is "" when undefined.
	Method string
}

// SanitizerModel is a function whose return value is safe for the listed sink kinds.
type SanitizerModel struct {
	SinkModelTarget
	Kinds []SinkKind
}

// ValidatorResult is `boolean | 'returns'`: a validator's result when it deems a value safe.
type ValidatorResult struct {
	Boolean bool
	Returns bool
}

// ValidatorModel is a function that tells whether one argument is safe for the listed sink kinds.
type ValidatorModel struct {
	SinkModelTarget
	Kinds []SinkKind
	// Argument is the zero-based index of the checked argument; nil (the first) when omitted.
	Argument *int
	// SafeWhen is nil when omitted (`true`).
	SafeWhen *ValidatorResult
}

// SecurityModels are project functions declared as sanitizers, validators, rate limiters, CSRF protections or
// authentication checks.
type SecurityModels struct {
	Sanitizers      []SanitizerModel
	Validators      []ValidatorModel
	RateLimiters    []SinkModelTarget
	CsrfProtections []SinkModelTarget
	AuthChecks      []SinkModelTarget
}

// LoadwiseConfig is the contents of loadwise.config.json once validated.
type LoadwiseConfig struct {
	Schema   string
	Extends  string
	Checkers []string
	Ignore   []IgnorePattern
	Rules    *jskit.Map[string, RuleSetting]
	// ShowUnprovenRules shows performance, reliability and security rules that labelled evidence has not admitted yet.
	ShowUnprovenRules bool
	Overrides         []ConfigOverride
	Performance       *rule.Policy
	Maintainability   *rule.Policy
	RulePacks         []string
	Security          *SecurityPolicy
	Accessibility     *AccessibilityPolicy
}

type AccessibilityPolicy struct {
	// Components maps component names to the native element each renders, such as { Image: 'img' }.
	Components *jskit.Map[string, string]
}

type TrustedBindingUse string

const (
	TrustedBindingUseAuthRouteMiddleware     TrustedBindingUse = "auth-route-middleware"
	TrustedBindingUseRedirectTargetPredicate TrustedBindingUse = "redirect-target-predicate"
)

type TrustedSecurityBinding struct {
	Module string
	Export string
	Use    TrustedBindingUse
}

type SecurityPolicy struct {
	TrustedBindings []TrustedSecurityBinding
	// Models are project functions declared as sanitizers, validators, rate limiters, CSRF protections or
	// authentication checks.
	Models *SecurityModels
}

type LoadedConfig struct {
	Filename  string
	Directory string
	Config    LoadwiseConfig
	Parent    *LoadedConfig
	// DeclarativeRules is nil when undefined.
	DeclarativeRules []DeclarativeImportRule
}
