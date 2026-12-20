// Port of lib/security/auth-crypto/mount-paths.ts.
package secexposure

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var wholeApplicationPaths = map[string]bool{"/": true, "*": true, "/*": true}

// DynamicPath is a mount path computed at run time: no path-scoped limiter is known to cover the routes below it. A
// limiter on a literal path such as `app.use('/health', limiter)` limits only that path, so it cannot stand in for the
// whole app.
const DynamicPath = "\x00dynamic"

// UsePathOf is usePathOf: the path of `app.use(path, ...)`: its text when it is a literal or a string constant,
// DynamicPath when it is another string, and ok false (TS undefined) without a path or for one that covers the whole
// application.
func UsePathOf(call *ast.Node, typeChecker *checker.Checker) (path string, ok bool) {
	arguments := tsx.Arguments(call)
	var first *ast.Node
	if len(arguments) > 0 {
		first = sharedmisc.UnwrapExpression(arguments[0])
	}
	if first == nil || len(arguments) < 2 {
		return "", false
	}
	known := func(text string) (string, bool) {
		if wholeApplicationPaths[text] {
			return "", false
		}
		return text, true
	}
	if ast.IsStringLiteralLike(first) {
		return known(first.Text())
	}
	if ast.IsTemplateExpression(first) {
		return DynamicPath, true
	}
	if ast.IsBinaryExpression(first) && first.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		return DynamicPath, true
	}
	firstType := typeChecker.GetTypeAtLocation(first)
	if firstType.Flags()&checker.TypeFlagsStringLiteral != 0 {
		if value, isString := firstType.AsLiteralType().Value().(string); isString {
			return known(value)
		}
	}
	if firstType.Flags()&checker.TypeFlagsStringLike != 0 {
		return DynamicPath, true
	}
	return "", false
}

// A limiter on `/api/auth` covers `/api/auth` and every path below it, not `/api/authors`.
func prefixCovers(prefix string, path string) bool {
	base := strings.TrimSuffix(prefix, "/")
	return path == base || strings.HasPrefix(path, base+"/")
}

// PrefixLimited is prefixLimited: a path-scoped limiter on an app or router covers the route path, given relative to
// that app or router.
func PrefixLimited(prefix string, path string) bool {
	return !strings.Contains(path, DynamicPath) && prefixCovers(prefix, path)
}

// JoinedPath is joinedPath.
func JoinedPath(mountPath string, path string) string {
	if mountPath == "" {
		return path
	}
	if path == "" {
		return mountPath
	}
	return strings.TrimSuffix(mountPath, "/") + "/" + strings.TrimPrefix(path, "/")
}
