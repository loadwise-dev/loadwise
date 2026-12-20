// Port of lib/shared/types.ts.
//
// Foundation types the TypeScript names here live elsewhere and are not redeclared: Finding is rule.Finding,
// CheckerAdapter is *checker.Checker, ProgramAdapter is *compiler.Program, RuleContext is *rule.Context,
// RulePolicy and ScopePolicy are *rule.Policy, SymbolAdapter is *ast.Symbol, TypeAdapter is *checker.Type and
// SignatureAdapter is *checker.Signature. The `declare module 'typescript'` block and the drift guards at the end of
// the TypeScript file have no Go counterpart.
package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type ImpactLevel string

const (
	ImpactLevelLow      ImpactLevel = "low"
	ImpactLevelMedium   ImpactLevel = "medium"
	ImpactLevelHigh     ImpactLevel = "high"
	ImpactLevelCritical ImpactLevel = "critical"
)

type Pillar string

const (
	PillarPerf  Pillar = "perf"
	PillarRel   Pillar = "rel"
	PillarMaint Pillar = "maint"
	PillarSec   Pillar = "sec"
	PillarA11y  Pillar = "a11y"
)

// FixSafety is whether a generated fix preserves behaviour ('safe') or may change it and needs review ('unsafe').
type FixSafety string

const (
	FixSafetySafe   FixSafety = "safe"
	FixSafetyUnsafe FixSafety = "unsafe"
)

// FixChange is one change of a fix as it appears on a reported finding.
type FixChange struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Before string `json:"before"`
	After  string `json:"after"`
	Create bool   `json:"create,omitempty"`
}

// FixSourceMembership is the `membership` member of FixSourceSnapshot.
type FixSourceMembership struct {
	Root string `json:"root"`
	Hash string `json:"hash"`
}

// FixSourceSnapshot is the compiler source files that must still match before applying a reviewed edit.
type FixSourceSnapshot struct {
	Files []string `json:"files"`
	Hash  string   `json:"hash"`
	// Membership is nil when undefined.
	Membership *FixSourceMembership `json:"membership,omitempty"`
}

// FindingFix is `finding.fix` in JSON output.
type FindingFix struct {
	Changes []FixChange `json:"changes"`
	// SourceSnapshot is nil when undefined.
	SourceSnapshot *FixSourceSnapshot `json:"sourceSnapshot,omitempty"`
	Note           string             `json:"note,omitempty"`
	RequiresReview bool               `json:"requiresReview,omitempty"`
	// Safety is 'unsafe' for fixes that may change behaviour; `--apply` skips them and `--unsafe-fixes` opts in.
	// Always set with RequiresReview. "" when undefined.
	Safety FixSafety `json:"safety,omitempty"`
	// SafetyReason is why an unsafe fix needs review, when the rule is classified in fix-safety-tiers.ts.
	SafetyReason string `json:"safetyReason,omitempty"`
	// RequiresExplicitSelection: the bulk fix command leaves this edit pending until the finding is selected by ID.
	RequiresExplicitSelection bool   `json:"requiresExplicitSelection,omitempty"`
	Comment                   string `json:"comment,omitempty"`
}

// LoopImpactKind is 'estimated' or 'measured'.
type LoopImpactKind string

const (
	LoopImpactKindEstimated LoopImpactKind = "estimated"
	LoopImpactKindMeasured  LoopImpactKind = "measured"
)

// LoopImpact is the before/after estimate attached to loop findings. Before and After are each a string or a
// number (an int or float64).
type LoopImpact struct {
	Kind     LoopImpactKind
	Before   any
	After    any
	Unit     string
	Method   string
	Measured []string
}

type HotPath struct {
	Rank   string
	Reason string
}

// TextEdit is an edit in offsets of one file's text.
type TextEdit struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Text  string `json:"text"`
}

