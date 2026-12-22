// Port of lib/security/injection/ldap.ts.
// `ldap-filter-injection`: request-derived data reaches the filter slot of a resolved LDAP search
// call without RFC 4515 filter escaping or a filter builder.
package filesinjection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// ldapRuleId is ruleId of ldap.ts.
const ldapRuleId = "ldap-filter-injection"

var ldapModules = map[string]bool{"ldapts": true, "ldapjs": true}

func isLdapClientFactory(creation *ast.Node, context *model.SecurityRuleContext) bool {
	callee := skipOuterExpressions(expressionOf(creation))
	if ast.IsIdentifier(callee) {
		binding := securitybindings.ImportedFrom(callee, context.Checker)
		if binding == nil || !ldapModules[binding.Module] {
			return false
		}
		if ast.IsNewExpression(creation) {
			return bindingExportedIs(binding, "Client")
		}
		return bindingExportedIs(binding, "createClient")
	}
	if ast.IsPropertyAccessExpression(callee) && ast.IsIdentifier(expressionOf(callee)) {
		binding := securitybindings.ImportedFrom(expressionOf(callee), context.Checker)
		if binding == nil || !ldapModules[binding.Module] {
			return false
		}
		if !bindingExportedIs(binding, "*") && !bindingExportedIs(binding, "default") {
			return false
		}
		if ast.IsNewExpression(creation) {
			return callee.Name().Text() == "Client"
		}
		return callee.Name().Text() == "createClient"
	}
	return false
}

func isLdapSearchCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	if injection.MethodName(call) != "search" {
		return false
	}
	library := context.LibraryCall(call)
	if module := libraryModule(library); module != "" && ldapModules[module] {
		return true
	}
	callee := skipOuterExpressions(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	return injection.CreatedBy(expressionOf(callee), func(creation *ast.Node) bool { return isLdapClientFactory(creation, context) }, context.Checker, 0)
}

// ldapObjectLiteralOf is objectLiteralOf of ldap.ts (command.ts has another of the same name).
func ldapObjectLiteralOf(expression *ast.Node, context *model.SecurityRuleContext, visited map[*ast.Node]bool) *ast.Node {
	if expression == nil {
		return nil
	}
	value := skipOuterExpressions(expression)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	if !ast.IsIdentifier(value) || visited[value] {
		return nil
	}
	visited[value] = true
	return ldapObjectLiteralOf(injection.InitializerOf(value, context.Checker), context, visited)
}

// A later spread whose literal defines `filter` overrides earlier values. A spread that cannot be
// resolved to an object literal is skipped, so the earlier explicit filter is still reported.
// The memo keeps repeated spreads of the same layer from being re-walked exponentially.
func filterInLiteral(options *ast.Node, context *model.SecurityRuleContext, memo map[*ast.Node]*ast.Node) *ast.Node {
	// Mark this literal before descending so cyclic spreads cannot revisit it.
	memo[options] = nil
	properties := options.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsPropertyAssignment(property) {
			name := ""
			hasName := false
			if ast.IsIdentifier(property.Name()) || ast.IsStringLiteralLike(property.Name()) {
				name, hasName = property.Name().Text(), true
			}
			if hasName && name == "filter" {
				return initializerOfDeclaration(property)
			}
		} else if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() == "filter" {
			return property.Name()
		} else if ast.IsSpreadAssignment(property) {
			spread := ldapObjectLiteralOf(expressionOf(property), context, map[*ast.Node]bool{})
			if spread != nil {
				if _, seen := memo[spread]; !seen {
					memo[spread] = filterInLiteral(spread, context, memo)
				}
			}
			var spreadFilter *ast.Node
			if spread != nil {
				spreadFilter = memo[spread]
			}
			if spreadFilter != nil {
				return spreadFilter
			}
		}
	}
	return nil
}

func filterExpressionOf(optionsArgument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	options := ldapObjectLiteralOf(optionsArgument, context, map[*ast.Node]bool{})
	if options != nil {
		return filterInLiteral(options, context, map[*ast.Node]*ast.Node{})
	}
	return optionsArgument
}

// LdapCheck is check of ldap.ts (Namespace.check; node is a CallExpression).
func LdapCheck(call *ast.Node, context *model.SecurityRuleContext) {
	if !isLdapSearchCall(call, context) {
		return
	}
	filterExpr := filterExpressionOf(at(astkit.Arguments(call), 1), context)
	if filterExpr == nil {
		return
	}
	trace := context.Taint.Trace(filterExpr, model.SinkKindLdap, nil)
	if trace == nil {
		return
	}
	injection.ReportTraced(
		context,
		filterExpr,
		ldapRuleId,
		"LDAP search filter includes request data"+injection.SourceSuffix(trace)+", risking LDAP filter injection. Use a filter builder or RFC 4515 filter escaping.",
		trace,
		nil,
	)
}
