package taintpath

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Values that cannot carry injectable text (design section 2.4).

// numericFunctions: functions whose result is a number or boolean for every input.
var numericFunctions = []string{"Number", "parseInt", "parseFloat", "BigInt", "Boolean"}

var rfc4515RequiredEscapes = []string{"\\", "*", "(", ")"}

// IsNumericCall is isNumericCall. A name that a project declaration shadows (`const parseInt = (v) => v`) is not the
// built-in and earns no credit.
func IsNumericCall(call *ast.Node, typeChecker *checker.Checker) bool {
	return IsNumericFunction(call.Expression(), typeChecker)
}

// IsNumericFunction is isNumericFunction: `Number`, `parseInt`, `Math.round` and the other built-ins `IsNumericCall`
// accepts, called or passed as a callback.
func IsNumericFunction(expression *ast.Node, typeChecker *checker.Checker) bool {
	callee := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsIdentifier(callee) {
		return slices.Contains(numericFunctions, callee.Text()) && IsBuiltinReference(callee, typeChecker)
	}
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(callee.Expression()) {
		return false
	}
	receiver := callee.Expression()
	numberMethod := receiver.Text() == "Number" && (callee.Name().Text() == "parseInt" || callee.Name().Text() == "parseFloat")
	return (receiver.Text() == "Math" || numberMethod) && IsBuiltinReference(receiver, typeChecker)
}

func isDate(typeAtNode *checker.Type) bool {
	symbol := typeAtNode.Symbol()
	return symbol != nil && symbol.Name == "Date"
}

func scalarOnly(typeAtNode *checker.Type) bool {
	if typeAtNode.IsUnion() {
		return !slices.ContainsFunc(typeAtNode.Types(), func(member *checker.Type) bool { return !scalarOnly(member) })
	}
	const scalarFlags = checker.TypeFlagsNumberLike | checker.TypeFlagsBigIntLike | checker.TypeFlagsBooleanLike |
		checker.TypeFlagsEnumLike | checker.TypeFlagsNull | checker.TypeFlagsUndefined
	if typeAtNode.Flags()&scalarFlags != 0 {
		return true
	}
	return typeAtNode.Flags()&checker.TypeFlagsStringLiteral != 0 || isDate(typeAtNode)
}

// IsPrunedType is isPrunedType: a resolved number, bigint, boolean, enum, Date or string-literal union. any, unknown
// and unresolved types never prune, so missing packages can only remove pruning, never add it.
func IsPrunedType(node *ast.Node, typeChecker *checker.Checker) bool {
	typeAtNode := typeChecker.GetTypeAtLocation(node)
	if typeAtNode.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsNever) != 0 {
		return false
	}
	if typeAtNode.IsUnion() && !slices.ContainsFunc(typeAtNode.Types(), func(member *checker.Type) bool {
		return member.Flags()&(checker.TypeFlagsNull|checker.TypeFlagsUndefined) == 0
	}) {
		return false
	}
	return scalarOnly(typeAtNode)
}

// IsGuarded is isGuarded: the subject passed a guard that pins its value before `use`, and is not
// reassigned. sinkKind "" is the TS `undefined`.
func IsGuarded(subject *ast.Node, use *ast.Node, typeChecker *checker.Checker, sinkKind model.SinkKind) bool {
	return IsGuardedUse(subject, use, typeChecker, sinkKind == model.SinkKindPath, sinkKind)
}

// StringIsSafe is stringIsSafe: sink kinds where a string can do no harm, only an object (`{ "$ne": null }`).
func StringIsSafe(sinkKind model.SinkKind) bool {
	return sinkKind == model.SinkKindNosql
}

// CouldBeString is couldBeString.
func CouldBeString(node *ast.Node, typeChecker *checker.Checker) bool {
	typeAtNode := typeChecker.GetTypeAtLocation(node)
	const stringFlags = checker.TypeFlagsStringLike | checker.TypeFlagsAny | checker.TypeFlagsUnknown
	members := []*checker.Type{typeAtNode}
	if typeAtNode.IsUnion() {
		members = typeAtNode.Types()
	}
	return slices.ContainsFunc(members, func(member *checker.Type) bool { return member.Flags()&stringFlags != 0 })
}

