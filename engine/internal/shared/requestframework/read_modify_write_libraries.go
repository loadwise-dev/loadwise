// Database read-modify-write shapes, including record reads, writes and transaction evidence.
// The package declaring each method determines the library.
package requestframework

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/request"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type ReadModifyWriteLibrary struct {
	// Declares reports whether the called method is declared by this library.
	Declares func(callee *ast.Node, checker *checker.Checker) bool
	// ReadMethods are calls that resolve to one row, document or entity.
	ReadMethods map[string]bool
	// WriteMethods are calls that write values, with the index of the argument holding them: TypeORM
	// `update(criteria, values)` filters with its first argument and writes its second.
	WriteMethods map[string]int
	// EntityWriteMethods are calls that write back the entities passed to them (`repository.save(entity)`).
	EntityWriteMethods map[string]bool
	// FlushMethods are calls that write back every entity the unit of work loaded (`em.flush()`).
	FlushMethods map[string]bool
}

// The tables below are read-only after initialisation.

// Chain methods that lock the row read (`.forUpdate()`, Drizzle `.for('update')`, TypeORM
// `.setLock()`) or run it on a transaction (`.transacting(trx)`).
var lockingChainMethods = map[string]bool{
	"for":            true,
	"forKeyShare":    true,
	"forNoKeyUpdate": true,
	"forShare":       true,
	"forUpdate":      true,
	"setLock":        true,
	"transacting":    true,
}
var drizzleSelectMethods = map[string]bool{"select": true, "selectDistinct": true}

// A MikroORM entity with an optimistic version column fails the stale flush instead of losing it.
// TypeORM's `@VersionColumn` only increments on save and never rejects a stale one, so it is not
// listed.
var versionDecorators = map[string]bool{"Version": true}

const maxBaseTypeDepth = 4
const mongoSetOperator = "$set"

// Mongoose `document.updateOne(update)` takes the update first, unlike `Model.updateOne(filter,
// update)`; a MikroORM repository's `nativeUpdate(where, data)` has no entity argument first.
var ownerValueIndexes = []struct {
	method string
	owner  func(name string) bool
	index  int
}{
	{method: "updateOne", owner: func(name string) bool { return name == "Document" }, index: 0},
	{method: "nativeUpdate", owner: func(name string) bool { return strings.Contains(name, "Repository") }, index: 1},
}

func declaredInMatchingPackage(node *ast.Node, typeChecker *checker.Checker, matches func(name string) bool) bool {
	declarations := perfanalysis.SymbolDeclarations(node, typeChecker)
	if len(declarations) == 0 {
		return false
	}
	for _, declaration := range declarations {
		packageName, ok := perfanalysis.PackageOf(declaration)
		if !ok || !matches(packageName) {
			return false
		}
	}
	return true
}

// declaredInPackage reports whether node is declared in one of packages. It reads project files when the types are
// missing; the file system is the job's, found through the checker.
func declaredInPackage(node *ast.Node, typeChecker *checker.Checker, packages []string) bool {
	return perfanalysis.DeclaredInPackage(rule.ProgramOfChecker(typeChecker).FS, node, typeChecker, packages)
}

func inPackages(packages ...string) func(callee *ast.Node, checker *checker.Checker) bool {
	return func(callee *ast.Node, typeChecker *checker.Checker) bool {
		return declaredInMatchingPackage(callee, typeChecker, func(name string) bool {
			for _, candidate := range packages {
				if candidate == name {
					return true
				}
			}
			return false
		})
	}
}

var drizzle = &ReadModifyWriteLibrary{
	Declares:           inPackages("drizzle-orm"),
	ReadMethods:        map[string]bool{"findFirst": true},
	WriteMethods:       map[string]int{"set": 0},
	EntityWriteMethods: nil,
	FlushMethods:       nil,
}