// FileTarget is one file a builder edits, or creates when Create is set.
type FileTarget struct {
	File   string     `json:"file"`
	Edits  []TextEdit `json:"edits,omitempty"`
	Create bool       `json:"create,omitempty"`
	// Text is nil when undefined.
	Text *string `json:"text,omitempty"`
}

// FixResult is what a site-fix builder returns: Edits for the flagged file, or Targets for several files.
type FixResult struct {
	Edits          []TextEdit         `json:"edits,omitempty"`
	SourceSnapshot *FixSourceSnapshot `json:"sourceSnapshot,omitempty"`
	Targets        []FileTarget       `json:"targets,omitempty"`
	Note           string             `json:"note,omitempty"`
	RequiresReview bool               `json:"requiresReview,omitempty"`
	// RequiresExplicitSelection, OmitWhyComment and SeparateEdits are false when undefined.
	RequiresExplicitSelection bool   `json:"requiresExplicitSelection,omitempty"`
	OmitWhyComment            bool   `json:"omitWhyComment,omitempty"`
	Comment                   string `json:"comment,omitempty"`
	SeparateEdits             bool   `json:"separateEdits,omitempty"`
}

type LoadedFile struct {
	Filename   string
	Absolute   string
	Text       string
	LineStarts []int
	// SourceFile is nil when undefined.
	SourceFile *ast.SourceFile
	// ScriptKind is nil when undefined.
	ScriptKind *int
}

type SiteFixInput struct {
	Finding *rule.Finding
	// Node and SourceFile are nil when undefined.
	Node       *ast.Node
	SourceFile *ast.SourceFile
	// Text is nil when undefined.
	Text *string
	// Load returns nil when the file cannot be loaded.
	Load     func(filename string) *LoadedFile
	Comments bool
}

// SiteFixBuilder builds a fix for one finding; it returns nil when undefined.
type SiteFixBuilder struct {
	Build func(input SiteFixInput) *FixResult
	// CanPreview is an optional metadata-only check before loading or parsing the finding's file; nil when absent.
	CanPreview func(finding *rule.Finding) bool
}

// ResolvedSignature is what `getResolvedSignature` yields: the declaration the call resolves to, when there is one.
type ResolvedSignature struct {
	Declaration *ast.Node
}

// ReportDetails is extra data a rule attaches to a finding: `Taint` becomes `finding.trace`; the rest (Suggestion
// and Extra, in that order) is copied onto the finding. Extra is nil when there are no other keys.
type ReportDetails struct {
	Taint      *Trace
	Suggestion string
	Extra      *rule.Object
}

// PerformanceRuleContext is what the performance analyzer hands each rule: the members every rule context has (the
// embedded *rule.Context, RuleContext in TypeScript) plus the members below.
type PerformanceRuleContext struct {
	*rule.Context
	VerbatimModuleSyntax bool
	FireAndForgetNames   *jskit.Set[string]
	// RuleOptions is nil when undefined.
	RuleOptions func(ruleID string) RuleOptions
	IsRepeated  func(node *ast.Node) bool
	// RuleOption is nil when undefined; it returns nil for an unset option.
	RuleOption func(ruleID string, option string) *RuleOptionValue
	// IsRuleEnabled is false when the scan turns `ruleID` off for this file; nil when undefined.
	IsRuleEnabled func(ruleID string) bool
}

// SecurityRuleContext is what the security analyzer hands each rule: the members every rule context has (the
// embedded *rule.Context, whose File is `sourceFile`) plus the members below.
type SecurityRuleContext struct {
	*rule.Context
	FileContext *FileContext
	Taint       TaintApi
	// LibraryCall is cached per call: the library a call belongs to, nil when undefined. `call` is a CallExpression
	// or NewExpression.
	LibraryCall func(call *ast.Node) *LibraryCall
}

// FileContext holds facts about the file under analysis.
type FileContext struct {
	IsTestSource bool
	// TestSourceReason is "" when undefined.
	TestSourceReason        string
	UnderNonProductionGuard func(node *ast.Node) bool
}

