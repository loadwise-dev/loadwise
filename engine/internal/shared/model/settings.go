// Port of lib/shared/types/settings.ts.
package model

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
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

const (
	RuleOptionKindNumber  RuleOptionKind = "number"
	RuleOptionKindBoolean RuleOptionKind = "boolean"
	RuleOptionKindString  RuleOptionKind = "string"
	RuleOptionKindStrings RuleOptionKind = "strings"
)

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

// LoadwiseSettings is what a checker needs from the config: its policy section, plus the filters that apply to its
// findings. Filename and Directory are nil when undefined.
type LoadwiseSettings struct {
	Filename *string
	// Directory is the folder of the loaded config, the base its override globs match against.
	Directory *string
	// IsIgnored is nil when undefined. When subtree is true, it tests whether the entire directory can be skipped.
	IsIgnored       func(fileBase string, file string, subtree bool) bool
	Performance     *rule.Policy
	Maintainability *rule.Policy
	Security        *SecurityPolicy
	Accessibility   *AccessibilityPolicy
	// Checkers is nil when undefined.
	Checkers         []string
	DeclarativeRules []DeclarativeImportRule
	// RuleOptions returns the effective per-rule options for a rule and optional relative file path, or nil.
	RuleOptions func(ruleID string, relativeFile string) RuleOptions
	// MayEnableRule is true when the global rule or any file override could enable this rule.
	MayEnableRule func(ruleID string) bool
	// IsRuleEnabled returns whether the rule runs for this source file, using the config's override precedence. The
	// two-argument TypeScript overload is IsRuleEnabled(ruleID, filename); the three-argument one is
	// IsRuleEnabledByBase(ruleID, fileBase, file).
	IsRuleEnabled       func(ruleID string, filename string) bool
	IsRuleEnabledByBase func(ruleID string, fileBase string, file string) bool
	// IsRuleOffEverywhere is true when neither the global setting nor any path override can enable a rule.
	IsRuleOffEverywhere func(ruleID string) bool
	// Apply drops ignored paths and "off" rules and tags the rest with their "warn" or "error" level.
	Apply func(findings []*rule.Finding, fileBase string) []*rule.Finding
	// ExitCount: contextual findings never count unless isShownWithoutContextual keeps them; of the rest, "warn" never
	// counts, "error" always counts, and others count when isContract allows them. The callbacks may be nil.
	ExitCount func(
		findings []*rule.Finding,
		isContract func(finding *rule.Finding) bool,
		isShownWithoutContextual func(finding *rule.Finding) bool,
	) int
	WarningNote func(findings []*rule.Finding) string
}
