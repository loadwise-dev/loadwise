// `nosql-operator-injection` receivers beyond Mongoose and the MongoDB driver: MikroORM entity
// managers and repositories (every driver, SQL included, reads `$ne`, `$gt` and `$or` keys in a
// filter as operators) and TypeORM's `MongoRepository` and `MongoEntityManager`.
package injectionmysql

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var mikroOrmFilterMethods = jskit.SetOf(
	"find",
	"findOne",
	"findOneOrFail",
	"findAndCount",
	"findByCursor",
	"count",
	"nativeUpdate",
	"nativeDelete",
)
var typeormMongoFilterMethods = jskit.SetOf(
	"find",
	"findBy",
	"findOne",
	"findOneBy",
	"findOneOrFail",
	"findOneByOrFail",
	"findAndCount",
	"findAndCountBy",
	"count",
	"countBy",
	"countDocuments",
	"deleteOne",
	"deleteMany",
	"updateOne",
	"updateMany",
	"findOneAndUpdate",
	"findOneAndDelete",
	"findOneAndReplace",
	"replaceOne",
)

// These take find options (`{ where }`) as well as a bare filter.
var typeormOptionsMethods = jskit.SetOf("find", "findOne", "findOneOrFail", "findAndCount", "count")

// TypeORM checks option value shapes at runtime. An object-valued pagination field, for example,
// is an ordinary document field rather than evidence of find options.
const typeormObjectOption = checker.TypeFlagsObject | checker.TypeFlagsNull

// typeormOptionShapes is the Map of the TypeScript (only looked up, never iterated); ok is false for a missing key.
func typeormOptionShapes(key string) (flags checker.TypeFlags, ok bool) {
	switch key {
	case "where", "select", "order", "relations", "join":
		return typeormObjectOption, true
	case "cache":
		return typeormObjectOption | checker.TypeFlagsBooleanLike | checker.TypeFlagsNumberLike, true
	case "loadRelationIds":
		return typeormObjectOption | checker.TypeFlagsBooleanLike, true
	case "lock":
		return typeormObjectOption, true
	case "withDeleted", "loadEagerRelations", "transaction":
		return checker.TypeFlagsBooleanLike, true
	case "comment", "relationLoadStrategy":
		return checker.TypeFlagsStringLike, true
	}
	return 0, false
}

const typeormPaginationOption = checker.TypeFlagsNumberLike | checker.TypeFlagsStringLike
const typeormScalarCondition = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike | checker.TypeFlagsBigIntLike

var typeormSingleResultMethods = jskit.SetOf("findOne", "findOneOrFail")
var typeormMongoTypes = jskit.SetOf("MongoRepository", "MongoEntityManager")

// ormFilterArgument is `OrmFilterArgument`: ignoredFields is nil when undefined.
type ormFilterArgument struct {
	filter        *ast.Node
	ignoredFields map[*ast.Node]bool
}

func receiverOf(call *ast.Node) *ast.Node {
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if ast.IsPropertyAccessExpression(callee) {
		return tsx.Unreparse(callee.Expression())
	}
	return nil
}

// libraryExported is `library?.exported`, "" for undefined.
func libraryExported(library *model.LibraryCall) string {
	if library == nil || library.Exported == nil {
		return ""
	}
	return *library.Exported
}

// The receiver's class name from its type (`EntityRepository<User>`), or from the import the
// recognition used when types are missing. exported is "" for undefined.
func receiverTypeNames(call *ast.Node, context *model.SecurityRuleContext, exported string) []string {
	names := []string{}
	receiver := receiverOf(call)
	if receiver != nil {
		typ := context.Checker.GetTypeAtLocation(receiver)
		symbol := typ.Symbol()
		if symbol == nil {
			symbol = typ.Alias().Symbol()
		}
		if symbol != nil {
			names = append(names, symbol.Name)
		}
	}
	if exported != "" {
		names = append(names, exported)
	}
	return names
}

// An entity manager takes the entity first (`em.find(User, where)`); a repository takes the filter. ok is false for
// undefined.
func filterIndex(typeNames []string, isEntityManager func(name string) bool, isRepository func(name string) bool) (index int, ok bool) {
	for _, name := range typeNames {
		if isRepository(name) {
			return 0, true
		}
	}
	for _, name := range typeNames {
		if isEntityManager(name) {
			return 1, true
		}
	}
	return 0, false
}