// requiredRegexMetacharacters is `[...'.*+?^${}()|[]\\']`. Every one is ASCII, so the byte-wise scan below agrees with
// the TS UTF-16 scan on whether each is covered.
const requiredRegexMetacharacters = ".*+?^${}()|[]\\"

func hasAllRegexMetacharacters(literalText string) bool {
	lastSlash := strings.LastIndex(literalText, "/")
	if lastSlash <= 1 {
		return false
	}
	body := literalText[1:lastSlash]
	flags := literalText[lastSlash+1:]
	if !strings.Contains(flags, "g") || strings.Contains(flags, "y") || !strings.HasPrefix(body, "[") || !strings.HasSuffix(body, "]") {
		return false
	}
	// `body.slice(1, -1)` of "[" alone would be empty; HasPrefix and HasSuffix both hold for the one-byte "[" body only
	// when it is also "]", which it is not, so the slice below is always in range.
	inner := body[1 : len(body)-1]
	if inner == "" || strings.HasPrefix(inner, "^") {
		return false
	}
	covered := map[byte]bool{}
	for index := 0; index < len(inner); {
		character := inner[index]
		if character == '\\' {
			if index+1 >= len(inner) {
				return false
			}
			covered[inner[index+1]] = true
			index += 2
			continue
		}
		if character == ']' {
			return false
		}
		if character == '-' && index > 0 && index+1 < len(inner) {
			return false
		}
		covered[character] = true
		index++
	}
	for index := 0; index < len(requiredRegexMetacharacters); index++ {
		if !covered[requiredRegexMetacharacters[index]] {
			return false
		}
	}
	return true
}

// IsRegexEscape is isRegexEscape: recognize `RegExp.escape(...)` and full metacharacter `.replace()` / `.replaceAll()`
// escapes without evaluating a regex from source under review.
func IsRegexEscape(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	arguments := callArguments(call)
	if callee.Name().Text() == "escape" &&
		ast.IsIdentifier(callee.Expression()) &&
		callee.Expression().Text() == "RegExp" &&
		len(arguments) >= 1 &&
		IsBuiltinReference(callee.Expression(), typeChecker) {
		return true
	}
	if callee.Name().Text() != "replace" && callee.Name().Text() != "replaceAll" {
		return false
	}
	if len(arguments) < 2 {
		return false
	}
	pattern := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	replacement := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
	return ast.IsRegularExpressionLiteral(pattern) &&
		hasAllRegexMetacharacters(pattern.Text()) &&
		ast.IsStringLiteralLike(replacement) &&
		replacement.Text() == "\\$&" &&
		CouldBeString(callee.Expression(), typeChecker)
}

var (
	rfc4515CharClass = jsre.MustCompile(`^\/\[((?:\\.|[^\]\\])+)\]\/([dgimsuv]*)$`, "")
	nulEscape        = jsre.MustCompile(`\\(?:0(?!\d)|x00|u0000)`, "")
	nulCodePoint     = jsre.MustCompile(`\\u\{0+\}`, "")
	unicodeFlags     = jsre.MustCompile(`[uv]`, "")
	hexEscapes       = jsre.MustCompile(`^(?:\\[\da-fA-F]{2})*$`, "")
)

// isRfc4515CharClass: recognize RFC 4515 LDAP filter escaping: global .replace() covering \, *, (, ), and NUL
// (\0/\x00/\u0000), or ldap-escape's `filter` helper (distinct from `dn` escaping).
func isRfc4515CharClass(patternText string) bool {
	match := rfc4515CharClass.Exec(patternText)
	if match == nil {
		return false
	}
	body, _ := match.Group(1)
	flags, _ := match.Group(2)
	if !strings.Contains(flags, "g") {
		return false
	}
	if strings.Contains(flags, "v") && (strings.Contains(body, "&&") || strings.Contains(body, "--")) {
		return false
	}
	if strings.HasPrefix(body, "^") {
		return false
	}
	unescaped := strings.ReplaceAll(body, "\\\\", "\u0001")
	hasNul := nulEscape.Test(unescaped) || (unicodeFlags.Test(flags) && nulCodePoint.Test(unescaped))
	if !hasNul {
		return false
	}
	return !slices.ContainsFunc(rfc4515RequiredEscapes, func(character string) bool {
		if character == "\\" {
			return !strings.Contains(body, "\\\\")
		}
		return !strings.Contains(unescaped, character)
	})
}