// LibraryCallTier is how a call was tied to a library: by import, by declaring type, or by a distinctive method name
// alone.
type LibraryCallTier string

const (
	LibraryCallTierImport LibraryCallTier = "import"
	LibraryCallTierType   LibraryCallTier = "type"
	LibraryCallTierName   LibraryCallTier = "name"
)

// ModuleBinding is `exec` in `import { exec } from 'child_process'`; Exported is a name, 'default', or '*' for a
// namespace. Exported is nil when undefined.
type ModuleBinding struct {
	Module   string
	Exported *string
}

// LibraryCall: Module, Exported and Method are nil when undefined.
type LibraryCall struct {
	Module   *string
	Exported *string
	// Method is the called property name; nil when the export itself is called.
	Method *string
	Tier   LibraryCallTier
}

type SinkKind string

const (
	SinkKindSQL              SinkKind = "sql"
	SinkKindNosql            SinkKind = "nosql"
	SinkKindLdap             SinkKind = "ldap"
	SinkKindShell            SinkKind = "shell"
	SinkKindExecutable       SinkKind = "executable"
	SinkKindSecretComparison SinkKind = "secret-comparison"
	SinkKindCode             SinkKind = "code"
	SinkKindRegex            SinkKind = "regex"
	SinkKindRegexSubject     SinkKind = "regex-subject"
	SinkKindURL              SinkKind = "url"
	SinkKindRedirect         SinkKind = "redirect"
	SinkKindPath             SinkKind = "path"
	SinkKindXpath            SinkKind = "xpath"
	SinkKindArchivePath      SinkKind = "archive-path"
	SinkKindHTML             SinkKind = "html"
	SinkKindHeader           SinkKind = "header"
	SinkKindProtoKey         SinkKind = "proto-key"
	SinkKindMassAssignment   SinkKind = "mass-assignment"
	SinkKindTemplate         SinkKind = "template"
	SinkKindTrustBoundary    SinkKind = "trust-boundary"
)

// TraceStep is one hop of a trace from the source to the sink.
type TraceStep struct {
	File string
	Line int
	Text string
}

type TraceShape string

const (
	TraceShapeString  TraceShape = "string"
	TraceShapeObject  TraceShape = "object"
	TraceShapeUnknown TraceShape = "unknown"
)

// Trace is a sink argument that traces back to request data.
type Trace struct {
	Label      string
	SourceNode *ast.Node
	SourceKind string
	Hops       int
	// Whole is true for the whole client-controlled object, not one scalar field of it.
	Whole bool
	Shape TraceShape
	Steps []TraceStep
}

// TaintKind is 'whole' or 'scalar'; "" is undefined.
type TaintKind string

const (
	TaintKindWhole  TaintKind = "whole"
	TaintKindScalar TaintKind = "scalar"
)

// TaintContainer is a request object whose listed fields, element and method results are client data.
type TaintContainer struct {
	// UrlTarget (`urlTarget?: true`): the object itself is a request-derived destination when a sink consumes it as a
	// URL.
	UrlTarget bool
	// Fields and Calls are nil when undefined; Element is nil when undefined.
	Fields  *jskit.Map[string, *TaintField]
	Element *TaintField
	Calls   *jskit.Map[string, *TaintField]
}

// TaintField is a field or call result of a request container: tainted, or another container.
type TaintField struct {
	TaintContainer
	// Taint is "" when undefined.
	Taint TaintKind
}

// ParameterSource is where a handler parameter's data comes from.
type ParameterSource struct {
	Label string
	// Taint is "" when undefined; Container is nil when undefined.
	Taint     TaintKind
	Container *TaintContainer
}

// SchemaShape is the shape a validation schema admits.
type SchemaShape struct {
	Kind string
	// Fields is nil when undefined.
	Fields             *jskit.Map[string, *ast.Node]
	KeepsUnknownFields bool
	// Fallback is nil when undefined.
	Fallback *ast.Node
}

