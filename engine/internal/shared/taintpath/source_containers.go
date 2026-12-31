package taintpath

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// The request containers a handler parameter can carry (design section 2.2): which of their fields and
// calls hold client data, keyed by framework type and decorator.

// namedField is one `name: field` entry of a TS `fields` or `calls` object literal.
type namedField struct {
	name  string
	field *model.TaintField
}

func member(name string, field *model.TaintField) namedField {
	return namedField{name: name, field: field}
}

// fieldMap builds the insertion-ordered form of an object literal of fields.
func fieldMap(entries ...namedField) *jskit.Map[string, *model.TaintField] {
	fields := jskit.NewMap[string, *model.TaintField]()
	for _, item := range entries {
		fields.Set(item.name, item.field)
	}
	return fields
}

// spreadFields is `{ ...source, ...entries }`.
func spreadFields(source *jskit.Map[string, *model.TaintField], entries ...namedField) *jskit.Map[string, *model.TaintField] {
	fields := jskit.NewMap[string, *model.TaintField]()
	source.Each(func(name string, field *model.TaintField) { fields.Set(name, field) })
	for _, item := range entries {
		fields.Set(item.name, item.field)
	}
	return fields
}

// asField is a container used where a field is expected: a field that is another container.
func asField(container *model.TaintContainer) *model.TaintField {
	return &model.TaintField{TaintContainer: *container}
}

// sourceContainerSet holds the source container constants, built once.
type sourceContainerSet struct {
	whole              *model.TaintField
	scalar             *model.TaintField
	upload             *model.TaintContainer
	expressRequest     *model.TaintContainer
	koaRequest         *model.TaintContainer
	koaContext         *model.TaintContainer
	searchParams       *model.TaintContainer
	webRequest         *model.TaintContainer
	honoContext        *model.TaintContainer
	formData           *model.TaintContainer
	oakContext         *model.TaintContainer
	oakRouterContext   *model.TaintContainer
	nextRouteContext   *model.TaintContainer
	trpcOptions        *model.TaintContainer
	remixArguments     *model.TaintContainer
	fastifyRequest     *model.TaintContainer
	requestUrl         *model.TaintContainer
	svelteKitEvent     *model.TaintContainer
	svelteKitLoadEvent *model.TaintContainer
	h3Event            *model.TaintContainer
	adonisContext      *model.TaintContainer
	elysiaContext      *model.TaintContainer
	hapiRequest        *model.TaintContainer
	nextCookies        *model.TaintContainer
	nextHeaders        *model.TaintContainer
	nextPageProps      *model.TaintContainer
	eggInstance        *model.TaintContainer
}

// sourceContainers builds the set on first use. The containers are never changed after they are built, so every
// program shares them as the TS module constants are shared.
var sourceContainers = sync.OnceValue(buildSourceContainers)

