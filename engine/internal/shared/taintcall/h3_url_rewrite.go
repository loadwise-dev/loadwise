// Port of lib/security/taint/h3-url-rewrite.ts.
// An h3 request URL can stop describing the request once a local URL is fully replaced.
// A host setter alone may preserve its previous port.
package taintcall

import (
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func writesFixedHref(statement *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	assignment := securitybindings.StripExpression(tsx.Unreparse(statement.Expression()))
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	field := securitybindings.StripExpression(tsx.Unreparse(assignment.AsBinaryExpression().Left))
	if !ast.IsPropertyAccessExpression(field) && !ast.IsElementAccessExpression(field) {
		return false
	}
	receiver := securitybindings.StripExpression(tsx.Unreparse(field.Expression()))
	if !ast.IsIdentifier(receiver) || typeChecker.GetSymbolAtLocation(receiver) != symbol {
		return false
	}
	if name, hasName := coresyntaxast.StaticMemberName(field); !hasName || name != "href" {
		return false
	}
	value := securitybindings.StripExpression(tsx.Unreparse(assignment.AsBinaryExpression().Right))
	if !ast.IsStringLiteralLike(value) {
		return false
	}
	return isHttpUrlWithHost(value.Text())
}

func readsTarget(node *ast.Node, use *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if node == use {
		return false
	}
	if ast.IsIdentifier(node) && node.Text() == use.Text() && typeChecker.GetSymbolAtLocation(node) == symbol {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return readsTarget(child, use, symbol, typeChecker) })
}

func capturesTarget(node *ast.Node, use *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if ast.IsFunctionLike(node) {
		return readsTarget(node, use, symbol, typeChecker)
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return capturesTarget(child, use, symbol, typeChecker) })
}

type localBlockResult struct {
	statement *ast.Node
	block     *ast.Node
}

func localBlock(declaration *ast.Node, use *ast.Node) *localBlockResult {
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || len(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	block := tsx.Parent(statement)
	if ast.IsBlock(block) &&
		statement.End() < use.Pos() &&
		use.End() <= block.End() &&
		tsx.FindAncestor(use, ast.IsFunctionLike) == tsx.FindAncestor(declaration, ast.IsFunctionLike) {
		return &localBlockResult{statement: statement, block: block}
	}
	return nil
}

// HasFixedH3Url keeps the proof local. A conditional replacement, an alias escape or a second use in the
// observing statement can leave the old destination in effect.
func HasFixedH3Url(expression *ast.Node, source *ast.Node, typeChecker *checker.Checker) bool {
	if source == nil {
		return false
	}
	use := securitybindings.StripExpression(tsx.Unreparse(expression))
	if !ast.IsIdentifier(use) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(use)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		securitybindings.StripExpression(tsx.Unreparse(declaration.Initializer())) != source {
		return false
	}

	scope := localBlock(declaration, use)
	if scope == nil || capturesTarget(scope.block, use, symbol, typeChecker) {
		return false
	}

	fixed := false
	for _, next := range tsx.Statements(scope.block) {
		if next.End() <= scope.statement.End() {
			continue
		}
		if next.End() >= use.End() {
			return fixed && !readsTarget(next, use, symbol, typeChecker)
		}
		if writesFixedHref(next, symbol, typeChecker) {
			fixed = true
		} else if readsTarget(next, use, symbol, typeChecker) {
			return false
		}
	}
	return false
}

// isHttpUrlWithHost is `URL.canParse(text)` followed by `new URL(text)` with `hostname !== ”` and an http or https
// protocol. An http(s) URL is special, so a successful parse has a non-empty host: the check is whether the WHATWG URL
// parser accepts the text as an http(s) URL. Go's net/url differs from the WHATWG parser, so the authority is parsed
// here (TODO(F-scan-program): a jskit URL parser; this covers scheme, authority, host and port only).
func isHttpUrlWithHost(text string) bool {
	text = strings.TrimFunc(text, func(character rune) bool { return character <= 0x20 })
	text = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(text)
	colon := strings.IndexByte(text, ':')
	if colon <= 0 {
		return false
	}
	scheme := strings.ToLower(text[:colon])
	if scheme != "http" && scheme != "https" {
		return false
	}
	for index := 0; index < len(scheme); index++ {
		if scheme[index] < 'a' || scheme[index] > 'z' {
			return false
		}
	}
	rest := strings.TrimLeft(text[colon+1:], "/\\")
	if end := strings.IndexAny(rest, "/\\?#"); end >= 0 {
		rest = rest[:end]
	}
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		rest = rest[at+1:]
	}
	host, port, ok := splitHostAndPort(rest)
	if !ok || host == "" || !validPort(port) {
		return false
	}
	if strings.HasPrefix(host, "[") {
		return validIPv6Literal(host)
	}
	return validDomainHost(host)
}

