// Decision criteria an agent applies to one finding during `loadwise agent triage`. Static rules are usually right
// about the pattern and often wrong about whether it matters, so each rule states what makes the finding worth
// acting on and what makes it not worth it. The policies follow the rule pages and the corpus label reviews
// (bench/corpus/reviews/label-consistency-0.13.md).

/** What decides between acting on a finding and recording it as intentional or a false positive. */
interface DecisionCriteria {
  actWhen: string;
  skipWhen: string;
}

const criteria = new Map<string, DecisionCriteria>([
  // performance, hidden by default
  [
    'unbounded-module-cache',
    {
      actWhen: 'Keys come from request data, user ids or other open-ended input in a long-running server process.',
      skipWhen:
        'Keys come from a fixed set (config names, locales, enum values), the process is short-lived, or entries are evicted.',
    },
  ],
  [
    'array-repeated-find',
    {
      actWhen: 'Both the searched array and the number of searches can reach hundreds or more on a real path.',
      skipWhen: 'Either side is small or fixed (a few options, a page of rows), or the lookup runs once per request.',
    },
  ],
  [
    'json-stringify-in-loop',
    {
      actWhen: 'The same unchanged value is serialized on every iteration of a large or hot loop.',
      skipWhen:
        'Each iteration serializes a different item (output, logging, request bodies), or the loop is small or rare.',
    },
  ],
  [
    'frontend-navigation-without-link',
    {
      actWhen: 'The target is a public page that crawlers or users should reach as a real link.',
      skipWhen: 'The target is a signed-in app route (including "Go to dashboard" to `/`), a modal flow or an action.',
    },
  ],
  [
    'prisma-wide-projection',
    {
      actWhen: 'The query returns many rows or large columns (text, JSON, blobs) the caller never reads.',
      skipWhen: 'The query returns one or a few rows, the model is narrow, or callers use most fields.',
    },
  ],
  [
    'loop-copy-accumulator',
    {
      actWhen: 'The loop runs over input that can be large and each step copies the whole accumulated result.',
      skipWhen:
        'The loop bound is small or fixed, keys repeat so the result stays small, or earlier versions are read elsewhere.',
    },
  ],
  [
    'reduce-copy-accumulator',
    {
      actWhen: 'The reduced array can be large and each step spreads the whole accumulator into a new copy.',
      skipWhen:
        'The input is small or fixed, repeated keys keep the result small, or another part of the code keeps intermediate results.',
    },
  ],
  [
    'node-sync-fs-in-async',
    {
      actWhen: 'The sync call runs per request or job in a server that handles concurrent work.',
      skipWhen: 'It runs at startup, in a CLI, build script, test or migration, or reads a tiny local file once.',
    },
  ],
  [
    'prisma-query-in-loop',
    {
      actWhen: 'The loop runs per request over input that can hold many items and each query is independent.',
      skipWhen:
        'The loop is bounded to a few items, Prisma batches the calls, or each write depends on the previous result or must stay ordered.',
    },
  ],
  [
    'sequential-http-in-loop',
    {
      actWhen: 'Independent calls run one after another over a list that can be long on a user-facing path.',
      skipWhen:
        'Order matters, the API is rate-limited or paginated by cursor, the list is small, or it runs in a background script.',
    },
  ],
  [
    'react-missing-cleanup',
    {
      actWhen: 'A subscription, timer or listener outlives the component and keeps firing or leaking after unmount.',
      skipWhen:
        'The component lives for the whole app, the effect runs once on a singleton, or cleanup happens elsewhere.',
    },
  ],
  // reliability, hidden by default
  [
    'json-parse-unguarded',
    {
      actWhen: 'The text comes from a request, file, queue or third party and a parse error would crash or 500.',
      skipWhen:
        'The text was produced by the same code (JSON.stringify), a validated source, or an outer handler catches it.',
    },
  ],
  [
    'swallowed-error',
    {
      actWhen: 'The catch hides a failure that leaves data wrong or a caller believing the operation succeeded.',
      skipWhen:
        'The failure is expected and harmless (optional cleanup, feature detection, best-effort cache or telemetry).',
    },
  ],
  [
    'async-promise-executor',
    {
      actWhen:
        'An await inside the executor can reject and leave the outer promise pending or the rejection unhandled.',
      skipWhen: 'Every awaited call is wrapped so failures reject the outer promise.',
    },
  ],
  [
    'unchecked-json-cast',
    {
      actWhen: 'Untrusted input (request body, webhook, external API) is cast to a type without validation.',
      skipWhen: 'The source is trusted and versioned with the code (own config, own storage) or validated upstream.',
    },
  ],
  [
    'unbounded-promise-all',
    {
      actWhen: 'The input list can be large (user data, table rows) and each promise opens a connection or request.',
      skipWhen:
        'The list is small or capped, or a pool, queue or limiter bounds concurrency before the promises start.',
    },
  ],
  [
    'throw-non-error',
    {
      actWhen: 'A string or literal is thrown and reaches generic logging or handlers that expect a stack.',
      skipWhen: 'The thrown object is a deliberate error contract whose fields (status, message) the catcher reads.',
    },
  ],
  [
    'unguarded-boundary-access',
    {
      actWhen: 'External input can be missing or malformed on a reachable path and the access would throw.',
      skipWhen: 'Validation, a schema or a type guard already narrows the value on every path to this access.',
    },
  ],
  // security, hidden by default
  [
    'ssrf-redirect-bypass',
    {
      actWhen: 'A user-supplied URL is checked once but the client follows redirects to unchecked hosts.',
      skipWhen: 'The URL is fixed or admin-configured, or redirects are disabled or revalidated.',
    },
  ],
  [
    'open-redirect',
    {
      actWhen: 'A request parameter decides an external redirect target without an allowlist or same-origin check.',
      skipWhen: 'The target is a relative path, validated against an allowlist, or set by trusted configuration.',
    },
  ],
  [
    'postmessage-missing-origin-check',
    {
      actWhen: 'The handler acts on message data (navigation, auth, DOM writes) without checking event.origin.',
      skipWhen: 'The handler only reads harmless data, checks event.source, or listens on a private channel.',
    },
  ],
  [
    'auth-route-without-rate-limit',
    {
      actWhen: 'A public login, signup, reset or code-verification route has no rate limit anywhere in front of it.',
      skipWhen: 'A gateway, middleware, WAF or the auth provider already limits attempts, or the route is internal.',
    },
  ],
  [
    'ssrf-request-url',
    {
      actWhen: 'A user-controlled URL or host reaches a server-side request without an allowlist.',
      skipWhen: 'The URL is fixed, admin-configured, or validated against allowed hosts before the request.',
    },
  ],
  // maintainability, hidden by default
  [
    'node-callback-api',
    {
      actWhen: 'Code is being rewritten nearby and the callback API complicates error handling.',
      skipWhen: 'The callback form is working, isolated, or required by the surrounding API; churn outweighs the gain.',
    },
  ],
  // performance, shown by default
  [
    'array-repeated-membership',
    {
      actWhen: 'Both the list and the number of membership checks can be large on a real path.',
      skipWhen: 'The list holds a handful of fixed values.',
    },
  ],
  [
    'orm-deep-offset',
    {
      actWhen: 'Users can request deep pages of a large table.',
      skipWhen: 'The offset is capped or the table stays small.',
    },
  ],
  [
    'orm-cartesian-include',
    {
      actWhen: 'Several to-many relations with many children each are joined in one query.',
      skipWhen: 'The relations hold a few rows per parent.',
    },
  ],
  [
    'node-event-listener-leak',
    {
      actWhen: 'Listeners are added per request or call to a long-lived emitter and never removed.',
      skipWhen: 'The emitter is short-lived or the listener is removed on every path.',
    },
  ],
  [
    'node-sync-compression-in-async',
    {
      actWhen: 'Large payloads are compressed synchronously per request in a concurrent server.',
      skipWhen: 'Inputs are small or the code runs in a script or worker.',
    },
  ],
  [
    'json-roundtrip-clone',
    {
      actWhen: 'Large objects are cloned this way on a hot path.',
      skipWhen: 'The value is small, cloned rarely, or the JSON conversion is the intended normalization.',
    },
  ],
  // reliability, shown by default
  [
    'http-call-without-timeout',
    {
      actWhen: 'A server-side call (including serverless routes and cron jobs) can hang without a handled deadline.',
      skipWhen:
        'The call runs in the browser, uploads a user file of arbitrary size, or the client sets a default timeout.',
    },
  ],
  [
    'floating-promise',
    {
      actWhen: 'A rejection would go unhandled or the caller relies on the work having finished.',
      skipWhen: 'The promise is fire-and-forget by design and handles its own rejection.',
    },
  ],
  [
    'async-callback-unhandled-rejection',
    {
      actWhen: 'The caller ignores the returned promise and the callback can reject.',
      skipWhen: 'The caller awaits the callback or the callback catches its own errors.',
    },
  ],
  [
    'async-route-unhandled-rejection',
    {
      actWhen: 'The framework version does not forward async handler rejections and the handler can throw.',
      skipWhen: 'The framework (Express 5, Fastify, Nest) or a wrapper already forwards rejections.',
    },
  ],
  [
    'error-rethrown-without-cause',
    {
      actWhen: 'Debugging this failure needs the original stack, which the new error drops.',
      skipWhen: 'The original error is logged or attached elsewhere, or the message deliberately hides internals.',
    },
  ],
]);

