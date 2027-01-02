package perfanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Prisma8Query describes the terminal operation, not a query builder step.
// A built SQL plan and an unconsumed thenable do not issue a query.
type Prisma8Query struct {
	Operation, Model                  string
	Client, Filter, Projection, Limit *ast.Node
	Collection                        *ast.Node
	Runs, Locked, Windowed            bool
}

// Use the member's declaration so subclasses inherit Prisma identity while
// local overrides and same-named in-memory collections do not.
func prisma8Member(name *ast.Node, typeChecker *checker.Checker) (owner, pkg string) {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", ""
	}
	parent := tsx.Parent(symbol.Declarations[0])
	if (!ast.IsClassDeclaration(parent) && !ast.IsInterfaceDeclaration(parent)) || parent.Name() == nil {
		return "", ""
	}
	for _, declaration := range symbol.Declarations[1:] {
		if tsx.Parent(declaration) != parent {
			return "", ""
		}
	}
	file := tspath.NormalizeSlashes(ast.GetSourceFileOfNode(parent).FileName())
	const prefix = "/node_modules/"
	index := strings.LastIndex(file, prefix)
	if index < 0 {
		return "", ""
	}
	relative, prisma := strings.CutPrefix(file[index+len(prefix):], "@prisma/")
	if !prisma {
		return "", ""
	}
	pkg, _, _ = strings.Cut(relative, "/")
	return parent.Name().Text(), pkg
}

func Prisma8Transaction(call *ast.Node, typeChecker *checker.Checker) bool {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "transaction" {
		return false
	}
	owner, pkg := prisma8Member(access.Name(), typeChecker)
	return (pkg == "orm-postgres" && (owner == "PostgresRuntimeBoundMembers" || owner == "PostgresTransactionContext")) ||
		(pkg == "orm-sqlite" && (owner == "SqliteClient" || owner == "SqliteTransactionContext")) ||
		(pkg == "orm-mysql" && (owner == "MysqlClient" || owner == "MysqlTransactionContext"))
}

func prisma8Consumes(expression *ast.Node, typeChecker *checker.Checker) bool {
	if queryloopsquery.ConsumesLazyQuery(expression, typeChecker) || forAwaitCursor(expression) {
		return true
	}
	if chained := queryloopsquery.ChainedMethod(expression); chained != nil {
		switch tsx.Unreparse(chained.Expression()).Name().Text() {
		case "toArray", "then", "catch", "finally", "first", "firstOrThrow":
			return true
		}
	}
	return false
}

// A full path walk costs more than resolving a handful of calls in a large
// program. Amortize it across eligible calls, including in sparse shards.
const prismaFilesPerCall = 128

type prismaDeclarationProbe struct {
	remaining int
	checked   bool
	found     bool
}

var prisma8SQLDeclarations = rule.NewKey[*prismaDeclarationProbe]("perfanalysis.prisma8SQLDeclarations")

// prisma8Member requires a declaration in this package. Check the actual
// program, including transitive dependencies, without consulting the disk.
func mayHavePrisma8SQL(program *rule.Program) bool {
	probe := prisma8SQLDeclarations.InProgram(program, func() *prismaDeclarationProbe {
		return &prismaDeclarationProbe{remaining: len(program.TS.SourceFiles()) / prismaFilesPerCall}
	})
	if probe.remaining > 0 {
		probe.remaining--
		return true
	}
	if !probe.checked {
		probe.checked = true
		for _, file := range program.TS.SourceFiles() {
			if strings.Contains(tspath.NormalizeSlashes(file.FileName()), "/node_modules/@prisma/orm-family-sql") {
				probe.found = true
				break
			}
		}
	}
	return probe.found
}

func Prisma8Call(call *ast.Node, typeChecker *checker.Checker) (Prisma8Query, bool) {
	return prisma8Call(call, typeChecker, nil)
}

// Prisma8CallInContext can skip symbol resolution when the program is known.
func Prisma8CallInContext(call *ast.Node, context *rule.Context) (Prisma8Query, bool) {
	return prisma8Call(call, context.Checker, context.Program)
}

