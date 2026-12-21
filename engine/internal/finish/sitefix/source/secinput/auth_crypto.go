package secinput

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	suggestedBcryptCost    = 12
	secureRandomImport     = "import { randomInt } from 'node:crypto';"
	mathRandomIntegerBound = (1 << 48) - 1
	mathRandomMessage      = "`Math.random()` is predictable and must not produce tokens, codes or secrets. Use `crypto.randomBytes`, `crypto.randomInt` or `crypto.randomUUID`."
)

var (
	leadingCommaRe          = jsre.MustCompile(`^[ \t]*,`, "")
	jwtAlgorithmRe          = jsre.MustCompile(`^(?:HS|RS|PS|ES)(?:256|384|512)$`, "")
	randomIntWordRe         = jsre.MustCompile(`\brandomInt\b`, "")
	tlsOptionNames          = jskit.NewSet("rejectUnauthorized", "verifyIdentity", "strictSSL")
	messageFirstCipherCalls = jskit.NewSet("encrypt", "decrypt")
)

func propertyNameText(node *ast.Node) (string, bool) {
	if node == nil {
		return "", false
	}
	if ast.IsIdentifier(node) || ast.IsStringLiteralLike(node) {
		return node.Text(), true
	}
	return "", false
}

func sameLineComment(source *ast.SourceFile, property *ast.Node) *sitefix.Edit {
	text := source.Text()
	pos := property.End()
	if m := leadingCommaRe.Exec(text[pos:]); m != nil {
		pos += m.End()
	}
	var lastEnd int
	found := false
	for comment := range scanner.GetTrailingCommentRanges(&ast.NodeFactory{}, text, pos) {
		lastEnd = comment.End()
		found = true
	}
	if !found {
		return nil
	}
	return &sitefix.Edit{Start: pos, End: lastEnd, NewText: ""}
}

func tlsVerificationFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil || jsv.Truthy(input.Finding.Get("contextualReason")) {
		return nil
	}
	source := input.File.Source
	property := fixkit.Ancestor(input.Node, ast.IsPropertyAssignment)
	if property == nil || tsx.Parent(property) == nil || !ast.IsObjectLiteralExpression(tsx.Parent(property)) ||
		fixkit.Start(source, property) != fixkit.Start(source, input.Node) {
		return nil
	}
	name, ok := propertyNameText(property.Name())
	if !ok || !tlsOptionNames.Has(name) {
		return nil
	}
	options := tsx.Parent(property).AsObjectLiteralExpression().Properties.Nodes
	matchCount := 0
	for _, option := range options {
		if ast.IsSpreadAssignment(option) || (option.Name() != nil && ast.IsComputedPropertyName(option.Name())) {
			return nil
		}
		if n, ok := propertyNameText(option.Name()); ok && n == name {
			matchCount++
		}
	}
	if matchCount != 1 || property.Initializer().Kind != ast.KindFalseKeyword {
		return nil
	}
	note := "Enables this TLS verification option. Do not apply until the CA certificate (`ca`) is configured for this connection: a self-signed or hostname-mismatched certificate is rejected once verification is on. Verify the server hostname, driver hostname checks and trust chain in your deployment, and update any comment that says verification is skipped."
	edits := []sitefix.Edit{fixkit.ReplaceNode(source, property.Initializer(), "true")}
	if comment := sameLineComment(source, property); comment != nil {
		edits = append(edits, *comment)
		note += " Removes the comment beside it, which described the disabled value."
	}
	return &sitefix.Result{Edits: edits, RequiresReview: true, Note: note}
}

func bcryptCostFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil || !ast.IsNumericLiteral(input.Node) {
		return nil
	}
	if minCost, ok := input.Finding.Get("bcryptMinimumCost").(float64); ok && minCost > suggestedBcryptCost {
		return nil
	}
	source := input.File.Source
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   fixkit.Start(source, input.Node),
			End:     input.Node.End(),
			NewText: strconv.Itoa(suggestedBcryptCost),
		}},
		Note: strconv.Itoa(suggestedBcryptCost) + " is a common choice; measure the hashing time on your hardware and adjust.",
	}
}

func signingSourceHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func calleeNameOf(call *ast.Node) string {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if callee == nil {
		return ""
	}
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}

func jwtVerifyFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	wantHash, _ := input.Finding.Get("signingSourceHash").(string)
	if wantHash != signingSourceHash(input.File.Text) {
		return nil
	}
	if calleeNameOf(call) != "verify" || len(call.Arguments()) < 2 {
		return nil
	}
	algorithm, ok := input.Finding.Get("signingAlgorithm").(string)
	if !ok || !jwtAlgorithmRe.Test(algorithm) {
		return nil
	}
	property := "algorithms: ['" + algorithm + "']"
	note := "Local sign calls using this key expression suggest " + algorithm + ". Verify the issuer policy, rotated keys and algorithms of existing tokens before applying."
	var options *ast.Node
	if len(call.Arguments()) >= 3 {
		options = ast.SkipOuterExpressions(call.Arguments()[2], ast.OEKAll)
	}
	if options == nil || ast.IsArrowFunction(options) || ast.IsFunctionExpression(options) {
		end := call.Arguments()[1].End()
		return &sitefix.Result{
			Edits:          []sitefix.Edit{{Start: end, End: end, NewText: ", { " + property + " }"}},
			RequiresReview: true,
			Note:           note,
		}
	}
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	existing, unknown := coresyntaxast.EffectiveProperty(options, "algorithms", nil, 0)
	if existing != nil || unknown {
		return nil
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.AddProperty(source, options, property)},
		RequiresReview: true,
		Note:           note,
	}
}

