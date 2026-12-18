// The request containers a handler parameter can carry (design section 2.2): which of their fields and
// calls hold client data, keyed by framework type and decorator.
import type { SinkKind, TaintContainer, TaintField } from '../../shared/types.js';

// A container field is either another container, or a tainted value: whole (an object of client
// fields) or a scalar. Fields not listed (req.user, req.session, ctx.state, file.path) are server
// data and stay clean.
const whole: TaintField = { taint: 'whole' };
const scalar: TaintField = { taint: 'scalar' };

const upload: TaintContainer = { fields: { originalname: scalar, mimetype: scalar, buffer: scalar } };
const expressRequest: TaintContainer = {
  fields: {
    body: whole,
    query: whole,
    params: whole,
    headers: whole,
    cookies: whole,
    signedCookies: whole,
    url: scalar,
    originalUrl: scalar,
    path: scalar,
    hostname: scalar,
    file: upload,
    files: { element: upload, fields: {} },
  },
  calls: { get: scalar, header: scalar },
};
const koaRequest: TaintContainer = {
  fields: {
    body: whole,
    query: whole,
    headers: whole,
    header: whole,
    url: scalar,
    originalUrl: scalar,
    path: scalar,
    querystring: scalar,
    search: scalar,
    rawBody: scalar,
    href: scalar,
    host: scalar,
    hostname: scalar,
    files: whole,
  },
  calls: { get: scalar },
};
const koaContext: TaintContainer = {
  fields: { ...koaRequest.fields, params: whole, request: koaRequest, cookies: { calls: { get: scalar } } },
  calls: { get: scalar },
};
const searchParams: TaintContainer = { calls: { get: scalar, getAll: whole } };
const webRequest: TaintContainer = {
  fields: {
    url: scalar,
    headers: { calls: { get: scalar } },
    nextUrl: { fields: { searchParams, pathname: scalar, search: scalar } },
  },
  calls: { json: whole, formData: whole, text: scalar },
};
const honoContext: TaintContainer = {
  fields: {
    req: {
      fields: { url: scalar, path: scalar },
      calls: {
        query: scalar,
        queries: whole,
        param: scalar,
        json: whole,
        header: scalar,
        text: scalar,
        parseBody: whole,
        formData: whole,
        valid: whole,
      },
    },
  },
};
// A server action's `FormData` argument: every entry is client text.
const formData: TaintContainer = { calls: { get: scalar, getAll: whole } };
const oakContext: TaintContainer = {
  fields: {
    request: {
      fields: {
        url: { fields: { searchParams, pathname: scalar, search: scalar } },
        headers: { calls: { get: scalar } },
        body: { calls: { json: whole, text: scalar } },
      },
    },
    cookies: { calls: { get: scalar } },
  },
};
const oakRouterContext: TaintContainer = { fields: { ...oakContext.fields, params: whole } };
const oakModule = /^(?:@oakserver\/oak|(?:jsr:)?@oak\/oak(?:@[^/]+)?(?:\/(context|router))?)$/;
// The second argument of an App Router handler carries the dynamic route segments.
const nextRouteContext: TaintContainer = { fields: { params: whole } };
const trpcOptions: TaintContainer = { fields: { input: whole } };
const remixArguments: TaintContainer = { fields: { request: webRequest, params: whole } };