var libraries = []*ReadModifyWriteLibrary{
	// Mongoose and Sequelize keep the original lookup, which also recognizes a project model when the
	// types are missing.
	{
		Declares: func(callee *ast.Node, typeChecker *checker.Checker) bool {
			return declaredInPackage(callee, typeChecker, []string{"mongoose"})
		},
		ReadMethods: map[string]bool{"findById": true, "findOne": true, "findByPk": true},
		WriteMethods: map[string]int{
			"updateOne":         1,
			"update":            1,
			"findByIdAndUpdate": 1,
			"findOneAndUpdate":  1,
		},
	},
	{
		Declares: func(callee *ast.Node, typeChecker *checker.Checker) bool {
			return declaredInPackage(callee, typeChecker, []string{"sequelize"})
		},
		ReadMethods:  map[string]bool{"findById": true, "findOne": true, "findByPk": true},
		WriteMethods: map[string]int{"update": 0},
	},
	{
		Declares: func(callee *ast.Node, typeChecker *checker.Checker) bool {
			return declaredInMatchingPackage(callee, typeChecker, relcore.IsTypeormPackage)
		},
		ReadMethods: map[string]bool{
			"findOne":         true,
			"findOneBy":       true,
			"findOneOrFail":   true,
			"findOneByOrFail": true,
			"getOne":          true,
			"getOneOrFail":    true,
		},
		WriteMethods: map[string]int{
			"update": 1,
			"save":   0,
			"set":    0,
		},
		EntityWriteMethods: map[string]bool{"save": true},
	},
	{
		Declares: func(callee *ast.Node, typeChecker *checker.Checker) bool {
			return declaredInMatchingPackage(callee, typeChecker, func(name string) bool { return strings.HasPrefix(name, "@mikro-orm/") })
		},
		ReadMethods:        map[string]bool{"findOne": true, "findOneOrFail": true},
		WriteMethods:       map[string]int{"nativeUpdate": 2},
		EntityWriteMethods: map[string]bool{"persistAndFlush": true},
		FlushMethods:       map[string]bool{"flush": true},
	},
	drizzle,
	{
		Declares:     inPackages("knex"),
		ReadMethods:  map[string]bool{"first": true},
		WriteMethods: map[string]int{"update": 0},
	},
	{
		Declares:    inPackages("objection"),
		ReadMethods: map[string]bool{"findById": true, "findOne": true, "first": true},
		WriteMethods: map[string]int{
			"patch":              0,
			"update":             0,
			"patchAndFetch":      0,
			"patchAndFetchById":  1,
			"updateAndFetch":     0,
			"updateAndFetchById": 1,
		},
	},
	{
		Declares:     inPackages("kysely"),
		ReadMethods:  map[string]bool{"executeTakeFirst": true, "executeTakeFirstOrThrow": true},
		WriteMethods: map[string]int{"set": 0},
	},
	{
		Declares:    inPackages("mongodb"),
		ReadMethods: map[string]bool{"findOne": true},
		WriteMethods: map[string]int{
			"updateOne":        1,
			"findOneAndUpdate": 1,
		},
	},
}

// Check the combined method names once before resolving a write against each library.
var recordWriteMethods = func() map[string]bool {
	methods := map[string]bool{"save": true} // A model can also save itself.
	for _, library := range libraries {
		for name := range library.WriteMethods {
			methods[name] = true
		}
		for name := range library.EntityWriteMethods {
			methods[name] = true
		}
		for name := range library.FlushMethods {
			methods[name] = true
		}
	}
	return methods
}()

// MayWriteRecord is a syntax filter. The declaring package still determines whether a call writes.
func MayWriteRecord(method string) bool { return recordWriteMethods[method] }

// libraryFor finds the first library whose `methods` table holds the callee's name and that declares it.
func libraryFor(callee *ast.Node, typeChecker *checker.Checker, hasMethod func(library *ReadModifyWriteLibrary, name string) bool) *ReadModifyWriteLibrary {
	name := callee.Name().Text()
	for _, library := range libraries {
		if hasMethod(library, name) && library.Declares(callee, typeChecker) {
			return library
		}
	}
	return nil
}

