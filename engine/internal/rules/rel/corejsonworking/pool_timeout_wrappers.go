// Port of lib/reliability/pool-timeout-wrappers.ts.

// Libraries that build a `pg` pool from their own options for `pool-without-connection-timeout`: a TypeORM postgres
// data source and Drizzle's node-postgres driver given a connection string. Both pass no `connectionTimeoutMillis`
// unless the caller sets one, so the pool keeps pg's default of 0 and waits for a connection forever.
package corejsonworking

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	ruleresource "github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

const pgTimeout = "connectionTimeoutMillis"

var (
	typeormMentioned = jsre.MustCompile(`['"]typeorm['"]|\bDataSource\b`, "")
	drizzleMentioned = jsre.MustCompile(`['"]drizzle-orm\/node-postgres['"]|\bdrizzle\b`, "")
	typeormPackages  = []string{"typeorm"}
	drizzlePackages  = []string{"drizzle-orm/node-postgres"}
)

func poolWrapperMentions(text string) (typeorm, drizzle bool) {
	typeorm = (strings.Contains(text, "typeorm") || strings.Contains(text, "DataSource")) && typeormMentioned.Test(text)
	drizzle = strings.Contains(text, "drizzle") && drizzleMentioned.Test(text)
	return typeorm, drizzle
}

func literalOptions(argument *ast.Node) *ast.Node {
	var options *ast.Node
	if argument != nil {
		options = unwrapped(argument)
	}
	if options != nil && ast.IsObjectLiteralExpression(options) {
		return options
	}
	return nil
}

// Raw pg options lack the timeout only when they are visible and do not set it.
func pgOptionsLackTimeout(options *ast.Node, typeChecker *checker.Checker) bool {
	literal := literalOptions(options)
	if literal == nil {
		return false
	}
	set, known := coresyntaxast.IsEffectivelySet(literal, pgTimeout, typeChecker)
	return known && !set
}

// `new DataSource({ type: 'postgres', ... })`: TypeORM maps `connectTimeoutMS` to the pool's timeout and merges
// `extra` over it, so either can set it.
func typeormLacksTimeout(creation *ast.Node, typeChecker *checker.Checker) bool {
	options := literalOptions(astkit.RawArgument(creation, 0))
	if options == nil || !ruleresource.DeclaredIn(creation, typeChecker, typeormPackages) {
		return false
	}
	typeProperty, typeUnknown := coresyntaxast.EffectiveProperty(options, "type", nil, 0)
	if typeUnknown || typeProperty == nil || !ast.IsPropertyAssignment(typeProperty) {
		return false
	}
	kind := unwrapped(typeProperty.Initializer())
	if !ast.IsStringLiteralLike(kind) || kind.Text() != "postgres" {
		return false
	}
	// `extra` is merged last, so a `connectionTimeoutMillis` written there wins over `connectTimeoutMS`.
	extra, extraUnknown := coresyntaxast.EffectiveProperty(options, "extra", nil, 0)
	if extraUnknown || (extra != nil && !ast.IsPropertyAssignment(extra)) {
		return false
	}
	var extraOptions *ast.Node
	if extra != nil {
		extraOptions = literalOptions(extra.Initializer())
	}
	if extra != nil && extraOptions == nil {
		return false
	}
	if extraOptions != nil {
		timeoutProperty, timeoutUnknown := coresyntaxast.EffectiveProperty(extraOptions, pgTimeout, nil, 0)
		if timeoutProperty != nil || timeoutUnknown {
			set, known := coresyntaxast.IsEffectivelySet(extraOptions, pgTimeout, typeChecker)
			return known && !set
		}
	}
	set, known := coresyntaxast.IsEffectivelySet(options, "connectTimeoutMS", typeChecker)
	return known && !set
}

// `drizzle(url)` and `drizzle({ connection })` from drizzle-orm/node-postgres create the pool themselves; given a
// `client` they reuse it, and a pool the caller built is checked where it is constructed.
func drizzleLacksTimeout(creation *ast.Node, typeChecker *checker.Checker) bool {
	config := astkit.RawArgument(creation, 0)
	if config == nil || !ruleresource.DeclaredIn(creation, typeChecker, drizzlePackages) {
		return false
	}
	value := unwrapped(config)
	options := literalOptions(value)
	if options == nil {
		return typeChecker.GetTypeAtLocation(value).Flags()&checker.TypeFlagsStringLike != 0
	}
	connection, connectionUnknown := coresyntaxast.EffectiveProperty(options, "connection", nil, 0)
	if connection == nil || connectionUnknown {
		return false
	}
	if !ast.IsPropertyAssignment(connection) && !ast.IsShorthandPropertyAssignment(connection) {
		return false
	}
	client, clientUnknown := coresyntaxast.EffectiveProperty(options, "client", nil, 0)
	if client != nil || clientUnknown {
		return false
	}
	var target *ast.Node
	if ast.IsPropertyAssignment(connection) {
		target = unwrapped(connection.Initializer())
	} else {
		target = connection.Name()
	}
	if typeChecker.GetTypeAtLocation(target).Flags()&checker.TypeFlagsStringLike != 0 {
		return true
	}
	return pgOptionsLackTimeout(target, typeChecker)
}

const typeormMessage = "This TypeORM postgres data source sets no connectTimeoutMS, so its pg pool keeps the default of 0 and waits forever for a connection. Choose a timeout that fits the caller’s connection acquisition budget."
const drizzleMessage = "This drizzle() call builds a pg pool without connectionTimeoutMillis, whose default of 0 waits forever. Pass `connection` options with a timeout, or a pool configured with one."

func checkWrappedPoolTimeouts(context *rule.Context, file string) []*rule.Finding {
	sourceFile := context.File
	typeChecker := context.Checker
	typeorm, drizzle := poolWrapperMentions(sourceFile.Text())
	if !typeorm && !drizzle {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		message := ""
		if typeorm && ast.IsNewExpression(node) && typeormLacksTimeout(node, typeChecker) {
			message = typeormMessage
		} else if drizzle && ast.IsCallExpression(node) && drizzleLacksTimeout(node, typeChecker) {
			message = drizzleMessage
		}
		if message != "" {
			findings = append(findings, coreresource.FindingAt(sourceFile, file, node, "pool-without-connection-timeout", message))
		}
		return false
	}, nil)
	return findings
}
