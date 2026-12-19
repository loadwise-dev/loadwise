// Port of lib/security/project-models.ts.
// The security analyzer's view of `security.models`: one set of resolved declarations per program,
// and the reason a finding gets when a declared function covers it. The rules run unchanged; a
// covered finding is still reported and only gains a contextual reason, so a declaration can hide a
// finding but never create one.
package secexposureunit

import (
	"encoding/json"
	"strconv"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptoplaintext"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptosecrets"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreproject"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
)

// cachedProjectModels is the value of `modelsByProgram`: the declarations a ProjectModels was built for (as the JSON
// Node sent them, which stands in for the identity of the `declared` object) and the ProjectModels.
type cachedProjectModels struct {
	declared string
	models   coreproject.ProjectModels
}

var modelsByProgram = rule.NewKey[*cachedProjectModels]("secexposureunit.modelsByProgram")

// declaredTargetJSON, declaredSanitizerJSON and declaredValidatorJSON are the shapes of `security.models` in the
// policy data.
type declaredTargetJSON struct {
	Module string `json:"module"`
	Export string `json:"export"`
	Method string `json:"method"`
}

type declaredSanitizerJSON struct {
	declaredTargetJSON
	Kinds []string `json:"kinds"`
}

type declaredValidatorJSON struct {
	declaredTargetJSON
	Kinds    []string        `json:"kinds"`
	Argument *float64        `json:"argument"`
	SafeWhen json.RawMessage `json:"safeWhen"`
}

type securityModelsJSON struct {
	Sanitizers      []declaredSanitizerJSON `json:"sanitizers"`
	Validators      []declaredValidatorJSON `json:"validators"`
	RateLimiters    []declaredTargetJSON    `json:"rateLimiters"`
	CsrfProtections []declaredTargetJSON    `json:"csrfProtections"`
	AuthChecks      []declaredTargetJSON    `json:"authChecks"`
}

func sinkKindsOf(kinds []string) []model.SinkKind {
	converted := make([]model.SinkKind, len(kinds))
	for index, kind := range kinds {
		converted[index] = model.SinkKind(kind)
	}
	return converted
}

func sinkModelTargetsOf(targets []declaredTargetJSON) []model.SinkModelTarget {
	if targets == nil {
		return nil
	}
	converted := make([]model.SinkModelTarget, len(targets))
	for index, target := range targets {
		converted[index] = model.SinkModelTarget{Module: target.Module, Export: target.Export, Method: target.Method}
	}
	return converted
}

// declaredModelsOf is `policy?.security?.models` with the raw text it was read from; nil when the policy declares
// none.
func declaredModelsOf(policy *rule.Policy) (declared *model.SecurityModels, raw string) {
	var security struct {
		Models json.RawMessage `json:"models"`
	}
	if !policy.Decode("security", &security) || len(security.Models) == 0 || string(security.Models) == "null" {
		return nil, ""
	}
	var decoded securityModelsJSON
	if json.Unmarshal(security.Models, &decoded) != nil {
		return nil, ""
	}
	converted := &model.SecurityModels{
		RateLimiters:    sinkModelTargetsOf(decoded.RateLimiters),
		CsrfProtections: sinkModelTargetsOf(decoded.CsrfProtections),
		AuthChecks:      sinkModelTargetsOf(decoded.AuthChecks),
	}
	if decoded.Sanitizers != nil {
		converted.Sanitizers = make([]model.SanitizerModel, len(decoded.Sanitizers))
		for index, sanitizer := range decoded.Sanitizers {
			converted.Sanitizers[index] = model.SanitizerModel{
				SinkModelTarget: model.SinkModelTarget{Module: sanitizer.Module, Export: sanitizer.Export, Method: sanitizer.Method},
				Kinds:           sinkKindsOf(sanitizer.Kinds),
			}
		}
	}
	if decoded.Validators != nil {
		converted.Validators = make([]model.ValidatorModel, len(decoded.Validators))
		for index, validator := range decoded.Validators {
			converted.Validators[index] = model.ValidatorModel{
				SinkModelTarget: model.SinkModelTarget{Module: validator.Module, Export: validator.Export, Method: validator.Method},
				Kinds:           sinkKindsOf(validator.Kinds),
			}
			if validator.Argument != nil {
				argument := int(*validator.Argument)
				converted.Validators[index].Argument = &argument
			}
			if validator.SafeWhen != nil {
				var boolean bool
				var text string
				_ = json.Unmarshal(validator.SafeWhen, &boolean)
				_ = json.Unmarshal(validator.SafeWhen, &text)
				converted.Validators[index].SafeWhen = &model.ValidatorResult{Boolean: boolean, Returns: text == "returns"}
			}
		}
	}
	return converted, string(security.Models)
}