func prisma8Call(call *ast.Node, typeChecker *checker.Checker, program *rule.Program) (Prisma8Query, bool) {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return Prisma8Query{}, false
	}
	operation := access.Name().Text()
	expected := "CollectionBase"
	switch operation {
	case "all", "first", "firstOrThrow", "aggregate", "create", "createAll", "createAndCount", "deleteFirst", "deleteAll", "deleteAndCount", "updateFirst", "updateAll", "updateAndCount", "upsert":
	case "query", "execute":
		expected = "RuntimeScope"
	case "build":
		expected = "WithBuild"
	default:
		return Prisma8Query{}, false
	}
	if program != nil && program.TS != nil && program.Checker == typeChecker && !mayHavePrisma8SQL(program) {
		return Prisma8Query{}, false
	}
	owner, pkg := prisma8Member(access.Name(), typeChecker)
	prepared := (operation == "query" && (owner == "PreparedStatement" || owner == "PreparedRowQuery")) ||
		(operation == "execute" && owner == "PreparedExecution")
	if pkg != "orm-family-sql" || (owner != expected && !prepared) {
		return Prisma8Query{}, false
	}
	receiver := tsx.Unreparse(access.Expression())
	query := Prisma8Query{Operation: operation}
	switch operation {
	case "build":
		// Building a SQL plan is inert, even when its result is awaited.
	case "all", "query", "createAll", "deleteAll", "updateAll":
		// AsyncIterableResult starts work only when a consumer asks for rows.
		query.Runs = prisma8Consumes(call, typeChecker) || StoredQueryRuns(call, typeChecker, func(reference *ast.Node) bool { return prisma8Consumes(reference, typeChecker) })
	default:
		query.Runs = true
	}
	if owner == "RuntimeScope" {
		query.Client = receiver
		return query, true
	}
	if prepared {
		if len(tsx.Arguments(call)) > 0 {
			query.Client = tsx.Arguments(call)[0]
		}
		return query, true
	}
	if (operation == "first" || operation == "firstOrThrow") && len(tsx.Arguments(call)) > 0 {
		query.Filter = tsx.Arguments(call)[0]
	}
	// A locally stored builder can already carry a limit, projection or lock.
	// Bound the alias walk even for cyclic or incomplete declarations.
	const maxBuilderAliases = 4
	var multipleFilters bool
	aliases := 0
	for {
		if ast.IsIdentifier(receiver) && aliases < maxBuilderAliases {
			if initializer := sharedmisc.ConstInitializer(receiver, typeChecker); initializer != nil {
				aliases++
				receiver = initializer
				continue
			}
		}
		if !ast.IsCallExpression(receiver) {
			break
		}
		method := tsx.Unreparse(receiver.Expression())
		if !ast.IsPropertyAccessExpression(method) {
			break
		}
		args := tsx.Arguments(receiver)
		switch method.Name().Text() {
		case "forUpdate", "forNoKeyUpdate":
			lockOwner, lockPackage := prisma8Member(method.Name(), typeChecker)
			query.Locked = query.Locked || (lockOwner == "CollectionBase" && lockPackage == "orm-family-sql")
		case "where", "whereUnique":
			multipleFilters = multipleFilters || query.Filter != nil
			if len(args) > 0 && query.Filter == nil {
				query.Filter = args[0]
			}
		case "select":
			query.Projection = receiver
		case "cursor", "offset", "distinct", "distinctOn", "groupBy":
			query.Windowed = true
		case "limit":
			if len(args) > 0 {
				query.Limit = args[0]
			}
		}
		receiver = tsx.Unreparse(method.Expression())
	}
	if multipleFilters {
		query.Filter = nil
	}
	query.Collection = receiver
	if ast.IsPropertyAccessExpression(receiver) {
		query.Model = receiver.Name().Text()
		base := tsx.Unreparse(receiver.Expression())
		if ast.IsPropertyAccessExpression(base) && base.Name().Text() != "orm" && base.Name().Text() != "sql" {
			base = tsx.Unreparse(base.Expression())
		}
		if ast.IsPropertyAccessExpression(base) && (base.Name().Text() == "orm" || base.Name().Text() == "sql") {
			query.Client = tsx.Unreparse(base.Expression())
		}
	}
	return query, true
}
