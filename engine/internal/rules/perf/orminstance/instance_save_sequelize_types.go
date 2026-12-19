// Port of lib/performance/orm/instance-save-sequelize-types.ts.
package orminstance

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/ormresolverslibrary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var sequelizePackages = ormresolverslibrary.SEQUELIZE_PACKAGES

func numericAttributes(name string) bool {
	switch name {
	case "TINYINT", "SMALLINT", "MEDIUMINT", "INTEGER", "FLOAT", "DOUBLE", "REAL":
		return true
	}
	return false
}

func scalarAttributes(name string) bool {
	switch name {
	case "BIGINT", "DECIMAL", "STRING", "CHAR", "TEXT", "BOOLEAN", "DATE", "DATEONLY", "UUID", "ENUM":
		return true
	}
	return numericAttributes(name)
}

const maxAliasDepth = 8

func legacyTypeConstructor(binding *model.ModuleBinding) bool {
	if binding == nil || binding.Exported == nil {
		return false
	}
	return (binding.Module == "sequelize" && (*binding.Exported == "Sequelize" || *binding.Exported == "default")) ||
		(binding.Module == "sequelize-typescript" && *binding.Exported == "Sequelize")
}

func unwrapConstAlias(owner *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := sharedmisc.UnwrapExpression(owner)
	visited := make(map[*ast.Node]bool)
	for ast.IsIdentifier(current) {
		if visited[current] || len(visited) >= maxAliasDepth {
			return current
		}
		visited[current] = true
		initializer := sharedmisc.ConstInitializer(current, typeChecker)
		if initializer == nil {
			return current
		}
		current = initializer
	}
	return current
}

func isRequiredSequelizeConstructor(owner *ast.Node, typeChecker *checker.Checker) bool {
	required := coresyntaxast.ResolveRequiredModule(unwrapConstAlias(owner, typeChecker), typeChecker)
	return required != nil && required.Module == "sequelize"
}

func sequelizeBinding(owner *ast.Node, typeChecker *checker.Checker) *model.ModuleBinding {
	if binding := coresyntaxast.ResolveImportedBinding(owner, typeChecker, nil); binding != nil {
		return binding
	}
	if binding := coresyntaxast.ImportedMember(owner, typeChecker); binding != nil {
		return binding
	}
	if !ast.IsPropertyAccessExpression(owner) && !ast.IsElementAccessExpression(owner) {
		return nil
	}
	required := coresyntaxast.ResolveRequiredModule(sharedmisc.UnwrapExpression(owner.Expression()), typeChecker)
	member, known := coresyntaxast.StaticMemberName(owner)
	if required != nil && known {
		return &model.ModuleBinding{Module: required.Module, Exported: &member}
	}
	return nil
}

func hasSequelizeDataTypes(owner *ast.Node, typeChecker *checker.Checker) bool {
	resolved := unwrapConstAlias(owner, typeChecker)
	binding := sequelizeBinding(owner, typeChecker)
	if binding == nil && resolved != owner {
		binding = sequelizeBinding(resolved, typeChecker)
	}
	if legacyTypeConstructor(binding) || isRequiredSequelizeConstructor(resolved, typeChecker) {
		return true
	}
	if binding != nil && slices.Contains(sequelizePackages, binding.Module) && binding.Exported != nil &&
		(*binding.Exported == "DataTypes" || *binding.Exported == "DataType") {
		return true
	}
	if !ast.IsPropertyAccessExpression(resolved) && !ast.IsElementAccessExpression(resolved) {
		return false
	}
	if name, _ := coresyntaxast.StaticMemberName(resolved); name != "DataTypes" {
		return false
	}
	constructor := sharedmisc.UnwrapExpression(resolved.Expression())
	origin := sequelizeBinding(constructor, typeChecker)
	return legacyTypeConstructor(origin) || isRequiredSequelizeConstructor(constructor, typeChecker)
}

func sequelizeDataType(dataType *ast.Node, typeChecker *checker.Checker) string {
	current := dataType
	hasNumericModifier := false
	for {
		member := current
		if ast.IsCallExpression(current) {
			member = sharedmisc.UnwrapExpression(current.Expression())
		}
		if !ast.IsPropertyAccessExpression(member) && !ast.IsElementAccessExpression(member) {
			return ""
		}
		name, _ := coresyntaxast.StaticMemberName(member)
		if name == "" {
			return ""
		}
		owner := sharedmisc.UnwrapExpression(member.Expression())
		if name == "UNSIGNED" || name == "ZEROFILL" {
			if ast.IsCallExpression(current) {
				return ""
			}
			hasNumericModifier = true
			current = owner
			continue
		}
		if hasNumericModifier && !numericAttributes(name) && name != "BIGINT" && name != "DECIMAL" {
			return ""
		}
		if hasSequelizeDataTypes(owner, typeChecker) {
			return name
		}
		return ""
	}
}

func attributeKind(attribute *ast.Node, typeChecker *checker.Checker) string {
	if attribute == nil {
		return ""
	}
	dataType := tsx.Unreparse(attribute)
	if ast.IsObjectLiteralExpression(dataType) {
		property, unknown := coresyntaxast.EffectiveProperty(dataType, "type", nil, 0)
		if unknown || (property != nil && !ast.IsPropertyAssignment(property)) {
			return ""
		}
		if property != nil {
			dataType = sharedmisc.UnwrapExpression(property.Initializer())
		}
	}
	return sequelizeDataType(dataType, typeChecker)
}

func isScalarAttribute(attribute *ast.Node, numeric bool, typeChecker *checker.Checker) bool {
	kind := attributeKind(attribute, typeChecker)
	if numeric {
		return numericAttributes(kind)
	}
	return scalarAttributes(kind)
}
