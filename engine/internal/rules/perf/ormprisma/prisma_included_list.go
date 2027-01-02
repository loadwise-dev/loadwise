package ormprisma

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A single parent row can still contain an uncapped relation. Require a
// direct foreign-key lookup at the start of each iteration.
func includedListRead(query prismaLoopQuery, list *ast.Node, foreignKey, key string, context *rule.Context) bool {
	body := query.owner.AsForInOrOfStatement().Statement
	if ast.IsOptionalChain(list) || !ast.IsBlock(body) || len(tsx.Statements(body)) == 0 {
		return false
	}
	first := tsx.Statements(body)[0]
	if !ast.IsVariableStatement(first) {
		return false
	}
	entries := first.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(entries) != 1 || !coresyntaxast.IsConstDeclaration(entries[0]) || entries[0].Initializer() != query.call.Parent {
		return false
	}
	owner := coresyntaxast.EnclosingFunction(query.owner)
	if owner == nil || !moduleFunction(owner) {
		return false
	}
	relation := list.Name().Text()
	parent := includedParentCall(list.Expression(), relation, owner, context)
	if parent == nil {
		return false
	}
	if ast.IsIdentifier(parent.Expression()) {
		parent = includedHelperCall(parent, relation, context)
	}
	if parent == nil || !ast.IsPropertyAccessExpression(parent.Expression()) ||
		!hasOnlyOptions(parent, "where", "include", "orderBy") || len(tsx.Arguments(parent)) != 1 {
		return false
	}
	switch parent.Expression().Name().Text() {
	case "findUnique", "findUniqueOrThrow", "findFirst", "findFirstOrThrow":
	default:
		return false
	}
	include := collections.ReadProperty(tsx.Arguments(parent)[0], "include")
	options := collections.ReadProperty(include, relation)
	if options == nil || !uncappedInclude(options) {
		return false
	}
	join := includedListJoin{relation: relation, foreignKey: foreignKey, primaryKey: key}
	return includedForeignKey(parent.Expression(), query.access, include, join, context)
}

func uncappedInclude(options *ast.Node) bool {
	if options.Kind == ast.KindTrueKeyword {
		return true
	}
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, field := range options.Properties() {
		if !ast.IsPropertyAssignment(field) || !ast.IsIdentifier(field.Name()) ||
			(field.Name().Text() != "include" && field.Name().Text() != "orderBy") {
			return false
		}
	}
	return true
}

// Restrict both sides of the call to module-level functions. In particular
// a transaction callback must never acquire this proof.
func moduleFunction(function *ast.Node) bool {
	if ast.IsFunctionDeclaration(function) {
		return ast.IsSourceFile(function.Parent)
	}
	return ast.IsArrowFunction(function) && ast.IsVariableDeclaration(function.Parent) &&
		coresyntaxast.IsConstDeclaration(function.Parent) && ast.IsSourceFile(function.Parent.Parent.Parent.Parent)
}

func includedParentCall(value *ast.Node, relation string, owner *ast.Node, context *rule.Context) *ast.Node {
	if ast.IsIdentifier(value) {
		symbol := context.Checker.GetSymbolAtLocation(value)
		if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) ||
			coresyntaxast.EnclosingFunction(symbol.ValueDeclaration) != owner {
			return nil
		}
		// Other parent fields may be used. Reject aliases, list mutations,
		// computed accesses and any other use of the collection.
		references, _ := sharedmisc.ScopeIdentifiers(context.Checker, owner).Get(value.Text())
		for _, reference := range references {
			if reference == value || reference == symbol.ValueDeclaration.Name() || sharedmisc.ReferenceSymbol(reference, context.Checker) != symbol {
				continue
			}
			parent := reference.Parent
			if ast.IsPropertyAccessExpression(parent) && parent.Expression() == reference && parent.Name().Text() != relation ||
				ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
				continue
			}
			return nil
		}
		value = sharedmisc.ConstInitializer(value, context.Checker)
	}
	if value == nil || !ast.IsAwaitExpression(value) || !ast.IsCallExpression(value.Expression()) || ast.IsOptionalChain(value.Expression()) {
		return nil
	}
	return value.Expression()
}

func includedHelperCall(call *ast.Node, relation string, context *rule.Context) *ast.Node {
	symbol := perfanalysis.ResolvedSymbol(call.Expression(), context.Checker)
	signature := context.Checker.GetResolvedSignature(call)
	if symbol == nil || len(symbol.Declarations) != 1 || signature == nil || signature.Declaration() == nil {
		return nil
	}
	helper := signature.Declaration()
	if !moduleFunction(helper) || !coresyntaxast.IsAsyncFunction(helper) ||
		(symbol.Declarations[0] != helper && symbol.Declarations[0] != helper.Parent) || helper.Body() == nil {
		return nil
	}
	value := helper.Body()
	if ast.IsBlock(value) {
		steps := tsx.Statements(value)
		if len(steps) == 0 || !ast.IsReturnStatement(steps[len(steps)-1]) {
			return nil
		}
		for _, step := range steps[:len(steps)-1] {
			if ast.IsVariableStatement(step) {
				continue
			}
			if !ast.IsIfStatement(step) || step.AsIfStatement().ElseStatement != nil {
				return nil
			}
			exit := step.AsIfStatement().ThenStatement
			if ast.IsBlock(exit) && len(tsx.Statements(exit)) == 1 {
				exit = tsx.Statements(exit)[0]
			}
			if !ast.IsThrowStatement(exit) {
				return nil
			}
		}
		value = steps[len(steps)-1].Expression()
	}
	if value == nil {
		return nil
	}
	if ast.IsObjectLiteralExpression(value) {
		fields := value.Properties()
		if len(fields) == 0 || !ast.IsSpreadAssignment(fields[0]) {
			return nil
		}
		for _, field := range fields[1:] {
			if !ast.IsPropertyAssignment(field) || !ast.IsIdentifier(field.Name()) || field.Name().Text() == relation {
				return nil
			}
		}
		value = fields[0].Expression()
	}
	return includedParentCall(value, relation, helper, context)
}

