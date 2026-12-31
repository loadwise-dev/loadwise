package polyglot

import (
	"go/ast"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
)

const (
	injectedMethodReason  = "A dependency injection framework calls this method and supplies each parameter by its type, so no call site can mix them up."
	emptyGoFunctionReason = "This function only returns fixed values, or nothing, and reads none of its parameters. Grouping them would not make it clearer: a stub takes its list from the function it stands in for."
	frappeCallbackReason  = "Frappe calls this function with a fixed list of arguments, so their number and order are not this function's to change."
)

// annotatedDeclaration is the rest of a declaration after an annotation. An earlier member, such as the injected field in
// `@Inject Store store;`, ends with one of the excluded characters, so its annotation does not count for the next one.
const annotatedDeclaration = `(?:\((?:"[^"]*"|[^()"])*\)|[^;{}()])*\z`

var (
	// Dagger, Guice and Spring call an annotated method themselves. An annotation starts its line, so one named in a
	// comment does not count.
	injectionAnnotation = regexp.MustCompile(`(?m)^\s*(?:@[\w.]+(?:\([^()]*\))?\s+)*@(?:[\w.]+\.)?(?:Provides|Bean|Inject)\b` + annotatedDeclaration)
	// A CDI producer takes no argument. JAX-RS has an annotation of the same name that lists media types.
	producerAnnotation = regexp.MustCompile(`(?m)^\s*@Produces\b\s*[^\s();{}]` + annotatedDeclaration)
	javaMethodName     = regexp.MustCompile(`(\w+)\s*$`)
	frappeImport       = regexp.MustCompile(`(?m)^\s*(?:import|from)\s+frappe\b`)
	// The list functions of a web page and of a link field. A function that adds parameters of its own can regroup those.
	frappeParameters = regexp.MustCompile(`^\(\s*doctype\s*,\s*txt\s*,\s*(?:searchfield\s*,\s*start\s*,\s*page_len|filters\s*,\s*limit_start\s*,\s*limit_page_length)\b[^,()]*(?:,\s*(?:order_by|filters|as_dict|reference_doctype|ignore_user_permissions|\*\*\w+)\b[^,()]*)*,?\s*\)`)
)

// injectedByFramework is for a Java method that a container calls. A method the file also calls by hand stays visible.
func injectedByFramework(before, after string) bool {
	declaration := linesOfDeclaration(before)
	annotated := injectionAnnotation.MatchString(declaration) ||
		producerAnnotation.MatchString(declaration) && strings.Contains(before, ".enterprise.inject.Produces")
	if !annotated {
		return false
	}
	name := javaMethodName.FindStringSubmatch(lastLine(before))
	if name == nil {
		return false
	}
	call := maintanalysis.IdentifierPattern(`\b` + regexp.QuoteMeta(name[1]) + `\s*\(`)
	return len(call.FindAllStringIndex(before+after, 2)) == 1
}

// isEmptyGoFunction is for a stub such as the one a build without a paid feature has: a body that is empty or returns
// only fixed values. `after` starts at the parameters, so only this function is parsed, up to the first closing brace
// that starts a line.
func isEmptyGoFunction(after string) bool {
	if end := strings.Index(after, "\n}"); end >= 0 {
		after = after[:end+len("\n}")]
	}
	parsed := parsedGo("package stub\nfunc stub" + after)
	if parsed == nil || len(parsed.Decls) == 0 {
		return false
	}
	function, isFunction := parsed.Decls[0].(*ast.FuncDecl)
	return isFunction && function.Body != nil && returnsOnlyFixedValues(function.Body.List)
}

func returnsOnlyFixedValues(statements []ast.Stmt) bool {
	if len(statements) == 0 {
		return true
	}
	result, isReturn := statements[0].(*ast.ReturnStmt)
	return len(statements) == 1 && isReturn && len(result.Results) > 0 &&
		!slices.ContainsFunc(result.Results, func(value ast.Expr) bool { return !isFixedValue(value) })
}

// isFixedValue is a literal, `nil`, `true`, `false`, an empty composite or an error made from a literal.
func isFixedValue(value ast.Expr) bool {
	switch fixed := value.(type) {
	case *ast.BasicLit:
		return true
	case *ast.Ident:
		return fixed.Name == "nil" || fixed.Name == "true" || fixed.Name == "false"
	case *ast.CompositeLit:
		return len(fixed.Elts) == 0
	case *ast.CallExpr:
		return makesGoError(fixed.Fun) &&
			!slices.ContainsFunc(fixed.Args, func(argument ast.Expr) bool { _, literal := argument.(*ast.BasicLit); return !literal })
	}
	return false
}

// makesGoError is `errors.New` or `fmt.Errorf`. Another package's `New` can build a real value.
func makesGoError(called ast.Expr) bool {
	selector, isSelector := called.(*ast.SelectorExpr)
	if !isSelector {
		return false
	}
	switch goNameOf(selector.X) + "." + selector.Sel.Name {
	case "errors.New", "fmt.Errorf":
		return true
	}
	return false
}

func isFrappeCallback(before, after string) bool {
	return frappeParameters.MatchString(after) && frappeImport.MatchString(before)
}
