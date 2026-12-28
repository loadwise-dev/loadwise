package authcryptocomparison

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const defaultSigningAlgorithm = "HS256"

var signingAlgorithmName = jsre.MustCompile(`^(?:HS|RS|PS|ES)(?:256|384|512)$`, "")

// algorithmInSignOptions is the algorithm the options of a `sign` call pick; ok is false where the TypeScript returns
// undefined.
func algorithmInSignOptions(call *ast.Node) (string, bool) {
	argument := astkit.Argument(call, 2)
	if argument == nil {
		return defaultSigningAlgorithm, true
	}
	options := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if ast.IsArrowFunction(options) || ast.IsFunctionExpression(options) {
		return defaultSigningAlgorithm, true
	}
	if !ast.IsObjectLiteralExpression(options) {
		return "", false
	}
	if property, unknown := coresyntaxast.EffectiveProperty(options, "algorithms", nil, 0); property != nil || unknown {
		return "", false
	}
	algorithm := defaultSigningAlgorithm
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			return "", false
		}
		if property.Name().Text() == "header" {
			return "", false
		}
		if property.Name().Text() != "algorithm" {
			continue
		}
		value := ast.SkipOuterExpressions(tsx.Unreparse(property.Initializer()), ast.OEKAll)
		if !ast.IsStringLiteralLike(value) || !signingAlgorithmName.Test(value.Text()) {
			return "", false
		}
		algorithm = value.Text()
	}
	return algorithm, true
}

// Only a locally resolved constant or imported key has a stable binding we can compare across calls.
func keyBinding(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if argument == nil {
		return nil
	}
	key := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if !ast.IsIdentifier(key) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(key)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) {
		return declaration
	}
	if ast.IsVariableDeclaration(declaration) && coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return declaration
	}
	return nil
}

var sourceHashes = rule.NewKey[string]("authcryptocomparison.sourceHashes")

// signingSourceHash is the sha256 of the file text, as hex.
func signingSourceHash(context *model.SecurityRuleContext) string {
	return sourceHashes.InFile(context.Context, func() string {
		digest := sha256.Sum256([]byte(context.File.Text()))
		return hex.EncodeToString(digest[:])
	})
}

// signingAlgorithmEntry is one member of a `Set<string | undefined>`.
type signingAlgorithmEntry struct {
	algorithm string
	defined   bool
}

var algorithmsByFile = rule.NewKey[map[*ast.Node][]signingAlgorithmEntry]("authcryptocomparison.algorithmsByFile")

// addSigningAlgorithm records, under its key, the algorithm a `jsonwebtoken` `sign` call uses.
func addSigningAlgorithm(node *ast.Node, context *model.SecurityRuleContext, byKey map[*ast.Node][]signingAlgorithmEntry) {
	if !ast.IsCallExpression(node) || len(callArguments(node)) < 2 {
		return
	}
	if name, _ := secexposure.LibraryFunction(node, context, []string{"jsonwebtoken"}); name != "sign" {
		return
	}
	binding := keyBinding(astkit.Argument(node, 1), context)
	if binding == nil {
		return
	}
	algorithm, defined := algorithmInSignOptions(node)
	entry := signingAlgorithmEntry{algorithm: algorithm, defined: defined}
	if !slices.Contains(byKey[binding], entry) {
		byKey[binding] = append(byKey[binding], entry)
	}
}

// signingAlgorithm is the one algorithm every `sign` call with this key uses; ok is false where the TypeScript returns
// undefined.
func signingAlgorithm(verify *ast.Node, context *model.SecurityRuleContext) (string, bool) {
	key := keyBinding(astkit.Argument(verify, 1), context)
	if key == nil {
		return "", false
	}
	byKey := algorithmsByFile.InFile(context.Context, func() map[*ast.Node][]signingAlgorithmEntry {
		result := map[*ast.Node][]signingAlgorithmEntry{}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			addSigningAlgorithm(node, context, result)
			tsx.ForEachChild(node, visit)
		}
		visit(context.File.AsNode())
		return result
	})
	algorithms := byKey[key]
	if len(algorithms) == 1 && algorithms[0].defined {
		return algorithms[0].algorithm, true
	}
	return "", false
}