const queryInLoop: DecisionCriteria = {
  actWhen: 'The loop runs per request over input that can hold many items and the queries could be one set query.',
  skipWhen:
    'The loop is bounded to a few items, results are cached or batched, or each query depends on the previous one.',
};
const performanceDefault: DecisionCriteria = {
  actWhen: 'Real data sizes or call frequency make the cost visible on a user-facing or high-volume path.',
  skipWhen: 'Inputs are small or bounded, or the code runs rarely (startup, scripts, tests, admin tools).',
};
const reliabilityDefault: DecisionCriteria = {
  actWhen: 'A reachable path with real inputs fails, hangs or corrupts data as the finding describes.',
  skipWhen: 'Validation, framework behavior or an outer handler already prevents the failure on every path.',
};
const otherDefault: DecisionCriteria = {
  actWhen: 'The reported path is reachable with real inputs and the consequence matters for this project.',
  skipWhen: 'Project context (configuration, callers, trusted inputs) rules the consequence out.',
};

function decisionCriteria(ruleId: string, checker: string): DecisionCriteria {
  const known = criteria.get(ruleId);
  if (known) return known;
  if (ruleId.endsWith('-query-in-loop')) return queryInLoop;
  if (checker === 'perf') return performanceDefault;
  if (checker === 'rel') return reliabilityDefault;
  return otherDefault;
}

function hasRuleCriteria(ruleId: string): boolean {
  return criteria.has(ruleId);
}

export { decisionCriteria, hasRuleCriteria };
export type { DecisionCriteria };
