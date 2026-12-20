// Port of lib/security/scope/mongo-operations.ts.
package secmisc

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// The TS `plain` of this file is the one of scope-evidence.ts; object_filter.go declares its Go counterpart.

var updateCalls = map[string]bool{"updateOne": true, "updateMany": true, "findOneAndUpdate": true}
var replaceCalls = map[string]bool{"replaceOne": true, "findOneAndReplace": true}
var insertCalls = map[string]bool{"insertOne": true, "insertMany": true}

// Stages that read another collection, which carries its own scope.
var foreignStages = map[string]bool{"$lookup": true, "$graphLookup": true, "$unionWith": true}

// The scope evidence MongoDB-style collection calls need, shared by the Mongoose and MongoDB driver policies: the filter
// argument, the update or replacement document, inserted documents and aggregation pipelines.

// MongoOperations is the set of collection calls MongoDB-style policies recognise (membership tests only).
var MongoOperations = map[string]bool{
	"find": true, "findOne": true, "countDocuments": true, "deleteOne": true, "deleteMany": true,
	"findOneAndDelete": true,
	"updateOne":        true, "updateMany": true, "findOneAndUpdate": true,
	"replaceOne": true, "findOneAndReplace": true,
	"insertOne": true, "insertMany": true,
	"distinct": true, "aggregate": true, "estimatedDocumentCount": true,
}

// MongoEvidenceResult is the TS interface `MongoEvidence` (renamed: the function below takes the name).
type MongoEvidenceResult struct {
	Detail string
	// ContextualReason is "" when undefined.
	ContextualReason string
}

func constrain(scope *rule.Policy) *MongoEvidenceResult {
	return &MongoEvidenceResult{
		Detail: "Constrain the filter on " + scope.String("field") + " to the scalar returned by the configured authorization function.",
	}
}

// The first stage must be a scoped `$match`; a later lookup reads another collection.
func pipelineEvidence(pipeline *ast.Node, scope *rule.Policy, typeChecker *checker.Checker) *MongoEvidenceResult {
	stages := plain(pipeline)
	if stages == nil || !ast.IsArrayLiteralExpression(stages) {
		return constrain(scope)
	}
	elements := stages.Elements()
	first := ObjectEntries(argumentAt(elements, 0), typeChecker, nil)
	if first == nil || first.Len() != 1 {
		return startWithMatch(scope)
	}
	match, _ := first.Get("$match")
	if !ScopedFilter(match, scope, typeChecker, MongoSyntax(scope.String("field"))) {
		return startWithMatch(scope)
	}
	foreign := slices.ContainsFunc(elements, func(stage *ast.Node) bool {
		entries := ObjectEntries(stage, typeChecker, nil)
		return entries == nil || slices.ContainsFunc(entries.Keys(), func(key string) bool { return foreignStages[key] })
	})
	if foreign {
		return &MongoEvidenceResult{
			Detail:           "The pipeline reads other collections. Verify their scope separately.",
			ContextualReason: "Lookups and opaque stages need a separate scope review.",
		}
	}
	return nil
}

func startWithMatch(scope *rule.Policy) *MongoEvidenceResult {
	return &MongoEvidenceResult{
		Detail: "Start the pipeline with a $match on " + scope.String("field") + " from the configured authorization function.",
	}
}

// argumentAt is `args[index]`, undefined (nil) past the end.
func argumentAt(args []*ast.Node, index int) *ast.Node {
	if index < len(args) {
		return args[index]
	}
	return nil
}

// MongoEvidence is what a collection call lacks to prove the scope; `bareFieldsAreSet` is Mongoose's update casting. Nil
// when undefined. A nil entry of `args` is an undefined argument.
func MongoEvidence(operation string, args []*ast.Node, scope *rule.Policy, typeChecker *checker.Checker, bareFieldsAreSet bool) *MongoEvidenceResult {
	scopeField := scope.String("field")
	syntax := MongoSyntax(scopeField)
	if operation == "estimatedDocumentCount" {
		return &MongoEvidenceResult{Detail: "This counts every document. Use countDocuments with the scoped filter."}
	}
	if operation == "aggregate" {
		return pipelineEvidence(argumentAt(args, 0), scope, typeChecker)
	}
	if insertCalls[operation] || operation == "create" {
		data := plain(argumentAt(args, 0))
		many := data != nil && ast.IsArrayLiteralExpression(data)
		if operation == "insertMany" && !many {
			return &MongoEvidenceResult{Detail: "Insert a literal array so each document can be checked."}
		}
		// Mongoose accepts either an array of documents followed by options, or positional documents.
		var rows []*ast.Node
		if many {
			rows = data.Elements()
		} else if operation == "create" {
			rows = args
		} else {
			rows = []*ast.Node{data}
		}
		if len(rows) == 0 || !allRowsScoped(rows, scope, typeChecker) {
			return &MongoEvidenceResult{
				Detail: "Each inserted document needs " + scopeField + " set by the configured authorization function.",
			}
		}
		return nil
	}
	filter := argumentAt(args, 0)
	if operation == "distinct" {
		filter = argumentAt(args, 1)
	}
	if !ScopedFilter(filter, scope, typeChecker, syntax) {
		return constrain(scope)
	}
	if updateCalls[operation] && !scopedMongoUpdate(argumentAt(args, 1), scope, typeChecker, bareFieldsAreSet) {
		return &MongoEvidenceResult{Detail: "Verify the update preserves the authorized scope with explicit update operators."}
	}
	if replaceCalls[operation] && !ScopedDocument(argumentAt(args, 1), scope, typeChecker, true) {
		return &MongoEvidenceResult{
			Detail: "The replacement document needs " + scopeField + " set by the configured authorization function.",
		}
	}
	return nil
}

func allRowsScoped(rows []*ast.Node, scope *rule.Policy, typeChecker *checker.Checker) bool {
	for _, row := range rows {
		if !ScopedDocument(row, scope, typeChecker, true) {
			return false
		}
	}
	return true
}
