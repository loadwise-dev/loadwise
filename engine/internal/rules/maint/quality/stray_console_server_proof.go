package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// noServerProofReason: importing a Node module is what a build step, a task and a server have in common.
const noServerProofReason = "Nothing in this file shows that it runs inside a long-running server, so its output may be meant for whoever runs it."

var (
	// Frameworks, transports, queues and databases of a running service.
	servicePackages = jskit.NewSet("express", "fastify", "koa", "hono", "restify", "polka", "h3", "elysia", "egg", "moleculer",
		"next", "next-auth", "nitropack", "passport", "ws", "socket.io", "uWebSockets.js", "routing-controllers", "type-graphql",
		"graphql-yoga", "apollo-server", "apollo-server-express", "bull", "bullmq", "amqplib", "amqp-connection-manager", "kafkajs",
		"ioredis", "redis", "nats", "node-cron", "agenda", "aws-lambda", "mongoose", "typeorm", "sequelize", "knex", "pg", "mysql2",
		"mongodb", "http-proxy", "http-proxy-middleware", "http", "node:http", "http2", "node:http2", "discord.js", "mqtt", "pg-boss")
	serviceScopes = []string{"@nestjs/", "@fastify/", "@hono/", "@hapi/", "@apollo/server", "@trpc/server", "@midwayjs/", "@adonisjs/",
		"@feathersjs/", "@koa/", "@temporalio/", "@socket.io/", "@sveltejs/kit", "@remix-run/node", "@tsed/", "@strapi/", "@payloadcms/",
		"@mikro-orm/", "@opentelemetry/", "meteor/", "next/", "hono/", "fastify-", "express-", "koa-", "firebase-functions", "@google-cloud/functions-framework",
		"@azure/functions", "@grpc/", "@slack/bolt", "telegraf"}
	// Seed scripts and one-off tasks import these as well, so they prove a server only in a module that others import.
	databaseScopes = []string{"@prisma/client", "drizzle-orm"}
	// A folder named for a part of a service. `services` and `lib` hold shared code of every kind of program.
	serviceFolder = regexp.MustCompile(`(?i)(?:^|/)(?:[\w.-]+[-_.])?(?:server(?:[-_.][\w-]+)?|backend|api|gateway|routes?|routers?|controllers?|middlewares?|resolvers?|webhooks?|lambdas?|workers?|bridge)/`)
	// The file already logs through a logger, so its console calls stand beside structured ones.
	usedLogger      = regexp.MustCompile(`\b(?:logger|log)\??\.(?:info|debug|warn|error|fatal|trace|verbose)\(|\b(?:getLogger|createLogger)\(`)
	routeMethods    = jskit.NewSet("get", "post", "put", "patch", "delete", "all", "use", "route")
	servingRuntimes = jskit.NewSet("Bun", "Deno")
	requestNames    = jskit.NewSet("req", "request", "_req", "_request")
	responseNames   = jskit.NewSet("res", "response", "reply", "_res", "_response", "h", "ctx")
)

// lacksServerProof is true for a file with no positive sign of a service: a service package, a request handler, a
// server directive, a logger it already uses, or an importable module in a folder named for a part of a service.
func lacksServerProof(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) bool {
	if importsLogger(sourceFile) || usedLogger.MatchString(sourceFile.Text()) || importsPackage(sourceFile, isServicePackage) || hasServerDirective(sourceFile) {
		return false
	}
	importable := exportsSomething(sourceFile) || strings.Contains(sourceFile.Text(), "module.exports") || strings.Contains(sourceFile.Text(), "exports.")
	if importable && (serviceFolder.MatchString(file) || importsPackage(sourceFile, isDatabasePackage)) {
		return false
	}
	return !belongsToService(fileSystem, sourceFile, importable) && !handlesRequests(sourceFile) && !startsService(sourceFile)
}

// belongsToService is true for an importable module of a package built on a service framework, for a desktop
// application, whose main process runs as long as a server does, and for a package that lists no dependencies and so
// gives no reason to doubt what the file looks like.
func belongsToService(fileSystem vfs.FS, sourceFile *ast.SourceFile, importable bool) bool {
	directory := tspath.GetDirectoryPath(system.NormalizeSlashes(sourceFile.FileName()))
	if importable && remembered(fileSystem, "service-package", directory, dependsOnService) {
		return true
	}
	return remembered(fileSystem, "desktop-or-unknown", directory, func(files vfs.FS, folder string) bool {
		dependencies := nearestDependencies(files, folder)
		return dependencies.Len() == 0 || dependencies.Has("electron")
	})
}