// mikroOrmFilters returns ok false for undefined.
func mikroOrmFilters(call *ast.Node, method string, context *model.SecurityRuleContext) (filters []ormFilterArgument, ok bool) {
	if !mikroOrmFilterMethods[method] {
		return nil, false
	}
	library := context.LibraryCall(call)
	module, hasModule := libraryModule(library)
	if !hasModule || !strings.HasPrefix(module, "@mikro-orm/") {
		return nil, false
	}
	index, found := filterIndex(
		receiverTypeNames(call, context, libraryExported(library)),
		// /EntityManager$/ and /Repository$/: `$` without the m flag is the end of the text.
		func(name string) bool { return strings.HasSuffix(name, "EntityManager") },
		func(name string) bool { return strings.HasSuffix(name, "Repository") },
	)
	if !found {
		return nil, false
	}
	filter := astkit.Argument(call, index)
	if filter != nil {
		return []ormFilterArgument{{filter: filter}}, true
	}
	return []ormFilterArgument{}, true
}

// optionKey is the key of an option property; ok is false for undefined.
func optionKey(property *ast.Node) (key string, ok bool) {
	name := property.Name()
	if name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) {
		return name.Text(), true
	}
	return "", false
}

func matchesOptionShape(typ *checker.Type, flags checker.TypeFlags, typeChecker *checker.Checker) bool {
	if typ.IsUnion() {
		for _, part := range typ.Types() {
			if !matchesOptionShape(part, flags, typeChecker) {
				return false
			}
		}
		return true
	}
	if typ.Flags()&checker.TypeFlagsIntersection != 0 {
		if len(typeChecker.GetCallSignatures(typ)) > 0 {
			return false
		}
		parts := typ.Types()
		if flags&typeormObjectOption == 0 || len(parts) == 0 {
			return false
		}
		for _, part := range parts {
			if !matchesOptionShape(part, typeormObjectOption, typeChecker) {
				return false
			}
		}
		return true
	}
	if typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return flags&typeormObjectOption != 0
	}
	if typ.Flags()&checker.TypeFlagsObject != 0 && len(typeChecker.GetCallSignatures(typ)) > 0 {
		return false
	}
	return typ.Flags()&flags != 0
}

// optionShapeKind is what typeormOptionShape returns; "" is undefined.
type optionShapeKind string

const (
	optionShapeDefinite       optionShapeKind = "definite"
	optionShapeOptional       optionShapeKind = "optional"
	optionShapeScalarOrOption optionShapeKind = "scalar-or-option"
)

// isScalarOrOption reports whether some part has the option's shape and every other part is a scalar condition.
func isScalarOrOption(parts []*checker.Type, flags checker.TypeFlags, typeChecker *checker.Checker) bool {
	someMatch := false
	for _, part := range parts {
		if matchesOptionShape(part, flags, typeChecker) {
			someMatch = true
			break
		}
	}
	if !someMatch {
		return false
	}
	for _, part := range parts {
		if !matchesOptionShape(part, flags, typeChecker) && part.Flags()&typeormScalarCondition == 0 {
			return false
		}
	}
	return true
}

func typeormOptionShape(property *ast.Node, method string, context *model.SecurityRuleContext) optionShapeKind {
	key, hasKey := optionKey(property)
	if !hasKey || key == "" {
		return ""
	}
	var flags checker.TypeFlags
	if (key == "skip" || key == "take") && !typeormSingleResultMethods[method] {
		flags = typeormPaginationOption
	} else {
		flags, _ = typeormOptionShapes(key)
	}
	if flags == 0 {
		return ""
	}
	var value *ast.Node
	if ast.IsPropertyAssignment(property) {
		value = tsx.Unreparse(property.Initializer())
	} else if ast.IsShorthandPropertyAssignment(property) {
		value = property.Name()
	}
	if value == nil {
		return ""
	}
	typeChecker := context.Checker
	typ := typeChecker.GetTypeAtLocation(value)
	if matchesOptionShape(typ, flags, typeChecker) {
		return optionShapeDefinite
	}
	var parts []*checker.Type
	var defined []*checker.Type
	isUnion := typ.IsUnion()
	if isUnion {
		parts = typ.Types()
		defined = []*checker.Type{}
		for _, part := range parts {
			if part.Flags()&checker.TypeFlagsUndefined == 0 {
				defined = append(defined, part)
			}
		}
	}
	if isUnion && len(defined) > 0 && len(defined) != len(parts) {
		allMatch := true
		for _, part := range defined {
			if !matchesOptionShape(part, flags, typeChecker) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return optionShapeOptional
		}
	}
	// An object-valued option such as select or order is outside the filter. If the same field is
	// a scalar instead, it supplies an ordinary value. Where is special because it holds the filter.
	if key != "where" && flags&typeormObjectOption != 0 && isUnion && isScalarOrOption(defined, flags, typeChecker) {
		return optionShapeScalarOrOption
	}
	return ""
}