func buildSourceContainers() *sourceContainerSet {
	// A container field is either another container, or a tainted value: whole (an object of client
	// fields) or a scalar. Fields not listed (req.user, req.session, ctx.state, file.path) are server
	// data and stay clean.
	whole := &model.TaintField{Taint: model.TaintKindWhole}
	scalar := &model.TaintField{Taint: model.TaintKindScalar}

	upload := &model.TaintContainer{Fields: fieldMap(member("originalname", scalar), member("mimetype", scalar), member("buffer", scalar))}
	expressRequest := &model.TaintContainer{
		Fields: fieldMap(
			member("body", whole),
			member("query", whole),
			member("params", whole),
			member("headers", whole),
			member("cookies", whole),
			member("signedCookies", whole),
			member("url", scalar),
			member("originalUrl", scalar),
			member("path", scalar),
			member("hostname", scalar),
			member("file", asField(upload)),
			member("files", asField(&model.TaintContainer{Element: asField(upload), Fields: fieldMap()})),
		),
		Calls: fieldMap(member("get", scalar), member("header", scalar)),
	}
	koaRequest := &model.TaintContainer{
		Fields: fieldMap(
			member("body", whole),
			member("query", whole),
			member("headers", whole),
			member("header", whole),
			member("url", scalar),
			member("originalUrl", scalar),
			member("path", scalar),
			member("querystring", scalar),
			member("search", scalar),
			member("rawBody", scalar),
			member("href", scalar),
			member("host", scalar),
			member("hostname", scalar),
			member("files", whole),
		),
		Calls: fieldMap(member("get", scalar)),
	}
	koaContext := &model.TaintContainer{
		Fields: spreadFields(koaRequest.Fields,
			member("params", whole),
			member("request", asField(koaRequest)),
			member("cookies", asField(&model.TaintContainer{Calls: fieldMap(member("get", scalar))})),
		),
		Calls: fieldMap(member("get", scalar)),
	}
	searchParams := &model.TaintContainer{
		Calls:   fieldMap(member("get", scalar), member("getAll", whole), member("entries", scalar)),
		Entries: scalar,
	}
	nextCookies := &model.TaintContainer{Calls: fieldMap(member("get", scalar), member("getAll", whole))}
	nextHeaders := &model.TaintContainer{Calls: fieldMap(member("get", scalar), member("entries", scalar)), Entries: scalar}
	webRequest := &model.TaintContainer{
		Fields: fieldMap(
			member("url", scalar),
			member("headers", asField(&model.TaintContainer{Calls: fieldMap(member("get", scalar))})),
			member("nextUrl", asField(&model.TaintContainer{
				Fields: fieldMap(member("searchParams", asField(searchParams)), member("pathname", scalar), member("search", scalar)),
			})),
			member("cookies", asField(nextCookies)),
		),
		Calls: fieldMap(member("json", whole), member("formData", whole), member("text", scalar)),
	}
	honoContext := &model.TaintContainer{
		Fields: fieldMap(
			member("req", asField(&model.TaintContainer{
				Fields: fieldMap(member("url", scalar), member("path", scalar)),
				Calls: fieldMap(
					member("query", scalar),
					member("queries", whole),
					member("param", scalar),
					member("json", whole),
					member("header", scalar),
					member("text", scalar),
					member("parseBody", whole),
					member("formData", whole),
					member("valid", whole),
				),
			})),
		),
	}
	// A server action's `FormData` argument: every entry is client text.
	formData := &model.TaintContainer{
		Calls:   fieldMap(member("get", scalar), member("getAll", whole), member("entries", scalar)),
		Entries: scalar,
	}
	oakContext := &model.TaintContainer{
		Fields: fieldMap(
			member("request", asField(&model.TaintContainer{
				Fields: fieldMap(
					member("url", asField(&model.TaintContainer{
						Fields: fieldMap(member("searchParams", asField(searchParams)), member("pathname", scalar), member("search", scalar)),
					})),
					member("headers", asField(&model.TaintContainer{Calls: fieldMap(member("get", scalar))})),
					member("body", asField(&model.TaintContainer{Calls: fieldMap(member("json", whole), member("text", scalar))})),
				),
			})),
			member("cookies", asField(&model.TaintContainer{Calls: fieldMap(member("get", scalar))})),
		),
	}
	oakRouterContext := &model.TaintContainer{Fields: spreadFields(oakContext.Fields, member("params", whole))}
	// The second argument of an App Router handler carries the dynamic route segments.
	nextRouteContext := &model.TaintContainer{Fields: fieldMap(member("params", whole))}
	nextPageProps := &model.TaintContainer{Fields: fieldMap(member("params", whole), member("searchParams", whole))}
	trpcOptions := &model.TaintContainer{Fields: fieldMap(member("input", whole))}
	remixArguments := &model.TaintContainer{Fields: fieldMap(member("request", asField(webRequest)), member("params", whole))}

	// Fastify derives `ip`, `ips` and `protocol` from X-Forwarded-* headers when `trustProxy` is on,
	// and `raw` is the Node request. `routerPath` is the matched route pattern, so it stays clean.
	fastifyRequest := &model.TaintContainer{
		Fields: spreadFields(expressRequest.Fields,
			member("ip", scalar),
			member("ips", whole),
			member("protocol", scalar),
			member("raw", asField(&model.TaintContainer{Fields: fieldMap(member("url", scalar), member("headers", whole))})),
		),
		Calls: expressRequest.Calls,
	}
	// `origin` and `host` come from the deployment's `ORIGIN` setting or the Host header, not from a
	// link, and apps build same-site targets such as `${url.origin}/path` from them, so they stay clean.
	requestUrl := &model.TaintContainer{
		Fields: fieldMap(member("searchParams", asField(searchParams)), member("pathname", scalar), member("search", scalar), member("href", scalar)),
	}
	svelteKitEvent := &model.TaintContainer{
		Fields: fieldMap(
			member("request", asField(webRequest)),
			member("params", whole),
			member("url", asField(requestUrl)),
			member("cookies", asField(&model.TaintContainer{Calls: fieldMap(member("get", scalar), member("getAll", whole))})),
		),
	}
	// A universal `load` gets no request or cookies, only the page's route params and URL.
	svelteKitLoadEvent := &model.TaintContainer{Fields: fieldMap(member("params", whole), member("url", asField(requestUrl)))}
	h3Event := &model.TaintContainer{
		Fields: fieldMap(
			member("node", asField(&model.TaintContainer{
				Fields: fieldMap(member("req", asField(&model.TaintContainer{Fields: fieldMap(member("url", scalar), member("headers", whole))}))),
			})),
			member("context", asField(&model.TaintContainer{Fields: fieldMap(member("params", whole))})),
		),
	}
	// AdonisJS reads request data through `request` methods; `params` is also on the context itself.
	adonisRequest := &model.TaintContainer{
		Calls: fieldMap(
			member("input", scalar),
			member("param", scalar),
			member("header", scalar),
			member("cookie", scalar),
			member("url", scalar),
			member("completeUrl", scalar),
			member("raw", scalar),
			// An explicit key allowlist: its values are still client text, but it is not the whole body.
			member("only", scalar),
			member("except", whole),
			member("all", whole),
			member("body", whole),
			member("qs", whole),
			member("params", whole),
			member("headers", whole),
		),
	}
	adonisContext := &model.TaintContainer{Fields: fieldMap(member("request", asField(adonisRequest)), member("params", whole))}
	elysiaContext := &model.TaintContainer{
		Fields: fieldMap(
			member("body", whole),
			member("query", whole),
			member("params", whole),
			member("headers", whole),
			member("cookie", whole),
			member("request", asField(webRequest)),
			member("path", scalar),
		),
	}
	hapiRequest := &model.TaintContainer{
		Fields: fieldMap(
			member("payload", whole),
			member("query", whole),
			member("params", whole),
			member("headers", whole),
			member("state", whole),
			member("path", scalar),
			member("url", asField(&model.TaintContainer{Fields: fieldMap(member("searchParams", asField(searchParams)), member("pathname", scalar))})),
		),
	}
	return &sourceContainerSet{
		whole:              whole,
		scalar:             scalar,
		upload:             upload,
		expressRequest:     expressRequest,
		koaRequest:         koaRequest,
		koaContext:         koaContext,
		searchParams:       searchParams,
		webRequest:         webRequest,
		honoContext:        honoContext,
		formData:           formData,
		oakContext:         oakContext,
		oakRouterContext:   oakRouterContext,
		nextRouteContext:   nextRouteContext,
		trpcOptions:        trpcOptions,
		remixArguments:     remixArguments,
		fastifyRequest:     fastifyRequest,
		requestUrl:         requestUrl,
		svelteKitEvent:     svelteKitEvent,
		svelteKitLoadEvent: svelteKitLoadEvent,
		h3Event:            h3Event,
		adonisContext:      adonisContext,
		elysiaContext:      elysiaContext,
		hapiRequest:        hapiRequest,
		nextCookies:        nextCookies,
		nextHeaders:        nextHeaders,
		nextPageProps:      nextPageProps,
		eggInstance:        &model.TaintContainer{Fields: fieldMap(member("ctx", asField(koaContext)))},
	}
}

