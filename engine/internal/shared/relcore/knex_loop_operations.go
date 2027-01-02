package relcore

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var KnexDatabaseTypes = []string{"Knex", "Transaction"}

// knexWrites and knexQuerySteps are only used for membership.
var knexWrites = map[string]bool{"insert": true, "update": true, "delete": true, "del": true}
var knexQuerySteps = map[string]bool{
	"select":       true,
	"first":        true,
	"where":        true,
	"whereRaw":     true,
	"andWhereRaw":  true,
	"orWhereRaw":   true,
	"andWhere":     true,
	"whereIn":      true,
	"whereNull":    true,
	"whereNotNull": true,
	"join":         true,
	"leftJoin":     true,
	"orderBy":      true,
	"groupBy":      true,
	"distinct":     true,
	"limit":        true,
	"offset":       true,
	"pluck":        true,
	"count":        true,
	"insert":       true,
	"update":       true,
	"delete":       true,
	"del":          true,
}

// KnexLoopOperation is the object consumedKnexLoopOperation returns.
type KnexLoopOperation struct {
	Call      *ast.Node
	WriteCall *ast.Node // nil when the chain has no write
	Name      string
	Write     bool
	ReportAt  *ast.Node
	Batched   bool
}

func importedType(expression *ast.Node, checkerInstance *checker.Checker) *model.ModuleBinding {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	binding := value
	if ast.IsPropertyAccessExpression(value) {
		binding = value.Name()
	}
	if !ast.IsIdentifier(binding) {
		return nil
	}
	var declaration *ast.Node
	if symbol := checkerInstance.GetSymbolAtLocation(binding); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	typeNode := collections.DeclaredTypeNode(declaration)
	if typeNode != nil && ast.IsTypeReferenceNode(typeNode) {
		return coresyntaxast.ResolveImportedBinding(typeNode.AsTypeReferenceNode().TypeName, checkerInstance, nil)
	}
	return nil
}

var knexPackageTypeKey = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("relcore.knexPackageType")

func isKnexConnection(expression *ast.Node, context *rule.Context) bool {
	isPackageType := knexPackageTypeKey.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	if isPackageType(expression, []string{"knex"}, KnexDatabaseTypes) {
		return true
	}
	imported := importedType(expression, context.Checker)
	exported := ""
	if imported != nil && imported.Exported != nil {
		exported = *imported.Exported
	}
	return imported != nil && imported.Module == "knex" && slices.Contains(KnexDatabaseTypes, exported)
}

func isStrapiConnection(expression *ast.Node, context *rule.Context) bool {
	if !ast.IsPropertyAccessExpression(expression) || expression.Name().Text() != "connection" {
		return false
	}
	owner := importedType(expression.Expression(), context.Checker)
	return owner != nil && owner.Module == "@strapi/database" && owner.Exported != nil && *owner.Exported == "Database"
}

type knexWrite struct {
	call *ast.Node
	name string
}

type knexChain struct {
	base     *ast.Node
	write    *knexWrite // nil when undefined
	keyLists []*ast.Node
}

// A filter often follows the write. Read the operation and batch shape from the consumed chain.
// Returns nil where the TS returns undefined.
func queryChain(call *ast.Node) *knexChain {
	base := call
	var write *knexWrite
	keyLists := []*ast.Node{}
	for ast.IsPropertyAccessExpression(base.Expression()) {
		expression := base.Expression().Expression()
		name := base.Expression().Name()
		receiver := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if !ast.IsCallExpression(receiver) {
			break
		}
		if !knexQuerySteps[name.Text()] {
			return nil
		}
		if knexWrites[name.Text()] && write == nil {
			write = &knexWrite{call: base, name: name.Text()}
		}
		var keys *ast.Node
		if arguments := base.Arguments(); len(arguments) > 1 {
			keys = arguments[1]
		}
		if name.Text() == "whereIn" && keys != nil {
			keyLists = append(keyLists, keys)
		}
		base = receiver
	}
	return &knexChain{base: base, write: write, keyLists: keyLists}
}

// ConsumedKnexLoopOperation returns nil where the TS returns undefined.
func ConsumedKnexLoopOperation(call *ast.Node, context *rule.Context) *KnexLoopOperation {
	access := call.Expression()
	if !ast.IsPropertyAccessExpression(access) || !knexQuerySteps[access.Name().Text()] {
		return nil
	}
	if !queryloopsquery.ConsumesLazyQuery(call, context.Checker) {
		return nil
	}
	chain := queryChain(call)
	if chain == nil || chain.base == call || len(chain.base.Arguments()) != 1 {
		return nil
	}
	// The call's expression slot: a JSDoc cast typescript-go synthesizes around it is a parenthesized expression in the TS tree.
	connection := tsx.Unreparse(chain.base.Expression())
	strapi := isStrapiConnection(connection, context)
	// Only intercept ordinary Knex reads when a proven whereIn batch should be skipped.
	ordinaryRead := !strapi && chain.write == nil
	if ordinaryRead && len(chain.keyLists) == 0 {
		return nil
	}
	if !strapi && !isKnexConnection(connection, context) {
		return nil
	}
	owner := collections.FindRepeatOwner(call, context.Checker)
	if owner == nil {
		return nil
	}
	batched := false
	for _, keys := range chain.keyLists {
		if queryloopsquery.IsBatchCollection(keys, owner, context.Checker, 0) {
			batched = true
			break
		}
	}
	// Keep the usual owner path for independent reads, including counting opportunities.
	if ordinaryRead && !batched {
		return nil
	}
	operation := &KnexLoopOperation{
		Call:     call,
		Name:     access.Name().Text(),
		Write:    chain.write != nil,
		ReportAt: connection,
		Batched:  batched,
	}
	if chain.write != nil {
		operation.WriteCall = chain.write.call
		operation.Name = chain.write.name
	}
	return operation
}
