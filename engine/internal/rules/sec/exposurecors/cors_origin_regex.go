package exposurecors

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const corsOriginRegexRuleId = "cors-origin-regex-unanchored"
const corsOriginRegexMessage = "This CORS origin regex is not tied to the whole host, so a look-alike origin such as evilexample.com or example.com.evil.com also passes. Anchor the pattern and escape its dots, or compare against an exact list of origins."
const withoutCredentialsReason = "Credentials are not allowed, so a matching foreign origin only reads what it could fetch without cookies."

// Start at the first host label to avoid retrying every suffix of a long host.
var hostPattern = jsre.MustCompile(`(?<![a-z0-9-])(?<![a-z0-9-](?:\\\.|\[\.\]|\.))(?:[a-z0-9-]+(?:\\\.|\[\.\]|\.(?![*+?{])))+[a-z][a-z0-9-]*`, "gi")

// What may follow the host before $: a port, a trailing slash and group closings.
var portSuffixPattern = jsre.MustCompile(`^(?:[():?]|\\d|\[0-9\]|[+*]|\{\d+(?:,\d*)?\}|\\\/|\\:)*$`, "")

// A group such as (www\\.)? can be absent, so check the boundary before it.
var boundaryBeforeHost = jsre.MustCompile(`(?:\^|\\\/\\\/|\/\/|\\\.|\[\.\]|(?:\\\.|\[\.\])\)\+?)$`, "")
var optionalSubdomain = jsre.MustCompile(`\([^()]*(?:\\\.|\[\.\])\)[?*]$`, "")
var originNamePattern = jsre.MustCompile(`^(?:req(?:uest)?)?origin$`, "i")

// A new RegExp argument named like a pattern is meant to be a regex, so its author owns the anchoring.
var intentionalPatternName = jsre.MustCompile(`regex|regexp|pattern`, "i")

// Splits a regex source on | outside groups and character classes.
// All delimiters are ASCII, so byte indices split at the same boundaries as JS code-unit indices.
func topLevelBranches(source string) []string {
	var branches []string
	depth, start := 0, 0
	inClass := false
	for index := 0; index < len(source); index++ {
		character := source[index]
		switch {
		case character == '\\':
			index++
		case inClass:
			inClass = character != ']'
		case character == '[':
			inClass = true
		case character == '(':
			depth++
		case character == ')':
			depth--
		case character == '|' && depth == 0:
			branches = append(branches, source[start:index])
			start = index + 1
		}
	}
	return append(branches, source[start:])
}

func hostsOf(branch string) []*jsre.Match {
	return slices.DeleteFunc(hostPattern.All(branch), func(match *jsre.Match) bool {
		return match.Index > 0 && branch[match.Index-1] == '\\'
	})
}

var unescapedDotPattern = jsre.MustCompile(`(?:^|[^\\])\.(?![*+?{])`, "")

func hasUnescapedDot(host string) bool { return unescapedDotPattern.Test(host) }

type branchFlaw struct{ dots, start, end, endFixable bool }

// The flaws of one alternative, or nil when it names no host.
func branchFlaws(branch string) *branchFlaw {
	hosts := hostsOf(branch)
	if len(hosts) == 0 {
		return nil
	}
	prefix := branch[:hosts[0].Index]
	suffix := branch[hosts[len(hosts)-1].End():]
	endsWithAnchor := strings.HasSuffix(suffix, "$")
	anchoredEnd := endsWithAnchor && portSuffixPattern.Test(suffix[:len(suffix)-1])
	return &branchFlaw{
		dots:       slices.ContainsFunc(hosts, func(host *jsre.Match) bool { return hasUnescapedDot(host.Groups[0]) }),
		start:      !boundaryBeforeHost.Test(optionalSubdomain.Replace(prefix, func(*jsre.Match) string { return "" })),
		end:        !anchoredEnd,
		endFixable: !endsWithAnchor && portSuffixPattern.Test(suffix),
	}
}

func patternFlaws(source string) []*branchFlaw {
	var flaws []*branchFlaw
	for _, branch := range topLevelBranches(source) {
		if flaw := branchFlaws(branch); flaw != nil {
			flaws = append(flaws, flaw)
		}
	}
	if slices.ContainsFunc(flaws, func(flaw *branchFlaw) bool { return flaw.dots || flaw.start || flaw.end }) {
		return flaws
	}
	return nil
}

func regexParts(literalText string) (source, flags string) {
	closing := strings.LastIndexByte(literalText, '/')
	if closing <= 0 {
		return "", literalText[closing+1:]
	}
	return literalText[1:closing], literalText[closing+1:]
}

func isFlawedRegexLiteral(node *ast.Node) bool {
	if !ast.IsRegularExpressionLiteral(node) {
		return false
	}
	source, _ := regexParts(node.Text())
	return patternFlaws(source) != nil
}