// whereCandidates are the values that can be the filter when a spread may supply `where`.
func whereCandidates(value *ast.Node) []ormFilterArgument {
	// Only spreads after the last explicit where can replace that filter.
	candidates := []ormFilterArgument{}
	for _, property := range value.Properties() {
		if ast.IsSpreadAssignment(property) {
			candidates = append(candidates, ormFilterArgument{filter: tsx.Unreparse(property.Expression())})
			continue
		}
		key, hasKey := optionKey(property)
		if hasKey && key == "where" && (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) {
			candidates = candidates[:0]
			if ast.IsPropertyAssignment(property) {
				candidates = append(candidates, ormFilterArgument{filter: tsx.Unreparse(property.Initializer())})
			} else {
				candidates = append(candidates, ormFilterArgument{filter: property.Name()})
			}
		}
	}
	return candidates
}

// `find({ where: { email } })` filters with `where` only, so `order` or `take` from the request is
// not a filter; `find({ email })` is the filter itself. Options held in a local `const` count too.
func whereOrFilter(argument *ast.Node, method string, context *model.SecurityRuleContext) []ormFilterArgument {
	value := injection.LocalLiteral(argument, context)
	if value == nil {
		return []ormFilterArgument{{filter: argument}}
	}
	// A Map keyed by the option name (or the property itself without one): a repeated key keeps its first position
	// and takes the last property.
	properties := []*ast.Node{}
	positionByKey := map[string]int{}
	for _, property := range value.Properties() {
		key, hasKey := optionKey(property)
		if !hasKey {
			properties = append(properties, property)
			continue
		}
		if position, known := positionByKey[key]; known {
			properties[position] = property
			continue
		}
		positionByKey[key] = len(properties)
		properties = append(properties, property)
	}
	shapes := make([]optionShapeKind, len(properties))
	for index, property := range properties {
		shapes[index] = typeormOptionShape(property, method, context)
	}
	// With only optional keys, TypeORM may see a filter when every option is absent. Other fields
	// may still be meaningful in that filter, so only exclude an options-only object.
	hasDefinite := false
	allOptional := len(shapes) > 0
	for _, shape := range shapes {
		if shape == optionShapeDefinite {
			hasDefinite = true
		}
		if shape != optionShapeOptional {
			allOptional = false
		}
	}
	isOptions := hasDefinite || allOptional
	if !isOptions {
		ignored := map[*ast.Node]bool{}
		for _, property := range value.Properties() {
			ignored[property] = true
		}
		for index, property := range properties {
			if shapes[index] != optionShapeScalarOrOption {
				delete(ignored, property)
			}
		}
		if len(ignored) == 0 {
			ignored = nil
		}
		return []ormFilterArgument{{filter: argument, ignoredFields: ignored}}
	}
	where, whereUnknown := coresyntaxast.EffectiveProperty(value, "where", nil, 0)
	if whereUnknown {
		return whereCandidates(value)
	}
	// The Mongo driver receives where as one filter document. Only its logical operators introduce branches.
	if where != nil && ast.IsPropertyAssignment(where) {
		return []ormFilterArgument{{filter: tsx.Unreparse(where.Initializer())}}
	}
	if where != nil && ast.IsShorthandPropertyAssignment(where) {
		return []ormFilterArgument{{filter: where.Name()}}
	}
	return []ormFilterArgument{}
}

// typeormMongoFilters returns ok false for undefined.
func typeormMongoFilters(call *ast.Node, method string, context *model.SecurityRuleContext) (filters []ormFilterArgument, ok bool) {
	if !typeormMongoFilterMethods[method] {
		return nil, false
	}
	library := context.LibraryCall(call)
	if module, hasModule := libraryModule(library); !hasModule || module != "typeorm" {
		return nil, false
	}
	typeNames := []string{}
	for _, name := range receiverTypeNames(call, context, libraryExported(library)) {
		if typeormMongoTypes[name] {
			typeNames = append(typeNames, name)
		}
	}
	index, found := filterIndex(
		typeNames,
		func(name string) bool { return name == "MongoEntityManager" },
		func(name string) bool { return name == "MongoRepository" },
	)
	if !found {
		return nil, false
	}
	filter := astkit.Argument(call, index)
	if filter == nil {
		return []ormFilterArgument{}, true
	}
	if typeormOptionsMethods[method] {
		return whereOrFilter(filter, method, context), true
	}
	return []ormFilterArgument{{filter: filter}}, true
}

// The filter arguments of a MikroORM or TypeORM Mongo call, or undefined (ok is false) for any other receiver.
func ormFilterArguments(call *ast.Node, method string, context *model.SecurityRuleContext) (filters []ormFilterArgument, ok bool) {
	if mikro, found := mikroOrmFilters(call, method, context); found {
		return mikro, true
	}
	return typeormMongoFilters(call, method, context)
}