func splitHostAndPort(authority string) (host string, port string, ok bool) {
	if strings.HasPrefix(authority, "[") {
		closing := strings.IndexByte(authority, ']')
		if closing < 0 {
			return "", "", false
		}
		host = authority[:closing+1]
		remainder := authority[closing+1:]
		if remainder == "" {
			return host, "", true
		}
		if remainder[0] != ':' {
			return "", "", false
		}
		return host, remainder[1:], true
	}
	if colon := strings.IndexByte(authority, ':'); colon >= 0 {
		return authority[:colon], authority[colon+1:], true
	}
	return authority, "", true
}

const maxPort = 65535

func validPort(port string) bool {
	if port == "" {
		return true
	}
	for index := 0; index < len(port); index++ {
		if port[index] < '0' || port[index] > '9' {
			return false
		}
	}
	significant := strings.TrimLeft(port, "0")
	if significant == "" {
		return true
	}
	value, err := strconv.ParseUint(significant, 10, 32)
	return err == nil && value <= maxPort
}

func validIPv6Literal(host string) bool {
	inner := host[1 : len(host)-1]
	if inner == "" || !strings.Contains(inner, ":") {
		return false
	}
	for _, character := range inner {
		isHex := (character >= '0' && character <= '9') || (character >= 'a' && character <= 'f') || (character >= 'A' && character <= 'F')
		if !isHex && character != ':' && character != '.' {
			return false
		}
	}
	return true
}

const forbiddenDomainCodePoints = " #%/:<>?@[\\]^|\x7f"

func validDomainHost(host string) bool {
	decoded, err := url.PathUnescape(host)
	if err != nil || !utf8.ValidString(decoded) || decoded == "" {
		return false
	}
	for _, character := range decoded {
		if character <= 0x1f || strings.ContainsRune(forbiddenDomainCodePoints, character) {
			return false
		}
	}
	return !endsInANumber(decoded) || validIPv4(decoded)
}

func endsInANumber(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" {
		if len(parts) == 1 {
			return false
		}
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if last != "" && strings.Trim(last, "0123456789") == "" {
		return true
	}
	_, ok := parseIPv4Number(last)
	return ok
}

func parseIPv4Number(part string) (uint64, bool) {
	if part == "" {
		return 0, false
	}
	radix := 10
	if len(part) >= 2 && (part[:2] == "0x" || part[:2] == "0X") {
		part = part[2:]
		radix = 16
	} else if len(part) >= 2 && part[0] == '0' {
		part = part[1:]
		radix = 8
	}
	if part == "" {
		return 0, true
	}
	value, err := strconv.ParseUint(part, radix, 64)
	return value, err == nil
}

func validIPv4(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return false
	}
	numbers := make([]uint64, len(parts))
	for index, part := range parts {
		number, ok := parseIPv4Number(part)
		if !ok {
			return false
		}
		numbers[index] = number
	}
	for _, number := range numbers[:len(numbers)-1] {
		if number > 255 {
			return false
		}
	}
	limit := uint64(1) << (8 * uint(5-len(numbers)))
	return numbers[len(numbers)-1] < limit
}