// HonoContext is the TS const honoContext. It is a function, not a package variable, so that nothing
// is built at start-up and no mutable package state exists; callers write HonoContext().
func HonoContext() *model.TaintContainer {
	return sourceContainers().honoContext
}

// KoaContext identifies the existing Koa request model for response checks.
func KoaContext() *model.TaintContainer {
	return sourceContainers().koaContext
}

var oakModule = jsre.MustCompile(`^(?:@oakserver\/oak|(?:jsr:)?@oak\/oak(?:@[^/]+)?(?:\/(context|router))?)$`, "")

// isNestDecorator is `nestDecorators[module]?.has(name)`.
func isNestDecorator(module string, name string) bool {
	switch module {
	case "@nestjs/common":
		switch name {
		case "Body", "Query", "Param", "Headers", "HostParam", "RawBody", "Req", "Request", "UploadedFile", "UploadedFiles":
			return true
		}
	case "@nestjs/graphql":
		return name == "Args"
	case "@nestjs/websockets":
		return name == "MessageBody"
	}
	return false
}

// A pipe that parses the value into a number, boolean, UUID, enum or date leaves no injectable
// text.
func isParsingPipeName(name string) bool {
	switch name {
	case "ParseIntPipe", "ParseFloatPipe", "ParseBoolPipe", "ParseUUIDPipe", "ParseEnumPipe", "ParseDatePipe":
		return true
	}
	return false
}

