package agentreview

// The triage decision criteria: what makes a finding of a rule worth acting on and what makes it not worth it.

type decisionCriteria struct{ actWhen, skipWhen string }

var ruleCriteria = map[string]decisionCriteria{
	"unbounded-module-cache": {
		"Keys come from request data, user ids or other open-ended input in a long-running server process.",
		"Keys come from a fixed set (config names, locales, enum values), the process is short-lived, or entries are evicted.",
	},
	"array-repeated-find": {
		"Both the searched array and the number of searches can reach hundreds or more on a real path.",
		"Either side is small or fixed (a few options, a page of rows), or the lookup runs once per request.",
	},
	"json-stringify-in-loop": {
		"The same unchanged value is serialized on every iteration of a large or hot loop.",
		"Each iteration serializes a different item (output, logging, request bodies), or the loop is small or rare.",
	},
	"frontend-navigation-without-link": {
		"The target is a public page that crawlers or users should reach as a real link.",
		"The target is a signed-in app route (including \"Go to dashboard\" to `/`), a modal flow or an action.",
	},
	"prisma-wide-projection": {
		"The query returns many rows or large columns (text, JSON, blobs) the caller never reads.",
		"The query returns one or a few rows, the model is narrow, or callers use most fields.",
	},
	"loop-copy-accumulator": {
		"The loop runs over input that can be large and each step copies the whole accumulated result.",
		"The loop bound is small or fixed, keys repeat so the result stays small, or earlier versions are read elsewhere.",
	},
	"reduce-copy-accumulator": {
		"The reduced array can be large and each step spreads the whole accumulator into a new copy.",
		"The input is small or fixed, repeated keys keep the result small, or another part of the code keeps intermediate results.",
	},
	"node-sync-fs-in-async": {
		"The sync call runs per request or job in a server that handles concurrent work.",
		"It runs at startup, in a CLI, build script, test or migration, or reads a tiny local file once.",
	},
	"prisma-query-in-loop": {
		"The loop runs per request over input that can hold many items and each query is independent.",
		"The loop is bounded to a few items, Prisma batches the calls, or each write depends on the previous result or must stay ordered.",
	},
	"sequential-http-in-loop": {
		"Independent calls run one after another over a list that can be long on a user-facing path.",
		"Order matters, the API is rate-limited or paginated by cursor, the list is small, or it runs in a background script.",
	},
	"react-missing-cleanup": {
		"A subscription, timer or listener outlives the component and keeps firing or leaking after unmount.",
		"The component lives for the whole app, the effect runs once on a singleton, or cleanup happens elsewhere.",
	},
	"json-parse-unguarded": {
		"The text comes from a request, file, queue or third party and a parse error would crash or 500.",
		"The text was produced by the same code (JSON.stringify), a validated source, or an outer handler catches it.",
	},
	"swallowed-error": {
		"The catch hides a failure that leaves data wrong or a caller believing the operation succeeded.",
		"The failure is expected and harmless (optional cleanup, feature detection, best-effort cache or telemetry).",
	},
	"async-promise-executor": {
		"An await inside the executor can reject and leave the outer promise pending or the rejection unhandled.",
		"Every awaited call is wrapped so failures reject the outer promise.",
	},
	"unchecked-json-cast": {
		"Untrusted input (request body, webhook, external API) is cast to a type without validation.",
		"The source is trusted and versioned with the code (own config, own storage) or validated upstream.",
	},
	"unbounded-promise-all": {
		"The input list can be large (user data, table rows) and each promise opens a connection or request.",
		"The list is small or capped, or a pool, queue or limiter bounds concurrency before the promises start.",
	},
	"throw-non-error": {
		"A string or literal is thrown and reaches generic logging or handlers that expect a stack.",
		"The thrown object is a deliberate error contract whose fields (status, message) the catcher reads.",
	},
	"unguarded-boundary-access": {
		"External input can be missing or malformed on a reachable path and the access would throw.",
		"Validation, a schema or a type guard already narrows the value on every path to this access.",
	},
	"ssrf-redirect-bypass": {
		"A user-supplied URL is checked once but the client follows redirects to unchecked hosts.",
		"The URL is fixed or admin-configured, or redirects are disabled or revalidated.",
	},
	"open-redirect": {
		"A request parameter decides an external redirect target without an allowlist or same-origin check.",
		"The target is a relative path, validated against an allowlist, or set by trusted configuration.",
	},
	"postmessage-missing-origin-check": {
		"The handler acts on message data (navigation, auth, DOM writes) without checking event.origin.",
		"The handler only reads harmless data, checks event.source, or listens on a private channel.",
	},
	"auth-route-without-rate-limit": {
		"A public login, signup, reset or code-verification route has no rate limit anywhere in front of it.",
		"A gateway, middleware, WAF or the auth provider already limits attempts, or the route is internal.",
	},
	"ssrf-request-url": {
		"A user-controlled URL or host reaches a server-side request without an allowlist.",
		"The URL is fixed, admin-configured, or validated against allowed hosts before the request.",
	},
	"node-callback-api": {
		"Code is being rewritten nearby and the callback API complicates error handling.",
		"The callback form is working, isolated, or required by the surrounding API; churn outweighs the gain.",
	},
	"array-repeated-membership": {
		"Both the list and the number of membership checks can be large on a real path.",
		"The list holds a handful of fixed values.",
	},
	"orm-deep-offset": {
		"Users can request deep pages of a large table.",
		"The offset is capped or the table stays small.",
	},
	"orm-cartesian-include": {
		"Several to-many relations with many children each are joined in one query.",
		"The relations hold a few rows per parent.",
	},
	"node-event-listener-leak": {
		"Listeners are added per request or call to a long-lived emitter and never removed.",
		"The emitter is short-lived or the listener is removed on every path.",
	},
	"node-sync-compression-in-async": {
		"Large payloads are compressed synchronously per request in a concurrent server.",
		"Inputs are small or the code runs in a script or worker.",
	},
	"json-roundtrip-clone": {
		"Large objects are cloned this way on a hot path.",
		"The value is small, cloned rarely, or the JSON conversion is the intended normalization.",
	},
	"http-call-without-timeout": {
		"A server-side call (including serverless routes and cron jobs) can hang without a handled deadline.",
		"The call runs in the browser, uploads a user file of arbitrary size, or the client sets a default timeout.",
	},
	"floating-promise": {
		"A rejection would go unhandled or the caller relies on the work having finished.",
		"The promise is fire-and-forget by design and handles its own rejection.",
	},
	"async-callback-unhandled-rejection": {
		"The caller ignores the returned promise and the callback can reject.",
		"The caller awaits the callback or the callback catches its own errors.",
	},
	"async-route-unhandled-rejection": {
		"The framework version does not forward async handler rejections and the handler can throw.",
		"The framework (Express 5, Fastify, Nest) or a wrapper already forwards rejections.",
	},
	"error-rethrown-without-cause": {
		"Debugging this failure needs the original stack, which the new error drops.",
		"The original error is logged or attached elsewhere, or the message deliberately hides internals.",
	},
}

var (
	queryInLoopCriteria = decisionCriteria{
		"The loop runs per request over input that can hold many items and the queries could be one set query.",
		"The loop is bounded to a few items, results are cached or batched, or each query depends on the previous one.",
	}
	performanceDefaultCriteria = decisionCriteria{
		"Real data sizes or call frequency make the cost visible on a user-facing or high-volume path.",
		"Inputs are small or bounded, or the code runs rarely (startup, scripts, tests, admin tools).",
	}
	reliabilityDefaultCriteria = decisionCriteria{
		"A reachable path with real inputs fails, hangs or corrupts data as the finding describes.",
		"Validation, framework behavior or an outer handler already prevents the failure on every path.",
	}
	otherDefaultCriteria = decisionCriteria{
		"The reported path is reachable with real inputs and the consequence matters for this project.",
		"Project context (configuration, callers, trusted inputs) rules the consequence out.",
	}
)