func readsMethod(library *ReadModifyWriteLibrary, name string) bool { return library.ReadMethods[name] }
func writesMethod(library *ReadModifyWriteLibrary, name string) bool {
	_, found := library.WriteMethods[name]
	return found
}
func writesEntityMethod(library *ReadModifyWriteLibrary, name string) bool {
	return library.EntityWriteMethods[name]
}
func flushesMethod(library *ReadModifyWriteLibrary, name string) bool {
	return library.FlushMethods[name]
}

// PropertyAccessCallee returns nil where the TS returns undefined.
func PropertyAccessCallee(call *ast.Node) *ast.Node {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee
	}
	return nil
}

// Every call of a method chain, outermost first: `a.where().forUpdate().first()` yields `first`,
// `forUpdate`, `where`.
func chainCalls(expression *ast.Node) []*ast.Node {
	var calls []*ast.Node
	current := callsyntax.SkipOuterExpressions(expression)
	if ast.IsAwaitExpression(current) {
		current = callsyntax.SkipOuterExpressions(current.Expression())
	}
	for ast.IsCallExpression(current) {
		calls = append(calls, current)
		callee := PropertyAccessCallee(current)
		if callee == nil {
			break
		}
		current = callsyntax.SkipOuterExpressions(callee.Expression())
	}
	return calls
}

func chainLocksOrScopes(calls []*ast.Node, checker *checker.Checker) bool {
	for _, call := range calls {
		callee := PropertyAccessCallee(call)
		if callee == nil || !lockingChainMethods[callee.Name().Text()] {
			continue
		}
		if callee.Name().Text() != "setLock" {
			return true
		}
		var mode *ast.Node
		if arguments := call.Arguments(); len(arguments) > 0 {
			mode = arguments[0]
		}
		if request.IsPessimisticMode(mode, checker) {
			return true
		}
	}
	return false
}

// SavedEntityArguments: `save(wallet)` and `save([wallet, ledger])` both write back the entities they name.
func SavedEntityArguments(call *ast.Node) []*ast.Node {
	var entities []*ast.Node
	for _, argument := range call.Arguments() {
		value := callsyntax.SkipOuterExpressions(argument)
		if !ast.IsArrayLiteralExpression(value) {
			entities = append(entities, value)
			continue
		}
		for _, element := range value.Elements() {
			entities = append(entities, callsyntax.SkipOuterExpressions(element))
		}
	}
	return entities
}

// `em.getRepository(Wallet).findOne(...)` reads through the unit of work of `em`.
func managerOf(receiver *ast.Node) *ast.Node {
	value := callsyntax.SkipOuterExpressions(receiver)
	var callee *ast.Node
	if ast.IsCallExpression(value) {
		callee = PropertyAccessCallee(value)
	}
	if callee != nil && callee.Name().Text() == "getRepository" {
		return callsyntax.SkipOuterExpressions(callee.Expression())
	}
	return value
}

// `const [row] = await db.select().from(accounts).where(...)`: a Drizzle select destructured to its
// first row.
func isDrizzleFirstRow(calls []*ast.Node, checker *checker.Checker) bool {
	for _, call := range calls {
		callee := PropertyAccessCallee(call)
		if callee != nil && drizzleSelectMethods[callee.Name().Text()] && drizzle.Declares(callee, checker) {
			return true
		}
	}
	return false
}

// ReadLibrary is the library a variable's initializer reads one record through, or nil when it is not such a
// read or the chain locks it or runs it on a transaction. `outermost` is the read call after the
// proxies (`lean`, `exec`, ...) the caller already stepped over.
func ReadLibrary(initializer *ast.Node, outermost *ast.Node, destructuredFirst bool, checker *checker.Checker) *ReadModifyWriteLibrary {
	calls := chainCalls(initializer)
	if chainLocksOrScopes(calls, checker) {
		return nil
	}
	if destructuredFirst {
		if isDrizzleFirstRow(calls, checker) {
			return drizzle
		}
		return nil
	}
	callee := PropertyAccessCallee(outermost)
	if callee == nil {
		return nil
	}
	return libraryFor(callee, checker, readsMethod)
}