var includedPackageNames = rule.NewKey[map[string]string]("prisma.included-package-names")

// A workspace client must come from the package owning the selected schema.
// A locally constructed client uses the schema of its own package.
func includedSchemaOwner(parent, lookup *ast.Node, context *rule.Context) string {
	if !ast.IsPropertyAccessExpression(parent) || !ast.IsPropertyAccessExpression(lookup) ||
		!ast.IsIdentifier(parent.Expression()) || !ast.IsIdentifier(lookup.Expression()) {
		return ""
	}
	first, second := parent.Expression(), lookup.Expression()
	fs := prismaFileSystem(context)
	file := context.File.FileName()
	if collections.SameBinding(first, second, context.Checker) {
		client := sharedmisc.ConstInitializer(first, context.Checker)
		if client != nil && ast.IsNewExpression(client) && perfanalysis.PrismaClientReceiver(fs, first, context.Checker) {
			return schema.ProjectRootOf(fs, file)
		}
	}
	left := securitybindings.ImportedFrom(first, context.Checker)
	right := securitybindings.ImportedFrom(second, context.Checker)
	if left == nil || right == nil || left.Module == "" || left.Module != right.Module || left.Exported == nil || right.Exported == nil ||
		*left.Exported != "prisma" || *right.Exported != "prisma" {
		return ""
	}
	// The same specifier can resolve to different nested installations.
	// When neither resolves, still require exactly one matching workspace package.
	if !slices.Equal(perfanalysis.SymbolDeclarations(first, context.Checker), perfanalysis.SymbolDeclarations(second, context.Checker)) {
		return ""
	}
	names := includedPackageNames.InProgram(context.Program, func() map[string]string { return map[string]string{} })
	owner := ""
	for _, directory := range schemaOwnerDirectories(fs, tspath.GetDirectoryPath(file)) {
		name, known := names[directory]
		if !known {
			name, _ = readJson(fs, tspath.CombinePaths(directory, "package.json"))["name"].(string)
			names[directory] = name
		}
		if name == left.Module {
			if owner != "" {
				return ""
			}
			owner = directory
		}
	}
	return owner
}

// A single record can have a short list. Require additional evidence that
// the parent query itself loads a list of the model read again in the loop.
// The two reads can observe different snapshots, so never rewrite them here.
func includesModel(include *ast.Node, relations map[[2]string]string, owner, target string) bool {
	if include == nil || !ast.IsObjectLiteralExpression(include) || owner == target {
		return false
	}
	for _, property := range include.Properties() {
		if !ast.IsPropertyAssignment(property) || !ast.IsIdentifier(property.Name()) || property.Initializer().Kind != ast.KindTrueKeyword {
			continue
		}
		name := property.Name().Text()
		if relations[[2]string{owner, name}] == target && collections.ReadProperty(include, name) == property.Initializer() {
			return true
		}
	}
	return false
}

type includedListJoin struct {
	relation   string
	foreignKey string
	primaryKey string
}

func includedForeignKey(parent, lookup, include *ast.Node, join includedListJoin, context *rule.Context) bool {
	owner := includedSchemaOwner(parent.Expression(), lookup.Expression(), context)
	if owner == "" {
		return false
	}
	fs := prismaFileSystem(context)
	parentName, ok := PrismaModelName(fs, parent.Name(), context.Checker)
	targetName, found := PrismaModelName(fs, lookup.Name(), context.Checker)
	if !ok || !found {
		return false
	}
	database := LoadPrismaSchema(fs, owner)
	if database == nil || database.Prisma8 {
		return false
	}
	childName := database.ListRelations[[2]string{parentName, join.relation}]
	nested := collections.ReadProperty(collections.ReadProperty(include, join.relation), "include")
	if childName == "" || childName == targetName ||
		!includesModel(include, database.ListRelations, parentName, targetName) &&
			!includesModel(nested, database.ListRelations, childName, targetName) {
		return false
	}
	child, ok := database.Models.Get(childName)
	target, found := database.Models.Get(targetName)
	if !ok || !found || singlePrimaryKeyField(child) != join.primaryKey {
		return false
	}
	field, ok := target.Columns.Get(join.foreignKey)
	return ok && field.ForeignKey != nil && field.ForeignKey.Table == child.Name && field.ForeignKey.Column == join.primaryKey &&
		len(field.ForeignKey.CompositeColumns) == 0
}