const nestDecorators: Record<string, ReadonlySet<string>> = {
  '@nestjs/common': new Set([
    'Body',
    'Query',
    'Param',
    'Headers',
    'HostParam',
    'RawBody',
    'Req',
    'Request',
    'UploadedFile',
    'UploadedFiles',
  ]),
  '@nestjs/graphql': new Set(['Args']),
  '@nestjs/websockets': new Set(['MessageBody']),
};
// A pipe that parses the value into a number, boolean, UUID, enum or date leaves no injectable
// text.
const parsingPipes = new Set([
  'ParseIntPipe',
  'ParseFloatPipe',
  'ParseBoolPipe',
  'ParseUUIDPipe',
  'ParseEnumPipe',
  'ParseDatePipe',
]);
const routeMethods = new Set(['get', 'post', 'put', 'patch', 'delete', 'del', 'all', 'use', 'head', 'options']);
// Fastify derives `ip`, `ips` and `protocol` from X-Forwarded-* headers when `trustProxy` is on,
// and `raw` is the Node request. `routerPath` is the matched route pattern, so it stays clean.
const fastifyRequest: TaintContainer = {
  fields: {
    ...expressRequest.fields,
    ip: scalar,
    ips: whole,
    protocol: scalar,
    raw: { fields: { url: scalar, headers: whole } },
  },
  calls: expressRequest.calls,
};
// `origin` and `host` come from the deployment's `ORIGIN` setting or the Host header, not from a
// link, and apps build same-site targets such as `${url.origin}/path` from them, so they stay clean.
const requestUrl: TaintContainer = { fields: { searchParams, pathname: scalar, search: scalar, href: scalar } };
const svelteKitEvent: TaintContainer = {
  fields: {
    request: webRequest,
    params: whole,
    url: requestUrl,
    cookies: { calls: { get: scalar, getAll: whole } },
  },
};
// A universal `load` gets no request or cookies, only the page's route params and URL.
const svelteKitLoadEvent: TaintContainer = { fields: { params: whole, url: requestUrl } };
// A universal load is bundled for the browser too, so it cannot reach SQL, `fs` or other
// server-only sinks; it counts only for a fetch or a redirect, which it also runs on the server
// during the first render.
const universalLoadSinks = new Set<SinkKind>(['url', 'redirect']);
const h3Event: TaintContainer = {
  fields: {
    node: { fields: { req: { fields: { url: scalar, headers: whole } } } },
    context: { fields: { params: whole } },
  },
};
// AdonisJS reads request data through `request` methods; `params` is also on the context itself.
const adonisRequest: TaintContainer = {
  calls: {
    input: scalar,
    param: scalar,
    header: scalar,
    cookie: scalar,
    url: scalar,
    completeUrl: scalar,
    raw: scalar,
    // An explicit key allowlist: its values are still client text, but it is not the whole body.
    only: scalar,
    except: whole,
    all: whole,
    body: whole,
    qs: whole,
    params: whole,
    headers: whole,
  },
};
const adonisContext: TaintContainer = { fields: { request: adonisRequest, params: whole } };
const elysiaContext: TaintContainer = {
  fields: {
    body: whole,
    query: whole,
    params: whole,
    headers: whole,
    cookie: whole,
    request: webRequest,
    path: scalar,
  },
};
const hapiRequest: TaintContainer = {
  fields: {
    payload: whole,
    query: whole,
    params: whole,
    headers: whole,
    state: whole,
    path: scalar,
    url: { fields: { searchParams, pathname: scalar } },
  },
};

const typedRequests: Record<string, Record<string, TaintContainer>> = {
  express: { Request: expressRequest },
  fastify: { FastifyRequest: fastifyRequest },
  koa: { Context: koaContext, ParameterizedContext: koaContext },
  '@koa/router': { RouterContext: koaContext },
  'koa-router': { RouterContext: koaContext },
  hono: { Context: honoContext },
  'next/server': { NextRequest: webRequest },
  '@sveltejs/kit': { RequestEvent: svelteKitEvent },
  h3: { H3Event: h3Event },
  elysia: { Context: elysiaContext },
  '@hapi/hapi': { Request: hapiRequest },
  '@adonisjs/core/http': { HttpContext: adonisContext },
  '@ioc:Adonis/Core/HttpContext': { HttpContextContract: adonisContext },
};

export {
  whole,
  scalar,
  upload,
  expressRequest,
  koaContext,
  searchParams,
  webRequest,
  honoContext,
  formData,
  oakContext,
  oakRouterContext,
  oakModule,
  nextRouteContext,
  trpcOptions,
  remixArguments,
  nestDecorators,
  parsingPipes,
  routeMethods,
  fastifyRequest,
  requestUrl,
  svelteKitEvent,
  svelteKitLoadEvent,
  universalLoadSinks,
  adonisContext,
  typedRequests,
};