func ownerName(callee *ast.Node, checker *checker.Checker) string {
	declarations := perfanalysis.SymbolDeclarations(callee, checker)
	if len(declarations) == 0 {
		return ""
	}
	owner := declarations[0].Parent
	if owner != nil && (ast.IsClassLike(owner) || ast.IsInterfaceDeclaration(owner)) {
		if name := owner.Name(); name != nil {
			return name.Text()
		}
	}
	return ""
}

// WrittenValueIndex is the index of the argument holding the written values; false when `callee` writes none.
func WrittenValueIndex(callee *ast.Node, checker *checker.Checker) (int, bool) {
	method := callee.Name().Text()
	library := libraryFor(callee, checker, writesMethod)
	if library == nil {
		return 0, false
	}
	index, found := library.WriteMethods[method]
	if !found {
		return 0, false
	}
	owner := ownerName(callee, checker)
	for _, entry := range ownerValueIndexes {
		if entry.method == method && entry.owner(owner) {
			return entry.index, true
		}
	}
	return index, true
}

func IsEntityWrite(callee *ast.Node, checker *checker.Checker) bool {
	return libraryFor(callee, checker, writesEntityMethod) != nil
}

// FlushedLibrary is the library whose unit of work `callee` flushes, writing back every record it loaded.
func FlushedLibrary(callee *ast.Node, checker *checker.Checker) *ReadModifyWriteLibrary {
	return libraryFor(callee, checker, flushesMethod)
}

// WrittenProperties: `{ balance: x }` and MongoDB's `{ $set: { balance: x } }` both write `balance`. Each
// result is a PropertyAssignment or a ShorthandPropertyAssignment.
func WrittenProperties(argument *ast.Node) []*ast.Node {
	literal := callsyntax.SkipOuterExpressions(argument)
	if !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	var written []*ast.Node
	for _, property := range literal.Properties() {
		if ast.IsShorthandPropertyAssignment(property) {
			written = append(written, property)
			continue
		}
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		name := property.Name()
		isSetOperator := (ast.IsIdentifier(name) || ast.IsStringLiteral(name)) && name.Text() == mongoSetOperator
		if isSetOperator {
			written = append(written, WrittenProperties(property.Initializer())...)
		} else {
			written = append(written, property)
		}
	}
	return written
}

func hasVersionMember(declaration *ast.Node) bool {
	for _, member := range declaration.Members() {
		for _, decorator := range perfanalysis.DecoratorsOf(member) {
			call := perfanalysis.DecoratorCall(decorator)
			if call != nil && isVersionDecorator(call) {
				return true
			}
		}
	}
	return false
}

func isVersionDecorator(call *model.DecoratorCall) bool {
	if versionDecorators[call.Name] {
		return true
	}
	// MikroORM `@Property({ version: true })`.
	if call.Name != "Property" {
		return false
	}
	var firstArgument *ast.Node
	if len(call.Args) > 0 {
		firstArgument = call.Args[0]
	}
	version := perfanalysis.ObjectProperty(firstArgument, "version")
	return version != nil && version.Kind == ast.KindTrueKeyword
}

// The entity class or one it extends (such as a shared base entity) declares a version column.
func classHasVersionColumn(typ *checker.Type, typeChecker *checker.Checker, depth int) bool {
	if depth > maxBaseTypeDepth {
		return false
	}
	symbol := typ.Symbol()
	var declaration *ast.Node
	if symbol != nil {
		for _, candidate := range symbol.Declarations {
			if ast.IsClassDeclaration(candidate) {
				declaration = candidate
				break
			}
		}
	}
	if declaration == nil {
		return false
	}
	if hasVersionMember(declaration) {
		return true
	}
	base := extendedClassType(declaration)
	return base != nil && classHasVersionColumn(typeChecker.GetTypeAtLocation(base), typeChecker, depth+1)
}