func floorOfScaledRandom(source *ast.SourceFile, randomCall *ast.Node) (floor *ast.Node, bound int64, ok bool) {
	scaled := randomCall
	for tsx.Parent(scaled) != nil && ast.IsParenthesizedExpression(tsx.Parent(scaled)) {
		scaled = tsx.Parent(scaled)
	}
	product := tsx.Parent(scaled)
	if product == nil || !ast.IsBinaryExpression(product) || product.AsBinaryExpression().OperatorToken.Kind != ast.KindAsteriskToken {
		return nil, 0, false
	}
	bin := product.AsBinaryExpression()
	if bin.Left != scaled || !ast.IsNumericLiteral(bin.Right) {
		return nil, 0, false
	}
	val, err := strconv.ParseFloat(bin.Right.Text(), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || math.Trunc(val) != val || val < 1 || val > mathRandomIntegerBound {
		return nil, 0, false
	}
	arg := product
	for tsx.Parent(arg) != nil && ast.IsParenthesizedExpression(tsx.Parent(arg)) {
		arg = tsx.Parent(arg)
	}
	floorNode := tsx.Parent(arg)
	if floorNode == nil || !ast.IsCallExpression(floorNode) || len(floorNode.Arguments()) != 1 ||
		floorNode.Arguments()[0] != arg || fixkit.TextOf(source, floorNode.Expression()) != "Math.floor" {
		return nil, 0, false
	}
	return floorNode, int64(val), true
}

func importedRandomInt(declaration *ast.Node) *ast.Node {
	id := declaration.AsImportDeclaration()
	module := ""
	if ast.IsStringLiteral(id.ModuleSpecifier) {
		module = id.ModuleSpecifier.Text()
	}
	if (module != "crypto" && module != "node:crypto") || id.ImportClause == nil {
		return nil
	}
	clause := id.ImportClause.AsImportClause()
	if clause.IsTypeOnly() || clause.NamedBindings == nil || !ast.IsNamedImports(clause.NamedBindings) {
		return nil
	}
	for _, elem := range clause.NamedBindings.AsNamedImports().Elements.Nodes {
		spec := elem.AsImportSpecifier()
		if spec.IsTypeOnly {
			continue
		}
		orig := spec.PropertyName
		if orig == nil {
			orig = spec.Name()
		}
		if orig.Text() == "randomInt" {
			return spec.Name()
		}
	}
	return nil
}

func randomIntBinding(source *ast.SourceFile, text string) (name string, edits []sitefix.Edit, ok bool) {
	var imports []*ast.Node
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if ast.IsImportDeclaration(stmt) {
			imports = append(imports, stmt)
		}
	}
	for _, decl := range imports {
		binding := importedRandomInt(decl)
		if binding == nil {
			continue
		}
		n := binding.Text()
		shadowed := false
		var visit func(*ast.Node)
		visit = func(node *ast.Node) {
			if shadowed {
				return
			}
			if node != binding && ast.IsIdentifier(node) && node.Text() == n && ast.IsDeclarationName(node) {
				shadowed = true
				return
			}
			tsx.ForEachChild(node, visit)
		}
		visit(source.AsNode())
		if shadowed {
			return "", nil, false
		}
		return n, nil, true
	}
	if len(imports) == 0 || randomIntWordRe.Test(text) {
		return "", nil, false
	}
	hasNodeImport := false
	for _, decl := range imports {
		spec := decl.AsImportDeclaration().ModuleSpecifier
		if ast.IsStringLiteral(spec) && (strings.HasPrefix(spec.Text(), "node:") || spec.Text() == "crypto") {
			hasNodeImport = true
			break
		}
	}
	if !hasNodeImport {
		return "", nil, false
	}
	last := imports[len(imports)-1]
	return "randomInt", []sitefix.Edit{{Start: last.End(), End: last.End(), NewText: "\n" + secureRandomImport}}, true
}

func insecureRandomFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	msg, _ := input.Finding.Get("message").(string)
	if msg != mathRandomMessage {
		return nil
	}
	source := input.File.Source
	randomCall := fixkit.Ancestor(input.Node, ast.IsCallExpression)
	if randomCall == nil {
		return nil
	}
	floor, bound, ok := floorOfScaledRandom(source, randomCall)
	if !ok {
		return nil
	}
	name, importEdits, ok := randomIntBinding(source, input.File.Text)
	if !ok {
		return nil
	}
	edits := append([]sitefix.Edit{{
		Start:   fixkit.Start(source, floor),
		End:     floor.End(),
		NewText: name + "(" + strconv.FormatInt(bound, 10) + ")",
	}}, importEdits...)
	return &sitefix.Result{
		Edits: edits,
		Note:  "`randomInt` draws from the operating system random generator and returns the same range, 0 up to the bound.",
	}
}

func insecureCipherFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	if up, ok := input.Finding.Get("upgradesToGcm").(bool); !ok || !up {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil || fixkit.Start(source, call) != fixkit.Start(source, input.Node) || len(call.Arguments()) == 0 {
		return nil
	}
	if messageFirstCipherCalls.Has(calleeNameOf(call)) {
		return nil
	}
	alg := ast.SkipOuterExpressions(call.Arguments()[0], ast.OEKAll)
	if alg == nil || !ast.IsStringLiteralLike(alg) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, alg, "'aes-256-gcm'")},
		Note:  "Upgrades cipher algorithm to `aes-256-gcm`; ensure a 32-byte key, 12-byte IV, and authTag handling are used.",
	}
}

var insecureCipherWrappedFix = fixkit.RequireReview(
	"Switching to `aes-256-gcm` requires a 32-byte key, 12-byte IV, and `getAuthTag()`/`setAuthTag()`.",
	insecureCipherFix,
	nil,
)
