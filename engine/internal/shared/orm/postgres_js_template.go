// Port of lib/performance/datastores/postgres-js.ts.
// The file is not named postgres_js.go: the _js suffix is a GOOS build constraint that would exclude it.

package orm

import (
	"strconv"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/collectionsdatastores"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormcartesian2"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/ormresolverssql"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontextunit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// POSTGRES_PACKAGES of postgres-js.ts; postgres-js-paging.ts declares the same name.
var postgresJsPackages = []string{"postgres"}

// SQL_TYPES of postgres-js.ts; postgres-js-paging.ts declares the same name.
var postgresJsSqlTypes = []string{"Sql", "TransactionSql", "ReservedSql"}

// The patterns have no `\s \d \w \b .` outside jsre, so jsre keeps their JavaScript meaning.
var orderedQuery = jsre.MustCompile(`\border\s+by\b`, "i")
var joinSql = jsre.MustCompile(`\bjoin\b|\bfrom\s+[a-z_][a-z0-9_$]*(?:\s+(?:as\s+)?[a-z_][a-z0-9_$]*)?\s*,`, "i")
var orSql = jsre.MustCompile(`\bor\b`, "i")

// An equality on a key column already reads one row when there is no join or OR branch.
var keyEquality = jsre.MustCompile(`\b(?:where|and)\s+(?:\w+\.)?id\s*=(?!\s*(?:any|some|all)\b)`, "i")
var groupedKeyEquality = jsre.MustCompile(`\bwhere\s+\(\s*(?:\w+\.)?id\s*=(?!\s*(?:any|some|all)\b)`, "i")

const boundScalarFlags = checker.TypeFlagsStringLike |
	checker.TypeFlagsNumberLike |
	checker.TypeFlagsBooleanLike |
	checker.TypeFlagsBigIntLike |
	checker.TypeFlagsNull

type packageTypeCheck = func(node *ast.Node, packages []string, typeNames []string) bool

var packageTypeChecks = rule.NewKey[packageTypeCheck]("O-perf-orm.isPackageType")

// isPackageType is context.isPackageType(node, packages, typeNames?) of PerformanceRuleContext: a nil typeNames is the
// omitted argument.
func isPackageType(context *rule.Context, node *ast.Node, packages []string, typeNames []string) bool {
	check := packageTypeChecks.InFile(context, func() packageTypeCheck {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(tsx.Unreparse(node), packages, typeNames)
}

func isBoundScalar(typ *checker.Type, context *rule.Context) bool {
	if typ.IsUnion() {
		for _, part := range typ.Types() {
			if !isBoundScalar(part, context) {
				return false
			}
		}
		return true
	}
	if typ.Flags()&checker.TypeFlagsIntersection != 0 {
		for _, part := range typ.Types() {
			if isBoundScalar(part, context) {
				return true
			}
		}
		return false
	}
	if typ.Flags()&boundScalarFlags != 0 {
		return true
	}
	symbol := typ.Symbol()
	if symbol == nil || symbol.Name != "Date" {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

func hasOpaqueArrayElement(typ *checker.Type, context *rule.Context) bool {
	if !checker.IsTupleType(typ) && !context.Checker.IsArrayType(typ) {
		return false
	}
	elements := context.Checker.GetTypeArguments(typ)
	if len(elements) == 0 {
		return true
	}
	for _, element := range elements {
		if !isBoundScalar(element, context) {
			return true
		}
	}
	return false
}

func changesSql(typ *checker.Type, context *rule.Context) bool {
	if typ.Flags()&(checker.TypeFlagsUnion|checker.TypeFlagsIntersection) != 0 {
		parts := typ.Types()
		if len(parts) == 0 {
			return true
		}
		for _, part := range parts {
			if changesSql(part, context) {
				return true
			}
		}
		return false
	}
	return perfanalysis.TypeFromPackage(typ, postgresJsPackages, nil) || hasOpaqueArrayElement(typ, context)
}

func isSingleRowEquality(statement string) bool {
	outer := ormresolverssql.MaskOuterSql(statement)
	if joinSql.Test(outer) || orSql.Test(outer) {
		return false
	}
	if keyEquality.Test(outer) {
		return true
	}
	masked := ormresolverssql.MaskSqlLiteralsAndComments(statement)
	return !joinSql.Test(masked) && !orSql.Test(masked) && groupedKeyEquality.Test(masked)
}

// The statement with `$1`, `$2`... in place of interpolated values. A fragment, helper or nested
// query (anything typed by postgres.js itself) changes the SQL, so the text is unknown (ok is false).
func postgresJsQueryText(node *ast.Node, context *rule.Context) (text string, ok bool) {
	template := tsx.Unreparse(node.AsTaggedTemplateExpression().Template)
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		return template.Text(), true
	}
	expression := template.AsTemplateExpression()
	text = expression.Head.Text()
	for index, span := range expression.TemplateSpans.Nodes {
		spanNode := span.AsTemplateSpan()
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(spanNode.Expression))
		if ast.IsTaggedTemplateExpression(value) || isPackageType(context, value, postgresJsPackages, nil) {
			return "", false
		}
		// postgres.js expands arrays of query fragments into SQL but binds ordinary scalar arrays.
		typ := context.Checker.GetTypeAtLocation(value)
		if changesSql(typ, context) {
			return "", false
		}
		text += "$" + strconv.Itoa(index+1) + spanNode.Literal.Text()
	}
	return text, true
}

func CheckPostgresJsTemplate(context *rule.Context, node *ast.Node) {
	awaited := queryloopsquery.AwaitedResult(node)
	if awaited == nil {
		return
	}
	var indexed *ast.Node
	if read := queryloopsquery.FirstElementRead(awaited); read != nil {
		indexed = read.AsElementAccessExpression().ArgumentExpression
	}
	var destructured *ast.Node
	if indexed == nil {
		destructured = ormcartesian2.DestructuredFirst(awaited)
	}
	reads := collectionsdatastores.RowReads{
		Count:      collectionsdatastores.DirectRowCount(awaited),
		First:      indexed,
		ClientSide: queryloopsquery.ClientSideQuery(awaited, context.Checker),
	}
	if reads.Count == nil && reads.First == nil && destructured == nil && reads.ClientSide == nil {
		return
	}
	statement, known := postgresJsQueryText(node, context)
	if !known || !isPackageType(context, node.AsTaggedTemplateExpression().Tag, postgresJsPackages, postgresJsSqlTypes) {
		return
	}
	// `const [row] = await sql`...`` is postgres.js's usual single-row read; only an ordered query is
	// clearly picking one row out of many.
	if destructured != nil && orderedQuery.Test(statement) {
		reads.First = destructured
	}
	if isSingleRowEquality(statement) {
		reads.First = nil
	}
	collectionsdatastores.ReportRowReads(statement, nil, reads, context)
}