func isLdapEscapeModuleMember(expression *ast.Node, member string, typeChecker *checker.Checker) bool {
	node := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsIdentifier(node) {
		binding := securitybindings.ImportedFrom(node, typeChecker)
		return binding != nil && binding.Module == "ldap-escape" && binding.Exported != nil && *binding.Exported == member
	}
	if ast.IsPropertyAccessExpression(node) && node.Name().Text() == member && ast.IsIdentifier(node.Expression()) {
		binding := securitybindings.ImportedFrom(node.Expression(), typeChecker)
		return binding != nil && binding.Module == "ldap-escape" && binding.Exported != nil &&
			(*binding.Exported == "*" || *binding.Exported == "default")
	}
	return false
}

// IsLdapFilterTag is isLdapFilterTag.
func IsLdapFilterTag(tag *ast.Node, typeChecker *checker.Checker) bool {
	return isLdapEscapeModuleMember(tag, "filter", typeChecker)
}

// methodReceiver is the receiver of `receiver.method(...expected)` when the arguments are exactly the expected literal
// values (an int expects a numeric literal, a string a string literal), or nil (undefined). expected holds string or
// int values.
func methodReceiver(node *ast.Node, method string, expected []any) *ast.Node {
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) ||
		node.Expression().Name().Text() != method {
		return nil
	}
	arguments := callArguments(node)
	if len(arguments) != len(expected) {
		return nil
	}
	for index, value := range expected {
		argument := arguments[index]
		switch want := value.(type) {
		case int:
			if !ast.IsNumericLiteral(argument) {
				return nil
			}
			parsed, err := strconv.ParseFloat(argument.Text(), 64)
			if err != nil || parsed != float64(want) {
				return nil
			}
		case string:
			if !ast.IsStringLiteralLike(argument) || argument.Text() != want {
				return nil
			}
		}
	}
	return node.Expression().Expression()
}

// encodesFilterCharacter: only recognize a backslash plus two hex digits derived from the matched character.
func encodesFilterCharacter(replacement *ast.Node) bool {
	if !ast.IsArrowFunction(replacement) && !ast.IsFunctionExpression(replacement) {
		return false
	}
	if modifiers := replacement.Modifiers(); modifiers != nil && len(modifiers.Nodes) > 0 {
		return false
	}
	if ast.IsFunctionExpression(replacement) && replacement.AsFunctionExpression().AsteriskToken != nil {
		return false
	}
	parameters := tsx.Parameters(replacement)
	if len(parameters) != 1 {
		return false
	}
	parameter := parameters[0]
	if !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	body := replacement.Body()
	result := body
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) == 1 && ast.IsReturnStatement(statements[0]) {
			result = statements[0].Expression()
		} else {
			result = nil
		}
	}
	if result == nil || !ast.IsBinaryExpression(result) {
		return false
	}
	binary := result.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindPlusToken || !ast.IsStringLiteralLike(binary.Left) || binary.Left.Text() != "\\" {
		return false
	}
	digits := methodReceiver(binary.Right, "padStart", []any{2, "0"})
	var code, character *ast.Node
	if digits != nil {
		code = methodReceiver(digits, "toString", []any{16})
	}
	if code != nil {
		character = methodReceiver(code, "charCodeAt", []any{0})
	}
	return character != nil && ast.IsIdentifier(character) && character.Text() == parameter.Name().Text()
}

// IsLdapFilterEscape is isLdapFilterEscape.
func IsLdapFilterEscape(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if isLdapEscapeModuleMember(callee, "filter", typeChecker) {
		return true
	}
	if !ast.IsPropertyAccessExpression(callee) || (callee.Name().Text() != "replace" && callee.Name().Text() != "replaceAll") {
		return false
	}
	arguments := callArguments(call)
	if len(arguments) < 2 {
		return false
	}
	pattern := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	replacement := ast.SkipOuterExpressions(arguments[1], ast.OEKAll)
	return ast.IsRegularExpressionLiteral(pattern) &&
		isRfc4515CharClass(pattern.Text()) &&
		((ast.IsStringLiteralLike(replacement) && hexEscapes.Test(replacement.Text())) || encodesFilterCharacter(replacement)) &&
		CouldBeString(callee.Expression(), typeChecker)
}