// ProjectModels is projectModels of project-models.ts: the declarations of `policy` resolved for `program`; nil when
// the config declares none.
func ProjectModels(program *compiler.Program, policy *rule.Policy) *coreproject.ProjectModels {
	declared, raw := declaredModelsOf(policy)
	if declared == nil {
		return nil
	}
	declaresSome := false
	for _, group := range authcryptoplaintext.ModelGroups() {
		if len(declarationsOf(declared, group)) > 0 {
			declaresSome = true
			break
		}
	}
	if !declaresSome {
		return nil
	}
	ruleProgram := rule.ProgramOf(program)
	cached := modelsByProgram.InProgram(ruleProgram, func() *cachedProjectModels { return &cachedProjectModels{} })
	if cached.models != nil && cached.declared == raw {
		return &cached.models
	}
	root := policy.ProjectDirectory()
	if root == "" {
		root = ruleProgram.Scan.CurrentDirectory
	}
	models := coreproject.CreateProjectModels(program, *declared, root)
	// The scan sets `completeScan` when it covers the whole project; a scoped scan cannot tell an unused declaration.
	var completeScan bool
	policy.Decode("completeScan", &completeScan)
	RecordModelUsage(program, &models, declared, ModelUsageScan{Root: root, CompleteScan: completeScan})
	cached.declared = raw
	cached.models = models
	return &cached.models
}

func location(program *compiler.Program, node *ast.Node) string {
	step := taintpath.Step(rule.ProgramOf(program).Scan.CurrentDirectory, node)
	return step.File + ":" + strconv.Itoa(step.Line)
}

// ReportedFinding is the finding a declared function may cover.
type ReportedFinding struct {
	Node    *ast.Node
	RuleId  string
	Trace   *model.Trace
	Program *compiler.Program
	Taint   model.TaintApi
}

// DeclaredProtectionReason is the contextual reason for a finding a declared function covers, naming the
// declaration and where it applies. found is false when no declaration covers the finding.
func DeclaredProtectionReason(models *coreproject.ProjectModels, finding ReportedFinding) (reason string, found bool) {
	barrier := authcryptosecrets.DeclaredBarrier(finding.Trace, finding.RuleId, authcryptosecrets.BarrierInputs{
		Models:  *models,
		Program: finding.Program,
		Taint:   finding.Taint,
	})
	if barrier != nil {
		declaredModel, at, sinkKind := barrier.Model, barrier.At, barrier.SinkKind
		if declaredModel.Group == authcryptoplaintext.ModelGroupSanitizers {
			return "The value passes through " + declaredModel.Name + " at " + location(finding.Program, at) + ", which " + declaredModel.ConfigPath + " declares safe for `" + string(sinkKind) + "` sinks.", true
		}
		return "The value is checked by " + declaredModel.Name + " at " + location(finding.Program, at) + ", which " + declaredModel.ConfigPath + " declares as a validator for `" + string(sinkKind) + "` sinks.", true
	}
	coverage := authcryptosecrets.DeclaredCoverage(finding.Node, finding.RuleId, authcryptosecrets.CoverageInputs{
		Models:  *models,
		Program: finding.Program,
	})
	if coverage == nil {
		return "", false
	}
	declaredModel, at, role, mounted := coverage.Model, coverage.At, coverage.Role, coverage.Mounted
	declaration := declaredModel.Name + ", which " + declaredModel.ConfigPath + " declares as " + role + ","
	if mounted {
		return declaration + " is mounted at " + location(finding.Program, at) + "; confirm that it runs before this route.", true
	}
	return declaration + " is applied to this route at " + location(finding.Program, at) + ".", true
}