// dependsOnService reads what the package needs at run time: a development server is a tool, and so is its package.
func dependsOnService(fileSystem vfs.FS, folder string) bool {
	root, found := frontendlifecycle.NearestPackageRoot(fileSystem, folder)
	if !found {
		return false
	}
	parsed, err := system.ParseJsonFileOrdered(fileSystem, tspath.CombinePaths(root, "package.json"))
	manifest, isObject := parsed.(*jskit.Map[string, any])
	if err != nil || !isObject {
		return false
	}
	return slices.ContainsFunc([]string{"dependencies", "peerDependencies"}, func(field string) bool {
		section, _ := manifest.Get(field)
		packages, listed := section.(*jskit.Map[string, any])
		return listed && slices.ContainsFunc(packages.Keys(), func(name string) bool {
			return isServicePackage(name) || isDatabasePackage(name)
		})
	})
}

// nearestDependencies skips a manifest that only sets the module type of its folder.
func nearestDependencies(fileSystem vfs.FS, folder string) *jskit.Set[string] {
	for {
		root, found := frontendlifecycle.NearestPackageRoot(fileSystem, folder)
		if !found {
			return jskit.NewSet[string]()
		}
		dependencies := frontendlifecycle.ManifestDependencies(fileSystem, root)
		folder = tspath.GetDirectoryPath(root)
		if dependencies.Len() > 0 || folder == root {
			return dependencies
		}
	}
}

func isServicePackage(module string) bool {
	return servicePackages.Has(module) || startsWithAny(module, serviceScopes)
}

func isDatabasePackage(module string) bool {
	return startsWithAny(module, databaseScopes)
}

func startsWithAny(module string, scopes []string) bool {
	return slices.ContainsFunc(scopes, func(scope string) bool { return strings.HasPrefix(module, scope) })
}

func importsPackage(sourceFile *ast.SourceFile, isWanted func(module string) bool) bool {
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		if ast.IsImportDeclaration(statement) {
			return ast.IsStringLiteral(statement.ModuleSpecifier()) && isWanted(statement.ModuleSpecifier().Text())
		}
		if !ast.IsVariableStatement(statement) {
			return false
		}
		return slices.ContainsFunc(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, func(declaration *ast.Node) bool {
			return isWanted(requiredPackage(declaration.Initializer()))
		})
	})
}

// requiredPackage is the module of `require('x')`, also when it is called or read from at once.
func requiredPackage(value *ast.Node) string {
	for value != nil && (ast.IsCallExpression(value) || ast.IsPropertyAccessExpression(value)) {
		if ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) && value.Expression().Text() == "require" {
			if arguments := tsx.Arguments(value); len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0]) {
				return arguments[0].Text()
			}
			return ""
		}
		value = value.Expression()
	}
	return ""
}

func hasServerDirective(sourceFile *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsExpressionStatement(statement) || !ast.IsStringLiteral(statement.Expression()) {
			return false
		}
		if statement.Expression().Text() == "use server" {
			return true
		}
	}
	return false
}

// handlesRequests finds a `(req, res)` handler, a route, or a server that is created or told to listen.
func handlesRequests(sourceFile *ast.SourceFile) bool {
	return maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) {
				if registersRoute(callee, tsx.Arguments(node)) || startsServer(callee, tsx.Arguments(node)) {
					return model.WalkStepStop
				}
				callee = callee.Name()
			}
			if ast.IsIdentifier(callee) && callee.Text() == "createServer" {
				return model.WalkStepStop
			}
		}
		if ast.IsFunctionLike(node) && takesRequest(tsx.Parameters(node)) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// registersRoute is `app.get('/orders', ...)`, on whatever framework's application or router.
func registersRoute(callee *ast.Node, arguments []*ast.Node) bool {
	return routeMethods.Has(callee.Name().Text()) && len(arguments) > 1 && ast.IsStringLiteralLike(arguments[0]) &&
		strings.HasPrefix(arguments[0].Text(), "/")
}

// startsServer is `app.listen(3000)`, `server.listen({ port })`, `Bun.serve(...)` or `Deno.serve(...)`. An event bus and
// a router history have a listen method too, but take no port.
func startsServer(callee *ast.Node, arguments []*ast.Node) bool {
	switch callee.Name().Text() {
	case "serve":
		return ast.IsIdentifier(callee.Expression()) && servingRuntimes.Has(callee.Expression().Text())
	case "listen":
		return len(arguments) > 0 && !ast.IsFunctionLike(arguments[0]) && (ast.IsNumericLiteral(arguments[0]) || namesPort(arguments[0]))
	}
	return false
}

// namesPort finds `PORT`, `config.port`, `httpPort` or `{ port: 80 }` in an expression.
func namesPort(expression *ast.Node) bool {
	return maintanalysis.SearchNodes(expression, func(part *ast.Node) model.WalkStep {
		if ast.IsIdentifier(part) {
			if words := nameWords(part.Text()); len(words) > 0 && words[len(words)-1] == "port" {
				return model.WalkStepStop
			}
		}
		return model.WalkStepContinue
	})
}

func takesRequest(parameters []*ast.Node) bool {
	return len(parameters) > 1 && ast.IsIdentifier(parameters[0].Name()) && ast.IsIdentifier(parameters[1].Name()) &&
		requestNames.Has(parameters[0].Name().Text()) && responseNames.Has(parameters[1].Name().Text())
}
