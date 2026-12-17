import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, lintWithoutTypes, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'ssrf-request-url';

function expressRoute(body: string, preamble = '') {
  return [
    "import express from 'express';",
    "import axios from 'axios';",
    preamble,
    'const app = express();',
    `app.get('/proxy', async (req, res) => { ${body} });`,
  ].join('\n');
}

const routePrefixLength = "app.get('/proxy', async (req, res) => { ".length;

function findings(source: string, files = stubs.express) {
  return lintBothWays(source, files).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

test('a request URL from the request is reported for fetch, axios and http clients', () => {
  const [direct] = findings(expressRoute('await fetch(req.query.url as string);'));
  assert.match(direct.message, /comes from `req\.query\.url`/);
  assert.equal(direct.contextualReason, undefined);
  assert.equal(findings(expressRoute('const target = req.body.target; await axios.get(target);')).length, 1);
  assert.equal(findings(expressRoute('await axios({ url: req.body.url, method: "get" });')).length, 1);
  assert.equal(
    findings(expressRoute('await api.post(req.body.url, {});', 'const api = axios.create({ timeout: 1000 });')).length,
    1,
  );
  assert.equal(
    findings(expressRoute("https.get({ hostname: req.query.host, path: '/' });", "import https from 'https';")).length,
    1,
  );
});

test('client defaults and trailing request options can supply a destination', () => {
  const imports = "import got from 'got'; import http from 'node:http';";
  const cases: [string, number][] = [
    ["await axios.get('/users', { baseURL: req.query.host });", 1],
    ["await axios.post('/users', {}, { baseURL: req.query.host });", 1],
    ["await axios.post('/users', { baseURL: req.query.host });", 0],
    ["await axios.get('https://fixed.test/users', { baseURL: req.query.host });", 0],
    ["await got('users', { prefixUrl: req.query.host });", 1],
    ["const api = axios.create({ baseURL: req.query.host }); await api.get('/users');", 1],
    [
      "const api = axios.create({ baseURL: req.query.host }); await api.get('/users', { baseURL: 'https://fixed.test' });",
      0,
    ],
    ["const api = got.extend({ prefixUrl: req.query.host }); await api('users');", 1],
    ["http.request('http://fixed.test/', { hostname: req.query.host });", 1],
    ["http.request('http://fixed.test/', { host: req.query.host });", 0],
  ];
  for (const [body, expected] of cases) assert.equal(findings(expressRoute(body, imports)).length, expected, body);
});

test('a host chosen inside a URL template is reported, a path after a fixed origin is not', () => {
  assert.equal(findings(expressRoute('await fetch(`https://${req.query.host}/status`);')).length, 1);
  assert.equal(findings(expressRoute('await fetch(`${req.protocol}://${req.query.host}/status`);')).length, 1);
  assert.equal(findings(expressRoute('await fetch(`https://api.example.com/items/${req.params.id}`);')).length, 0);
  assert.equal(
    findings(expressRoute('await axios.get(`${API}/users/${req.params.id}`);', 'const API = process.env.API_URL;'))
      .length,
    0,
  );
  assert.equal(
    findings(
      expressRoute(
        'const url = `${this_base()}/users/${req.params.id}`; await fetch(url);',
        'declare function this_base(): string;',
      ),
    ).length,
    0,
  );
  assert.equal(findings(expressRoute('await fetch(new URL(`/items/${req.params.id}`, process.env.API));')).length, 0);
  assert.equal(findings(expressRoute('await fetch(new URL(req.query.next as string, process.env.API));')).length, 1);
});

test('an enforced exact host allowlist and SSRF-filtering agents keep the request quiet', () => {
  const allowlisted = [
    'const target = new URL(req.query.url as string);',
    "if (!ALLOWED.has(target.hostname)) return res.status(400).send('no');",
    'await fetch(target);',
  ].join(' ');
  assert.equal(findings(expressRoute(allowlisted, "const ALLOWED = new Set(['api.example.com']);")).length, 0);
  const validated = 'const url = req.body.url; await assertPublicUrl(url); await axios.get(url);';
  assert.equal(
    findings(expressRoute(validated, 'declare function assertPublicUrl(u: string): Promise<void>;')).length,
    1,
  );
  const filteredHttpOnly = 'await axios.get(`http://${req.body.host}/data`, { httpAgent: ssrfFilter(req.body.host) });';
  assert.equal(findings(expressRoute(filteredHttpOnly, "import ssrfFilter from 'ssrf-req-filter';")).length, 1);
  const filteredBoth =
    'await axios.get(req.body.url, { httpAgent: ssrfFilter(req.body.url), httpsAgent: ssrfFilter(req.body.url) });';
  assert.equal(findings(expressRoute(filteredBoth, "import ssrfFilter from 'ssrf-req-filter';")).length, 0);
  const missingHttpsAgent = 'await axios.get(req.body.url, { httpAgent: ssrfFilter(req.body.url) });';
  const missingList = findings(expressRoute(missingHttpsAgent, "import ssrfFilter from 'ssrf-req-filter';"));
  assert.equal(missingList.length, 1);
  const [missing] = missingList;
  assert.deepEqual([missing.ruleId, missing.line, missing.column], [ruleId, 5, 47]);
  const unsupportedOption = 'await axios.get(req.body.url, { agent: ssrfFilter(req.body.url) });';
  const unsupportedList = findings(expressRoute(unsupportedOption, "import ssrfFilter from 'ssrf-req-filter';"));
  assert.equal(unsupportedList.length, 1);
  const [unsupported] = unsupportedList;
  assert.deepEqual([unsupported.ruleId, unsupported.line, unsupported.column], [ruleId, 5, 47]);
  const unsupportedFetch =
    'await fetch(req.body.url, { httpAgent: ssrfFilter(req.body.url), httpsAgent: ssrfFilter(req.body.url) });';
  const fetchFindingList = findings(expressRoute(unsupportedFetch, "import ssrfFilter from 'ssrf-req-filter';"));
  assert.equal(fetchFindingList.length, 1);
  const [fetchFinding] = fetchFindingList;
  assert.deepEqual([fetchFinding.ruleId, fetchFinding.line, fetchFinding.column], [ruleId, 5, 47]);
  const absoluteWithBase =
    'await axios.get(new URL(`https://${req.body.host}/`, "https://base.example"), { httpsAgent: ssrfFilter(req.body.host) });';
  assert.equal(findings(expressRoute(absoluteWithBase, "import ssrfFilter from 'ssrf-req-filter';")).length, 1);
  const pairedAgents =
    'await axios.get(req.body.url, { httpAgent: new RequestFilteringHttpAgent(), httpsAgent: new RequestFilteringHttpsAgent() });';
  const agentImport =
    "import { RequestFilteringHttpAgent, RequestFilteringHttpsAgent } from 'request-filtering-agent';";
  assert.equal(findings(expressRoute(pairedAgents, agentImport)).length, 0);
  const absoluteOverridesBase =
    "await axios.get(`https://${req.body.host}/`, { baseURL: 'http://base.example', httpsAgent: new RequestFilteringHttpsAgent() });";
  assert.equal(findings(expressRoute(absoluteOverridesBase, agentImport)).length, 1);
  assert.equal(
    findings(expressRoute(absoluteOverridesBase.replace('httpsAgent:', 'maxRedirects: 0, httpsAgent:'), agentImport))
      .length,
    0,
  );
  const namespaceSingleton = 'await https.get({ hostname: req.body.host, agent: filtering.globalHttpsAgent });';
  assert.equal(
    findings(
      expressRoute(
        namespaceSingleton,
        "import https from 'node:https'; import * as filtering from 'request-filtering-agent';",
      ),
    ).length,
    0,
  );
  const literalApproved =
    "await axios.get('https://api.example.com/items', { httpAgent: ssrfFilter('https://api.example.com/items') });";
  assert.equal(findings(expressRoute(literalApproved, "import ssrfFilter from 'ssrf-req-filter';")).length, 0);
});

test('an options object that is mutated or aliased no longer proves the SSRF-filtering agents', () => {
  const filterImport = "import ssrfFilter from 'ssrf-req-filter';";
  const agents = '{ httpAgent: ssrfFilter(req.body.url), httpsAgent: ssrfFilter(req.body.url) }';
  const unchanged = `const options = ${agents}; await axios.get(req.body.url, options);`;
  assert.equal(findings(expressRoute(unchanged, filterImport)).length, 0);
  const typeQuery = `const options = ${agents}; type Options = typeof options; await axios.get(req.body.url, options);`;
  assert.equal(findings(expressRoute(typeQuery, filterImport)).length, 0);
  const readOnlyReuse = [
    `const options = ${agents}; await axios.get(req.body.url, options); await axios.post(req.body.url, {}, options);`,
    `const options = ${agents}; if (req.body.flag) { await axios.get(req.body.url, options); } else { await axios.post(req.body.url, {}, options); }`,
    `const options = ${agents}; console.log(options); await axios.get(req.body.url, options);`,
    `const options = ${agents}; const { httpAgent } = options; await axios.get(req.body.url, options);`,
    `const options: Record<string, unknown> = ${agents}; if (req.body.token) options.headers = { Authorization: 'Bearer ' + req.body.token }; await axios.get(req.body.url, options);`,
    `const options: Record<string, unknown> = ${agents}; options['timeout'] = 1000; delete options.headers; await axios.get(req.body.url, options);`,
  ];
  for (const body of readOnlyReuse) assert.equal(findings(expressRoute(body, filterImport)).length, 0, body);
  const freshPerIteration = `for (let i = 0; i < 2; i++) { const options: Record<string, unknown> = ${agents}; await axios.get(req.body.url, options); options.httpsAgent = undefined; }`;
  assert.equal(findings(expressRoute(freshPerIteration, filterImport)).length, 0, freshPerIteration);
  const sharedAcrossIterations = `const options: Record<string, unknown> = ${agents}; while (req.body.more) { await axios.get(req.body.url, options); options.httpsAgent = undefined; }`;
  const sharedResult = findings(expressRoute(sharedAcrossIterations, filterImport));
  assert.equal(sharedResult.length, 1, sharedAcrossIterations);
  assert.equal(sharedResult[0].ruleId, ruleId);
  assert.equal(sharedResult[0].line, 5);
  assert.equal(sharedResult[0].column, sharedAcrossIterations.indexOf('axios.get') + routePrefixLength + 1);
  const forInitializerOptions = `for (const options: Record<string, unknown> = ${agents}; req.body.more; ) { await axios.get(req.body.url, options); options.httpsAgent = undefined; }`;
  const forInitializerResult = findings(expressRoute(forInitializerOptions, filterImport));
  assert.equal(forInitializerResult.length, 1, forInitializerOptions);
  assert.equal(forInitializerResult[0].ruleId, ruleId);
  assert.equal(forInitializerResult[0].line, 5);
  assert.equal(forInitializerResult[0].column, forInitializerOptions.indexOf('axios.get') + routePrefixLength + 1);
  const sharedModuleOptions = `const options = ${agents};`;
  assert.equal(
    findings(expressRoute('await axios.get(req.body.url, options);', `${filterImport} ${sharedModuleOptions}`)).length,
    0,
  );
  const mutatedOrEscaped = [
    `const options = ${agents}; mutate(); await axios.get(req.body.url, options); function mutate() { (options as Record<string, unknown>).httpsAgent = undefined; }`,
    `const options: Record<string, unknown> = ${agents}; for (let i = 0; i < 2; i++) { await axios.get(req.body.url, options); options.httpsAgent = undefined; }`,
    `const options = ${agents}; String(options); await axios.get(req.body.url, options);`,
    `const options = ${agents}; Object.assign(options, { httpsAgent: undefined }); await axios.get(req.body.url, options);`,
    `const options: Record<string, unknown> = ${agents}; options.httpsAgent = undefined; await axios.get(req.body.url, options);`,
    `const options = ${agents}; const alias = options; await axios.get(req.body.url, options);`,
    `const options: Record<string, unknown> = ${agents}; options['http' + 'Agent'] = undefined; await axios.get(req.body.url, options);`,
    `const options: Record<string, unknown> = ${agents}; options['httpsAgent'] = undefined; await axios.get(req.body.url, options);`,
    `const options: Record<string, unknown> = ${agents}; delete options.httpAgent; await axios.get(req.body.url, options);`,
  ];
  for (const body of mutatedOrEscaped) {
    const result = findings(expressRoute(body, filterImport));
    assert.equal(result.length, 1, body);
    assert.equal(result[0].ruleId, ruleId);
    assert.equal(result[0].line, 5, body);
    assert.equal(result[0].column, body.indexOf('axios.get') + routePrefixLength + 1, body);
  }
});

test('a host check must govern the same parsed URL used by the client', () => {
  const setup = 'const target = new URL(req.query.url as string);';
  const guard = 'if (!ALLOWED.has(target.hostname)) return;';
  const preamble = "const ALLOWED = new Set(['api.example.com']);";
  for (const body of [
    `${setup} await fetch(target); ${guard}`,
    `${setup} if (!ALLOWED.has(target.hostname)) console.warn(target); await fetch(target);`,
    `${setup} ${guard} target.hostname = req.query.other as string; await fetch(target);`,
    `${setup} ${guard} const alias = target; alias.hostname = req.query.other as string; await fetch(target);`,
    `${setup} ${guard} await fetch(req.query.url as string);`,
  ]) {
    assert.equal(findings(expressRoute(body, preamble)).length, 1, body);
  }
  assert.equal(
    findings(expressRoute(`${setup} if (ALLOWED.has(target.hostname)) await fetch(target);`, preamble)).length,
    0,
  );
});

test('server values, non-request calls and local fetch functions are not reported', () => {
  assert.equal(findings(expressRoute('await fetch(process.env.WEBHOOK_URL as string);')).length, 0);
  assert.equal(findings(expressRoute('await axios.get(req.user.avatarUrl);')).length, 0);
  assert.equal(findings(expressRoute('axios.isAxiosError(req.body.url);')).length, 0);
  assert.equal(
    findings(expressRoute('await fetch(req.query.url as string);', 'function fetch(key: string) { return key; }'))
      .length,
    0,
  );
});

test('an allowed URL does not validate other options spread from a request', () => {
  const preamble = "const allowedHosts = new Set(['api.example.com']);";
  const body = [
    'const target = String(req.query.url);',
    'if (!allowedHosts.has(new URL(target).hostname)) return;',
    'const options = { ...req.body, url: target };',
    'await axios.request(options);',
    'const fixed = { ...{ timeout: 100 }, url: target };',
    'await axios.request(fixed);',
  ].join('\n');
  const result = findings(expressRoute(body, preamble));
  assert.equal(result.length, 1);
  assert.match(result[0].message, /req\.body/);
});

test('the Host header is contextual and a second call hop is contextual', () => {
  const [host] = findings(expressRoute("await fetch(`http://${req.get('host')}/internal`);"));
  assert.match(host.contextualReason ?? '', /Host header/);
  const twoHops = expressRoute(
    'outer(req.query.url as string);',
    'async function inner(url: string) { await fetch(url); }\nasync function outer(url: string) { await inner(url); }',
  );
  const [hop] = findings(twoHops);
  assert.match(hop.contextualReason ?? '', /two calls/);
});

test('NestJS HttpService requests with a query URL are reported without installed types', () => {
  const source = [
    "import { Controller, Get, Query } from '@nestjs/common';",
    "import { HttpService } from '@nestjs/axios';",
    '@Controller() class Preview {',
    '  constructor(private readonly http: HttpService) {}',
    "  @Get() load(@Query('url') url: string) { return this.http.get(url); }",
    "  @Get() fixed(@Query('id') id: string) { return this.http.get(`https://api.example.com/${id}`); }",
    '}',
  ].join('\n');
  const result = lintWithoutTypes(source, stubs.nest).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
  assert.deepEqual(
    result.map((finding: LocatedFinding) => finding.line),
    [5],
  );
});

test('ssrf-request-url keeps host-allowlisted URL.href, URL.toString(), String(url) and `${url}` quiet', () => {
  const source = [
    "import axios from 'axios';",
    "const allowedHosts = new Set(['api.example.com', 'cdn.example.com']);",
    'app.get("/p1", async (req, res) => {',
    '  const target = new URL(String(req.query.url));',
    '  if (!allowedHosts.has(target.hostname)) return res.status(400).end();',
    '  console.log(target.toString());',
    '  await axios.get(target.toString(), { maxRedirects: 0 });',
    '  await axios.get(target.href, { maxRedirects: 0 });',
    '  await axios.get(String(target), { maxRedirects: 0 });',
    '  await axios.get(`${target}`, { maxRedirects: 0 });',
    '});',
    'app.get("/bad1", async (req, res) => {',
    '  const target = new URL(String(req.query.url));',
    '  if (!allowedHosts.has(target.hostname)) return res.status(400).end();',
    '  target.hostname = String(req.query.override);',
    '  await axios.get(target.href, { maxRedirects: 0 });',
    '});',
    'app.get("/bad2", async (req, res) => {',
    '  const target = new URL(String(req.query.url));',
    '  const other = new URL(String(req.query.other));',
    '  if (!allowedHosts.has(target.hostname)) return res.status(400).end();',
    '  await axios.get(other.href, { maxRedirects: 0 });',
    '});',
  ].join('\n');
  const result = lintWithoutTypes(source).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
  assert.deepEqual(
    result.map((finding: LocatedFinding) => finding.line),
    [16, 22],
  );
});

test('a parsed URL whose protocol, host/hostname and port are overwritten with clean values is quiet', () => {
  const safe = expressRoute(
    [
      'const url = new URL(String(req.query.url));',
      "const hostname = url.pathname.startsWith('/static/') ? 'cdn.example.com' : 'api.example.com';",
      'const target = new URL(url);',
      "if (target.protocol !== 'https:') return;",
      "target.protocol = 'https';",
      'target.hostname = hostname;',
      "target.port = '443';",
      "target.pathname = target.pathname.replace(/^\\/ingest/, '');",
      'await fetch(target);',
    ].join('\n'),
  );
  assert.equal(findings(safe).length, 0);

  const missingPort = expressRoute(
    [
      'const target = new URL(String(req.query.url));',
      "if (target.protocol !== 'https:') return;",
      "target.protocol = 'https';",
      "target.hostname = 'api.example.com';",
      'await fetch(target);',
    ].join('\n'),
  );
  assert.equal(findings(missingPort).length, 1);

  const taintedHost = expressRoute(
    [
      'const target = new URL(String(req.query.url));',
      "if (target.protocol !== 'https:') return;",
      "target.protocol = 'https';",
      'target.hostname = String(req.query.host);',
      "target.port = '443';",
      'await fetch(target);',
    ].join('\n'),
  );
  assert.equal(findings(taintedHost).length, 1);

  const conditionalHost = expressRoute(
    [
      'const target = new URL(String(req.query.url));',
      "if (target.protocol !== 'https:') return;",
      "target.protocol = 'https';",
      "if (req.query.cdn) target.hostname = 'cdn.example.com';",
      "target.port = '443';",
      'await fetch(target);',
    ].join('\n'),
  );
  assert.equal(findings(conditionalHost).length, 1);

  const overwrittenAgain = expressRoute(
    [
      'const target = new URL(String(req.query.url));',
      "if (target.protocol !== 'https:') return;",
      "target.protocol = 'https';",
      "target.hostname = 'api.example.com';",
      "target.port = '443';",
      'target.hostname = String(req.query.host);',
      'await fetch(target);',
    ].join('\n'),
  );
  assert.equal(findings(overwrittenAgain).length, 1);
});

test('bracket writes with a literal key count as origin writes; an unknown key keeps the finding', () => {
  const route = (...lines: string[]) =>
    expressRoute(
      [
        'const url = new URL(String(req.query.url));',
        "if (url.protocol !== 'https:') return;",
        ...lines,
        'await fetch(url);',
      ].join('\n'),
    );
  const fixedProtocol = "url.protocol = 'https:';";
  const fixedHost = "url.host = 'api.example.com:443';";
  assert.equal(findings(route(fixedProtocol, "url['host'] = 'api.example.com:443';")).length, 0);
  assert.equal(findings(route(fixedProtocol, "url.host = 'api.example.com';")).length, 1);
  assert.equal(findings(route("url[`protocol`] = 'https:';", fixedHost)).length, 0);
  assert.equal(findings(route(fixedProtocol, fixedHost, "url['href'] = req.query.url as string;")).length, 1);
  assert.equal(findings(route(fixedProtocol, fixedHost, "url['hostname'] = String(req.query.host);")).length, 1);
  assert.equal(
    findings(route(fixedProtocol, fixedHost, "const key = String(req.query.key); url[key] = 'x';")).length,
    1,
  );
});

test('a ternary host allowlist counts only while no code can add an entry to it', () => {
  const body =
    "const host = String(req.query.host); const target = ALLOWED.includes(host) ? host : 'api.example.com'; await fetch(`https://${target}/data`);";
  const list = "const ALLOWED = ['api.example.com', 'cdn.example.com'];";
  assert.equal(findings(expressRoute(body, list)).length, 0);
  assert.equal(findings(expressRoute(body, `${list} ALLOWED.push(String(process.env.EXTRA));`)).length, 1);
  assert.equal(findings(expressRoute(body, `${list} ALLOWED[2] = String(process.env.EXTRA);`)).length, 1);
  const set = "const ALLOWED = new Set(['api.example.com']);";
  const setBody = body.replace('includes', 'has');
  assert.equal(findings(expressRoute(setBody, set)).length, 0);
  assert.equal(findings(expressRoute(setBody, `${set} ALLOWED.add(String(process.env.EXTRA));`)).length, 1);
});

function requireRoute(body: string) {
  return [
    "const express = require('express');",
    "const axios = require('axios');",
    "const got = require('got');",
    "const fetch = require('node-fetch');",
    "const request = require('request');",
    "const rp = require('request-promise');",
    'const app = express();',
    `app.get('/proxy', async (req: any, res: any) => { ${body} });`,
  ].join('\n');
}

test('a required client called directly is reported like its default import', () => {
  for (const call of [
    'await axios(req.query.url);',
    'await got(req.query.url);',
    'await fetch(req.query.url);',
    'await axios({ url: req.query.url });',
    'await request(req.query.url, () => {});',
    'await request.get(req.query.url);',
    'await rp(req.query.url);',
    'await rp({ uri: req.query.url });',
  ])
    assert.equal(findings(requireRoute(call)).length, 1, call);
  assert.equal(findings(requireRoute("await got('https://api.example.com/items', { json: req.body });")).length, 0);
});

test('a named options object with a fixed URL is not reported for a tainted body field', () => {
  const fixed = "const options = { url: 'https://api.example.com/v1/items', method: 'POST', data: req.body };";
  assert.equal(findings(expressRoute(`${fixed} await axios(options);`)).length, 0);
  assert.equal(findings(expressRoute(`${fixed} await axios.request(options);`)).length, 0);
  assert.equal(findings(requireRoute(`${fixed} await axios(options);`)).length, 0);
  assert.equal(
    findings(expressRoute('const options = { url: req.query.u as string }; await axios(options);')).length,
    1,
  );
  // A later write can replace the fixed URL, so the object is traced whole as before.
  const rewritten = `const options: Record<string, unknown> = { url: 'https://api.example.com', data: req.body }; options.url = req.query.u; await axios(options);`;
  assert.equal(findings(expressRoute(rewritten)).length, 1);
  const spread = "const options = { ...req.body, method: 'POST' }; await axios(options);";
  assert.equal(findings(expressRoute(spread)).length, 1);
});

test('overrides and aliases can replace an initially fixed URL', () => {
  const fixed = "url: 'https://api.example.com'";
  for (const body of [
    `await axios({ ${fixed}, ...req.body });`,
    `const options = { ${fixed}, url: req.query.url }; await axios(options);`,
    `const options = { ${fixed} }; const alias = options; alias.url = req.query.url; await axios(options);`,
    `const options = { ${fixed} }; function update(config: any, url: string) { config.url = url; } update(options, req.query.url); await axios(options);`,
  ])
    assert.equal(findings(expressRoute(body)).length, 1, body);
  assert.equal(findings(expressRoute(`await axios({ url: req.query.url, ${fixed} });`)).length, 0);
});

test('request filtering requires the right transport and disabled redirects and proxy', () => {
  const imports = "import request from 'request'; import { RequestFilteringHttpAgent } from 'request-filtering-agent';";
  const options = 'url: `http://${req.query.host}/`, agent: new RequestFilteringHttpAgent()';
  assert.equal(
    findings(expressRoute(`request({ ${options}, followRedirect: false, proxy: null }, callback);`, imports)).length,
    0,
  );
  assert.equal(findings(expressRoute(`request({ ${options} }, callback);`, imports)).length, 1);
});

test('an element callback parameter of a request array reaches the request URL', () => {
  assert.equal(
    findings(expressRoute('await Promise.all(req.body.urls.map((url: string) => axios.get(url)));')).length,
    1,
  );
  assert.equal(findings(expressRoute('req.body.urls.forEach((url: string) => fetch(url));')).length, 1);
  assert.equal(findings(expressRoute("['https://a.example.com'].forEach((url) => fetch(url));")).length, 0);
});

test('a socket event payload reaching a request URL is reported but not confirmed', () => {
  const source = [
    "import axios from 'axios';",
    'declare const socket: { on(event: string, listener: (...args: any[]) => void): void };',
    "socket.on('testDockerHost', async (dockerHost: { dockerDaemon: string }) => {",
    '  await axios.request({ baseURL: dockerHost.dockerDaemon, url: "/containers/json" });',
    '});',
  ].join('\n');
  const [finding] = findings(source);
  assert.ok(finding);
  assert.equal(finding.confidence, undefined);
  const [fromQuery] = findings(expressRoute('await axios.request({ baseURL: req.query.host as string, url: "/x" });'));
  assert.equal(fromQuery.confidence, 'confirmed');
});
