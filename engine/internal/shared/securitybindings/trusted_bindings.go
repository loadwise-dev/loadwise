// Port of lib/security/trusted-bindings.ts.
package securitybindings

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type moduleExport struct {
	module   string
	exported string
}

func importOf(expression *ast.Node, context *model.SecurityRuleContext) *moduleExport {
	value := StripExpression(expression)
	receiver := value
	if ast.IsPropertyAccessExpression(value) {
		receiver = value.Expression()
	}
	if !ast.IsIdentifier(receiver) || ast.IsOptionalChain(value) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	declaration := symbol.Declarations[0]
	var exported string
	var clause *ast.Node
	if ast.IsNamespaceImport(declaration) && ast.IsPropertyAccessExpression(value) {
		exported = value.Name().Text()
		clause = tsx.Parent(declaration)
	} else if ast.IsImportSpecifier(declaration) && ast.IsIdentifier(value) && !declaration.IsTypeOnly() {
		propertyName := declaration.PropertyName()
		if propertyName == nil {
			propertyName = declaration.Name()
		}
		exported = propertyName.Text()
		clause = tsx.Parent(tsx.Parent(declaration))
	} else if ast.IsImportClause(declaration) && ast.IsIdentifier(value) {
		exported = "default"
		clause = declaration
	} else {
		return nil
	}

	parent := tsx.Parent(clause)
	if clause.IsTypeOnly() || parent == nil || !ast.IsImportDeclaration(parent) ||
		!ast.IsStringLiteral(parent.ModuleSpecifier()) {
		return nil
	}
	return &moduleExport{module: parent.ModuleSpecifier().Text(), exported: exported}
}

// TrustedBindingEntry is one `security.trustedBindings` entry as Node sent it; a member the JSON lacks is nil, which
// never equals the string of an import.
type TrustedBindingEntry struct {
	Module *string `json:"module"`
	Export *string `json:"export"`
	Use    *string `json:"use"`
}

// parsedTrustedBindings holds the policy's entries once per scan, so a call site does not parse the policy again. The
// policy does not change during a scan, which makes the value the same whichever program reads it first.
var parsedTrustedBindings = rule.NewKey[[]TrustedBindingEntry]("securitybindings.trustedBindings")

// trustedBindingsOf is `context.policy?.security?.trustedBindings`.
func trustedBindingsOf(context *model.SecurityRuleContext) []TrustedBindingEntry {
	return parsedTrustedBindings.InScan(context.Scan, func() []TrustedBindingEntry {
		return ReadTrustedBindings(context.Scan.Policy)
	})
}

// ReadTrustedBindings parses the policy's entries, for callers that have no scan context to cache them in.
func ReadTrustedBindings(policy *rule.Policy) []TrustedBindingEntry {
	if policy == nil {
		return nil
	}
	raw, ok := policy.Data["security"]
	if !ok {
		return nil
	}
	var security struct {
		TrustedBindings []TrustedBindingEntry `json:"trustedBindings"`
	}
	if json.Unmarshal(raw, &security) != nil {
		return nil
	}
	return security.TrustedBindings
}

// TrustedBindingAt is the configured trusted binding of `use` that `expression` refers to; nil when there is none.
func TrustedBindingAt(expression *ast.Node, use model.TrustedBindingUse, context *model.SecurityRuleContext) *model.TrustedSecurityBinding {
	bindings := trustedBindingsOf(context)
	if len(bindings) == 0 {
		return nil
	}
	identity := importOf(expression, context)
	if identity == nil {
		return nil
	}
	for _, binding := range bindings {
		if binding.Use != nil && *binding.Use == string(use) &&
			binding.Module != nil && *binding.Module == identity.module &&
			binding.Export != nil && *binding.Export == identity.exported {
			return &model.TrustedSecurityBinding{Module: *binding.Module, Export: *binding.Export, Use: use}
		}
	}
	return nil
}

// WithBindingGuidance appends the configured binding's guidance to a message.
func WithBindingGuidance(message string, binding *model.TrustedSecurityBinding, guidance string) string {
	if binding != nil {
		return message + " Configured binding " + binding.Module + "#" + binding.Export + " " + guidance
	}
	return message
}
