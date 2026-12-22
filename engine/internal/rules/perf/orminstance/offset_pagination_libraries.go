// Port of lib/performance/orm/offset-pagination-libraries.ts.
package orminstance

// orm-deep-offset for libraries that take the offset in another place than a same-named chain step:
// Objection page(n, size), MikroORM limit(n, offset) and its offset option, the MongoDB
// driver's skip option, and the ? placeholders of mysql2 and better-sqlite3 SQL text.
import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The offset itself, or the options object and the option in it that holds the offset.
type libraryOffsetSite struct {
	value   *ast.Node
	options *ast.Node
	option  string
}

var (
	offsetPlaceholder = jsre.MustCompile(`\boffset\s+(\?\d*)`, "i")
	// MySQL and SQLite LIMIT offset, count.
	limitPair = jsre.MustCompile(`\blimit\s+(\?\d*)\s*,\s*\?\d*`, "i")
	// Each placeholder takes one value: ?, mysql2's identifier ??, or SQLite's numbered ?2.
	placeholderPattern = jsre.MustCompile(`\?\?|\?\d*`, "g")
	// Quoted text, quoted identifiers and comments, whose ? and keywords are not SQL.
	sqlNotCode = jsre.MustCompile(`'(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.)*"|`+"`[^`]*`"+`|--[^\n]*|\/\*[\s\S]*?\*\/`, "g")
)

// The position of the value the offset's placeholder binds: ?3 names it; a plain ? is counted
// among the placeholders before it, unless a numbered one there makes the count unreliable.
func offsetPlaceholderIndex(sql string, mysql bool) (int, bool) {
	var text string
	if mysql {
		text = requestsql.StripSqlCommentsAndLiterals(sql, true, false, true)
	} else {
		text = sqlNotCode.ReplaceClosable(sql, func(skipped *jsre.Match) string { return strings.Repeat(" ", jskit.Length(skipped.Groups[0])) },
			jsre.BlockComment('_'), jsre.EscapedQuote('\'', '@', true), jsre.EscapedQuote('"', '@', true))
	}
	match := offsetPlaceholder.Exec(text)
	if match == nil {
		match = limitPair.Exec(text)
	}
	if match == nil {
		return 0, false
	}
	placeholder := match.Groups[1]
	if len(placeholder) > 1 {
		number, _ := jskit.ToNumber(placeholder[1:])
		return int(number - 1), true
	}
	before := placeholderPattern.All(text[:match.Index+strings.IndexByte(match.Groups[0], '?')])
	for _, earlier := range before {
		if len(earlier.Groups[0]) > 1 && earlier.Groups[0] != "??" {
			return 0, false
		}
	}
	return len(before), true
}

func stringText(expression *ast.Node) (string, bool) {
	value := sharedmisc.UnwrapExpression(expression)
	if value != nil && ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	return "", false
}

// connection.query('... LIMIT ? OFFSET ?', [limit, offset]).
func mysql2Offset(call, access *ast.Node, context *rule.Context) *ast.Node {
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mysql2"}) {
		return nil
	}
	arguments := tsx.Arguments(call)
	sql, ok := stringText(offsetArgumentAt(arguments, 0))
	if !ok {
		return nil
	}
	index, found := offsetPlaceholderIndex(sql, true)
	list := sharedmisc.UnwrapExpression(offsetArgumentAt(arguments, 1))
	if !found || list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	// A spread moves the later bindings to positions that the text cannot tell.
	if slices.ContainsFunc(list.Elements(), ast.IsSpreadElement) {
		return nil
	}
	return offsetArgumentAt(list.Elements(), index)
}

// db.prepare('... LIMIT ? OFFSET ?').all(limit, offset), inline or through a const statement.
func sqliteOffset(call, access *ast.Node, context *rule.Context) *ast.Node {
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"better-sqlite3", "@types/better-sqlite3"}) {
		return nil
	}
	prepare := sharedmisc.UnwrapExpression(access.Expression())
	if ast.IsIdentifier(prepare) {
		prepare = perfanalysis.InitializerOf(prepare, context.Checker)
	}
	if prepare == nil || !ast.IsCallExpression(prepare) {
		return nil
	}
	callee := tsx.Unreparse(prepare.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "prepare" {
		return nil
	}
	sql, ok := stringText(offsetArgumentAt(tsx.Arguments(prepare), 0))
	if !ok {
		return nil
	}
	index, found := offsetPlaceholderIndex(sql, false)
	arguments := tsx.Arguments(call)
	if !found || slices.ContainsFunc(arguments, ast.IsSpreadElement) {
		return nil
	}
	return offsetArgumentAt(arguments, index)
}

func mikroOrmOptions(call, access *ast.Node, context *rule.Context) *ast.Node {
	method := access.Name().Text()
	if (method != "find" && method != "findAndCount" && method != "findAll") || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.MIKRO_ORM_PACKAGES) {
		return nil
	}
	declarations := perfanalysis.SymbolDeclarations(access, context.Checker)
	if len(declarations) == 0 {
		return nil
	}
	owner := tsx.Parent(declarations[0])
	if owner == nil || !ast.IsClassDeclaration(owner) || owner.Name() == nil {
		return nil
	}
	// em.find(Entity, where, options) takes the entity first; a repository starts at where. The
	// SQL and MongoDB drivers declare their own managers.
	var first int
	switch owner.Name().Text() {
	case "EntityManager", "SqlEntityManager", "MongoEntityManager":
		first = 1
	case "EntityRepository":
		first = 0
	default:
		return nil
	}
	// findAll(options) has no where argument before the options.
	if method != "findAll" {
		first++
	}
	return offsetArgumentAt(tsx.Arguments(call), first)
}

func libraryOffset(call, access *ast.Node, context *rule.Context) *libraryOffsetSite {
	method := access.Name().Text()
	arguments := tsx.Arguments(call)
	switch method {
	case "page":
		if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"objection"}) {
			return &libraryOffsetSite{value: offsetArgumentAt(arguments, 0)}
		}
	case "limit":
		if len(arguments) > 1 && perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"@mikro-orm/knex", "@mikro-orm/sql"}) {
			return &libraryOffsetSite{value: offsetArgumentAt(arguments, 1)}
		}
	case "query", "execute":
		if value := mysql2Offset(call, access, context); value != nil {
			return &libraryOffsetSite{value: value}
		}
		return nil
	case "all", "iterate":
		if value := sqliteOffset(call, access, context); value != nil {
			return &libraryOffsetSite{value: value}
		}
		return nil
	case "find":
		if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mongodb"}) {
			return &libraryOffsetSite{options: offsetArgumentAt(arguments, 1), option: "skip"}
		}
	}
	if options := mikroOrmOptions(call, access, context); options != nil {
		return &libraryOffsetSite{options: options, option: "offset"}
	}
	return nil
}

// An Objection page number is multiplied by the page size to get the offset.
func objectionPageSize(call, access *ast.Node, context *rule.Context) *ast.Node {
	if access.Name().Text() == "page" && perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"objection"}) {
		return offsetArgumentAt(tsx.Arguments(call), 1)
	}
	return nil
}