// extendedClassType is the type the class extends, nil where it extends none.
func extendedClassType(declaration *ast.Node) *ast.Node {
	heritageClauses := declaration.ClassLikeData().HeritageClauses
	if heritageClauses == nil {
		return nil
	}
	for _, clause := range heritageClauses.Nodes {
		if clause.AsHeritageClause().Token != ast.KindExtendsKeyword {
			continue
		}
		if types := clause.AsHeritageClause().Types.Nodes; len(types) > 0 {
			return types[0]
		}
		return nil
	}
	return nil
}

// HasVersionColumn: a MikroORM `@Version` entity rejects a stale flush.
func HasVersionColumn(record *ast.Node, typeChecker *checker.Checker) bool {
	return classHasVersionColumn(typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(record)), typeChecker, 0)
}

// `em`, `this.em` or `orm.em` as the variable or `this` it starts from and the property names after. Each part
// is the string 'this', a symbol, or a property name; nil where the TS returns undefined.
func managerPath(expression *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) []any {
	if visited == nil {
		visited = map[*ast.Node]bool{}
	}
	value := managerOf(expression)
	if visited[value] {
		return nil
	}
	visited[value] = true
	if value.Kind == ast.KindThisKeyword {
		return []any{"this"}
	}
	if ast.IsIdentifier(value) {
		var path []any
		if initializer := sharedmisc.ConstInitializer(value, typeChecker); initializer != nil {
			path = managerPath(initializer, typeChecker, visited)
		}
		if path != nil {
			return path
		}
		if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
			return []any{symbol}
		}
		return nil
	}
	if !ast.IsPropertyAccessExpression(value) {
		return nil
	}
	base := managerPath(tsx.Unreparse(value.Expression()), typeChecker, visited)
	if base == nil {
		return nil
	}
	return append(append([]any{}, base...), value.Name().Text())
}

// SameManager: `em` and `em`, `this.em` and `this.em`, or `orm.em` and `orm.em`; anything else (`em.fork()`, two
// managers) is not proven to be the same unit of work. left is nil for the TS `undefined`.
func SameManager(left *ast.Node, right *ast.Node, checker *checker.Checker) bool {
	var leftPath []any
	if left != nil {
		leftPath = managerPath(left, checker, nil)
	}
	rightPath := managerPath(right, checker, nil)
	if leftPath == nil || rightPath == nil || len(leftPath) != len(rightPath) {
		return false
	}
	for index, part := range leftPath {
		if part != rightPath[index] {
			return false
		}
	}
	return true
}

// ComputedValue: `const next = wallet.balance - amount` later written as `balance: next` or `{ balance }`: the
// expression a `const` local holds, or the value itself.
func ComputedValue(expression *ast.Node, checker *checker.Checker) *ast.Node {
	value := callsyntax.SkipOuterExpressions(expression)
	if !ast.IsIdentifier(value) {
		return value
	}
	visited := map[*ast.Node]bool{}
	for ast.IsIdentifier(value) && !visited[value] {
		initializer := sharedmisc.ConstInitializer(value, checker)
		if initializer == nil {
			break
		}
		visited[value] = true
		value = initializer
	}
	return value
}

// WrittenValue takes a PropertyAssignment or a ShorthandPropertyAssignment.
func WrittenValue(property *ast.Node, checker *checker.Checker) *ast.Node {
	if ast.IsShorthandPropertyAssignment(property) {
		return ComputedValue(property.Name(), checker)
	}
	return ComputedValue(property.Initializer(), checker)
}

// An untyped value, such as a column of a plain Knex row.
func IsAnyType(node *ast.Node, typeChecker *checker.Checker) bool {
	return typeChecker.GetTypeAtLocation(node).Flags()&checker.TypeFlagsAny != 0
}