// SummaryState is the function whose parameter a return summary treats as the only tainted value.
type SummaryState struct {
	Fn    *ast.Node
	Index int
}

// TaintInstance is an instance created in view (`new Box(x)`), whose `this` a getter or field read refers to.
type TaintInstance struct {
	ClassNode *ast.Node
	Creation  *ast.Node
}

// TaintDefaultCall is the call whose arguments `Fn`'s parameters read, and the call it runs inside when that one is
// pinned too (a constructor run by the closure creator that `Outer` names).
type TaintDefaultCall struct {
	Fn   *ast.Node
	Call *ast.Node
	// Outer is nil when undefined.
	Outer *TaintDefaultCall
}

// TaintParameterModel is additional request evidence proved for a specific rule and trace.
type TaintParameterModel struct {
	Declaration *ast.Node
	Container   TaintContainer
}

type TaintState struct {
	SinkKind SinkKind
	Hops     int
	// Summary, ParameterModel, DefaultCall, Instance and Closure are nil when undefined.
	Summary        *SummaryState
	ParameterModel *TaintParameterModel
	DefaultCall    *TaintDefaultCall
	Instance       *TaintInstance
	// Closure is a function whose own parameters a return summary already covered, so they read as clean.
	Closure *ast.Node
}

// TaintResult is the internal result of resolving an expression, before it becomes a public Trace.
type TaintResult struct {
	// Taint is "" when undefined.
	Taint      TaintKind
	Label      *string
	SourceNode *ast.Node
	SourceKind *string
	Hops       int
	Steps      []TraceStep
	Container  *TaintContainer
	// Parameter is the symbolic parameter index of a return summary; nil when undefined.
	Parameter          *int
	ObjectFields       *jskit.Map[string, *TaintResult]
	UnknownObjectField *TaintResult
	CleanObjectFields  *jskit.Set[string]
	ObjectSteps        *int
	Dto                *ast.Node
	Schema             *SchemaShape
	Wrapper            *string
}

// UrlControl is the part of a URL a client controls.
type UrlControl struct {
	Part  string
	Trace Trace
	// RawPathname is false when undefined.
	RawPathname bool
}

// TaintApi holds the functions rule groups use to ask whether a sink argument traces to request data. Each method
// returns nil where TypeScript returns undefined.
type TaintApi interface {
	Trace(expression *ast.Node, sinkKind SinkKind, parameterModel *TaintParameterModel) *Trace
	IsUntracedParameter(expression *ast.Node) bool
	UrlControl(expression *ast.Node) *UrlControl
}

// ArgumentValidation is the validation a project helper applies to one parameter.
type ArgumentValidation struct {
	ParameterIndex int
	Kind           string
	Mode           string
}

// TaintSummaries are the return-flow and call-site summaries of project-local functions.
type TaintSummaries interface {
	ReturnSummary(fn *ast.Node, sinkKind SinkKind, flows func(expression *ast.Node, parameterIndex int) bool) []int
	CallSites(fn *ast.Node) []*ast.Node
	// LocalCallee returns nil when undefined.
	LocalCallee(call *ast.Node) *ast.Node
}

type SkippedFile struct {
	File   string
	Reason string
}

// BatchedConfig is a config too large for one program, analysed in several; findings across batches may be missing.
type BatchedConfig struct {
	Config  string
	Batches int
}

// PackageScope is a monorepo package whose files are reported together.
type PackageScope struct {
	Name      string
	Directory string
}

// StandaloneCoverage is the syntax-only reliability sweep. Checked files are included in ScannedFiles.
type StandaloneCoverage struct {
	Checked  int
	Skipped  int
	Excluded int
}

type ScanResult struct {
	ScannedFiles int
	Findings     []*rule.Finding
	SkippedFiles []SkippedFile
	// StandaloneCoverage is nil when undefined.
	StandaloneCoverage *StandaloneCoverage
	BatchedConfigs     []BatchedConfig
	Packages           []PackageScope
}