// The initializer of a const the identifier names, in this file.
func constInitializer(node *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if !ast.IsIdentifier(node) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) {
		return nil
	}
	if ast.GetSourceFileOfNode(declaration) != context.File {
		return nil
	}
	return unwrap(declaration.Initializer())
}

func confirmedOriginPattern() *rule.Object {
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.OriginPatternAdmitsOtherHosts)
}

// origin: /re/, origin: [/re/, 'https://a.example.com'] or a const holding either.
func CheckOriginOption(options *ast.Node, context *model.SecurityRuleContext) {
	origin := secexposure.LiteralsFindProperty(options, "origin")
	if origin == nil {
		return
	}
	value := unwrap(origin.Value)
	if value == nil {
		return
	}
	resolved := constInitializer(value, context)
	if resolved == nil {
		resolved = value
	}
	candidates := []*ast.Node{resolved}
	if ast.IsArrayLiteralExpression(resolved) {
		candidates = nil
		for _, element := range resolved.Elements() {
			candidates = append(candidates, unwrap(element))
		}
	}
	credentials := secexposure.LiteralsFindProperty(options, "credentials")
	hasSpread := slices.ContainsFunc(options.Properties(), ast.IsSpreadAssignment)
	reason := withoutCredentialsReason
	if credentials != nil && secexposure.IsTrue(credentials.Value) || hasSpread {
		reason = ""
	}
	for _, candidate := range candidates {
		if isFlawedRegexLiteral(candidate) {
			var details *rule.Object
			if credentials != nil && secexposure.IsTrue(credentials.Value) && !underEnvironmentCondition(candidate) && !underEnvironmentCondition(options) {
				details = confirmedOriginPattern()
			}
			context.Report(candidate, corsOriginRegexRuleId, corsOriginRegexMessage, reason, details)
		}
	}
}

func isRequestOrigin(expression *ast.Node, context *model.SecurityRuleContext) bool {
	node := unwrap(expression)
	if node == nil {
		return false
	}
	if ast.IsIdentifier(node) && originNamePattern.Test(node.Text()) {
		return true
	}
	initializer := node
	if ast.IsIdentifier(node) {
		initializer = constInitializer(node, context)
	}
	return initializer != nil && originHeaderPattern.Test(nodeText(initializer))
}

// new RegExp(process.env.FRONT_BASE_URL): a URL used as a pattern, unescaped and unanchored.
func isUnescapedDynamicPattern(node *ast.Node) bool {
	if !ast.IsNewExpression(node) {
		return false
	}
	callee := tsx.Unreparse(node.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "RegExp" {
		return false
	}
	pattern := astkit.Argument(node, 0)
	if pattern == nil {
		return false
	}
	value := unwrap(pattern)
	if ast.IsStringLiteralLike(value) || ast.IsCallExpression(value) || ast.IsTemplateExpression(value) {
		return false
	}
	return !intentionalPatternName.Test(nodeText(value))
}

// A setting named as an address holds one host; any other may be documented as a pattern.
var addressName = jsre.MustCompile(`url|host|domain`, "i")
var credentialsAllowed = jsre.MustCompile(`credentials\W{1,12}true`, "i")
var refusesOrigin = jsre.MustCompile(`throw|Error\(|false|40[13]|deny|denied|block|reject`, "i")

// grantsCredentials reports whether the test sits in code that answers with credentials allowed, and a match is not
// what refuses the origin. The same test also serves analytics and logs, where a look-alike host gains nothing.
func grantsCredentials(call *ast.Node) bool {
	statement := call
	for child, parent := call, tsx.Parent(call); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIfStatement(parent) && parent.AsIfStatement().Expression == child && !ast.IsPrefixUnaryExpression(child) &&
			refusesOrigin.Test(nodeText(parent.AsIfStatement().ThenStatement)) {
			return false
		}
		statement = child
	}
	return credentialsAllowed.Test(nodeText(statement))
}

// /re/.test(origin), allowed.test(req.headers.origin) where const allowed = /re/ or new RegExp(url).
func checkTestCall(call *ast.Node, context *model.SecurityRuleContext) {
	method, _ := secexposure.MethodName(call)
	if method != "test" || len(tsx.Arguments(call)) != 1 {
		return
	}
	callee := unwrap(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !isRequestOrigin(astkit.Argument(call, 0), context) {
		return
	}
	receiver := unwrap(callee.Expression())
	pattern := receiver
	if !ast.IsRegularExpressionLiteral(receiver) {
		pattern = constInitializer(receiver, context)
	}
	if pattern != nil && (isFlawedRegexLiteral(pattern) || isUnescapedDynamicPattern(pattern)) {
		var details *rule.Object
		if (ast.IsRegularExpressionLiteral(pattern) || addressName.Test(nodeText(pattern))) && grantsCredentials(call) && !underEnvironmentCondition(call) {
			details = confirmedOriginPattern()
		}
		context.Report(pattern, corsOriginRegexRuleId, corsOriginRegexMessage, "", details)
	}
}
