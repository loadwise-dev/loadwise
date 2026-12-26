package ormresolverslibrary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// The property names a filter can use for one index column: the relation it belongs to and the
// foreign-key column itself.
func indexKeyProperties(table model.SchemaTable, column string) []string {
	if column == "" {
		return []string{}
	}
	if direct, found := table.Columns.Get(column); found && direct != nil {
		return columnProperties(direct)
	}
	for _, candidate := range table.Columns.Values() {
		if candidate.DbName != column {
			continue
		}
		return columnProperties(candidate)
	}
	return []string{}
}

func columnProperties(column *model.SchemaColumn) []string {
	if column.ForeignKey != nil && column.ForeignKey.Property != "" {
		return []string{column.Name, column.ForeignKey.Property}
	}
	return []string{column.Name}
}

// PinsTypeormKey takes an ObjectLiteralExpression filter. A primary or unconditional unique key needs one single-value
// equality for every constituent. A value that can be a list, an object or `undefined` does not pin its column, and a
// filter this reader cannot follow leaves the whole answer open (nil).
func PinsTypeormKey(table model.SchemaTable, filter *ast.Node, typeChecker *checker.Checker) *bool {
	values := jskit.NewMap[string, PredicateValueKind]()
	for _, property := range filter.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		if ast.IsComputedPropertyName(property.Name()) {
			return nil
		}
		value := property.Name()
		if ast.IsPropertyAssignment(property) {
			value = property.Initializer()
		}
		// A nested criterion reaches a relation's columns through the related entity, which this reader
		// does not follow.
		if ast.IsObjectLiteralExpression(ast.SkipOuterExpressions(value, ast.OEKAll)) {
			return nil
		}
		kind := ClassifyPredicateValue(value, typeChecker)
		if kind == PredicateValueKindUnknown {
			return nil
		}
		values.Set(property.Name().Text(), kind)
	}
	for _, index := range table.Indexes {
		if !index.Unique || index.Unenforced || index.Predicate != "" || len(index.Keys) == 0 {
			continue
		}
		pinned := true
		for _, key := range index.Keys {
			if !pinsColumn(table, key.Column, values) {
				pinned = false
				break
			}
		}
		if pinned {
			return boolPointer(true)
		}
	}
	return boolPointer(false)
}

// pinsColumn reports whether the filter matches a property of the column against one single value.
func pinsColumn(table model.SchemaTable, column string, values *jskit.Map[string, PredicateValueKind]) bool {
	for _, property := range indexKeyProperties(table, column) {
		if kind, found := values.Get(property); found && kind == PredicateValueKindSingle {
			return true
		}
	}
	return false
}