func isRouteMethod(name string) bool {
	switch name {
	case "get", "post", "put", "patch", "delete", "del", "all", "use", "head", "options":
		return true
	}
	return false
}

// A universal load is bundled for the browser too, so it cannot reach SQL, `fs` or other
// server-only sinks; it counts only for a fetch or a redirect, which it also runs on the server
// during the first render.
func isUniversalLoadSink(sinkKind model.SinkKind) bool {
	return sinkKind == model.SinkKindURL || sinkKind == model.SinkKindRedirect
}

// typedRequest is `typedRequests[module]?.[exported]`; nil when undefined.
func typedRequest(module string, exported string) *model.TaintContainer {
	containers := sourceContainers()
	switch module {
	case "express":
		if exported == "Request" {
			return containers.expressRequest
		}
	case "fastify":
		if exported == "FastifyRequest" {
			return containers.fastifyRequest
		}
	case "koa":
		if exported == "Context" || exported == "ParameterizedContext" {
			return containers.koaContext
		}
	case "@koa/router", "koa-router":
		if exported == "RouterContext" {
			return containers.koaContext
		}
	case "hono":
		if exported == "Context" {
			return containers.honoContext
		}
	case "next/server":
		if exported == "NextRequest" {
			return containers.webRequest
		}
	case "@sveltejs/kit":
		if exported == "RequestEvent" {
			return containers.svelteKitEvent
		}
	case "h3":
		if exported == "H3Event" {
			return containers.h3Event
		}
	case "elysia":
		if exported == "Context" {
			return containers.elysiaContext
		}
	case "@hapi/hapi":
		if exported == "Request" {
			return containers.hapiRequest
		}
	case "@adonisjs/core/http":
		if exported == "HttpContext" {
			return containers.adonisContext
		}
	case "@ioc:Adonis/Core/HttpContext":
		if exported == "HttpContextContract" {
			return containers.adonisContext
		}
	}
	return nil
}
