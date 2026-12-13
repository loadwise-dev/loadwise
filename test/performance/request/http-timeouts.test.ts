import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import ts from 'typescript';
import { lint, requireContextualReason, withProgram } from '../helpers.js';
import { scanWithFixes, requireOnlyChange, requireFix } from '../site-fix-helpers.js';
import type { Finding, ProgramAdapter } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';

const axiosTypes = `
  export interface AxiosRequestConfig { timeout?: number; signal?: AbortSignal; url?: string }
  export interface AxiosInstance {
    (config: AxiosRequestConfig): Promise<unknown>;
    get(url: string, config?: AxiosRequestConfig): Promise<unknown>;
    post(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<unknown>;
  }
  export interface AxiosStatic extends AxiosInstance { create(config?: AxiosRequestConfig): AxiosInstance }
  declare const axios: AxiosStatic;
  export default axios;`;
const files: FileMap = { 'node_modules/axios/index.d.ts': axiosTypes };
const axiosHeader = "import axios from 'axios';\n";
const rule = 'http-call-without-timeout';

function findings(source: string, extraFiles: FileMap = files) {
  return lint(source, extraFiles).filter((finding: Finding) => finding.ruleId === rule);
}

test('fetch without options or without a signal is reported', () => {
  assert.equal(findings("async function run() { await fetch('https://a.test'); }").length, 1);
  assert.equal(findings("async function run() { await fetch('https://a.test', { method: 'POST' }); }").length, 1);
});

test('fetch with a signal, spread options, a variable, or a Request is quiet', () => {
  assert.deepEqual(
    findings("async function run() { await fetch('https://a.test', { signal: AbortSignal.timeout(5000) }); }"),
    [],
  );
  assert.deepEqual(
    findings("async function run(opts: RequestInit) { await fetch('https://a.test', { ...opts }); }"),
    [],
  );
  assert.deepEqual(findings("async function run(opts: RequestInit) { await fetch('https://a.test', opts); }"), []);
  assert.deepEqual(
    findings('declare class Request {}\nasync function run(request: Request) { await fetch(request); }'),
    [],
  );
});

test('a project function named fetch is quiet', () => {
  assert.deepEqual(findings("function fetch(url: string) { return url; }\nfetch('x');"), []);
});

test('axios default instance without timeout is reported, with timeout or a created instance is quiet', () => {
  assert.equal(findings(`${axiosHeader}async function run() { await axios.get('/x'); }`).length, 1);
  assert.equal(findings(`${axiosHeader}async function run() { await axios({ url: '/x' }); }`).length, 1);
  assert.equal(
    findings(`${axiosHeader}async function run() { await axios.post('/x', {}, { signal: undefined }); }`).length,
    1,
  );
  assert.deepEqual(findings(`${axiosHeader}async function run() { await axios.get('/x', { timeout: 5000 }); }`), []);
  assert.deepEqual(
    findings(
      `${axiosHeader}const client = axios.create({ timeout: 1000 });\nasync function run() { await client.get('/x'); }`,
    ),
    [],
  );
});

test('axios default import aliases and static bracket methods are reported', () => {
  const source = `import http from 'axios';
async function run() {
  await http['get']('/x');
  await http({ url: '/x' });
}`;
  assert.equal(findings(source).length, 2);
});

test('the effective timeout or signal must supply a value', () => {
  assert.equal(findings("async function run() { await fetch('https://a.test', { signal: undefined }); }").length, 1);
  assert.equal(findings(`${axiosHeader}async function run() { await axios.get('/x', { timeout: 0 }); }`).length, 1);
  assert.deepEqual(
    findings(`${axiosHeader}async function run() {
      await axios.get('/x', { timeout: 0, signal: AbortSignal.timeout(5000) });
    }`),
    [],
  );
});

test('client-side files are skipped', () => {
  assert.deepEqual(findings("'use client';\nasync function run() { await fetch('/x'); }"), []);
});

test('fix adds a signal argument or property', (context) => {
  const { findings: scanned } = scanWithFixes(context, {
    'a.ts': [
      "export async function one() { await fetch('https://a.test'); }",
      "export async function two() { await fetch('https://a.test', { method: 'POST' }); }",
      'export async function three() {',
      "  await fetch('https://a.test', {",
      "    method: 'POST',",
      '  });',
      '}',
    ].join('\n'),
  });
  const fixes = scanned.filter((finding) => finding.ruleId === rule).map(requireOnlyChange);
  assert.equal(fixes.length, 3);
  assert.match(fixes[0].after, /fetch\('https:\/\/a\.test', \{ signal: AbortSignal\.timeout\(10_000\) \}\)/);
  assert.match(fixes[1].after, /\{ method: 'POST', signal: AbortSignal\.timeout\(10_000\) \}/);
  assert.match(fixes[2].after, /method: 'POST',\nsignal: AbortSignal\.timeout\(10_000\),/);
});

test('axios fix adds a timeout', (context) => {
  const { findings: scanned } = scanWithFixes(context, {
    ...files,
    'a.ts': `${axiosHeader}export async function run() { await axios.get('/x'); }`,
  });
  const [finding] = scanned.filter((entry) => entry.ruleId === rule);
  assert.match(requireOnlyChange(finding).after, /axios\.get\('\/x', \{ timeout: 10_000 \}\)/);
  const { note } = requireFix(finding);
  assert.ok(note);
  assert.match(note, /placeholder/);
});

test('fix replaces an ineffective limit without adding a duplicate option', (context) => {
  const { findings: scanned } = scanWithFixes(context, {
    ...files,
    'a.ts': `${axiosHeader}export async function run() {
      await axios['get']('/x', { timeout: 0 });
      await fetch('https://a.test', { signal: undefined });
    }`,
  });
  const fixes = scanned.filter((finding) => finding.ruleId === rule).map(requireOnlyChange);
  assert.equal(fixes.length, 2);
  assert.match(fixes[0].after, /\{ timeout: 10_000 \}/);
  assert.match(fixes[1].after, /\{ signal: AbortSignal.timeout\(10_000\) \}/);
});

test('AWS SDK v3 clients without requestHandler timeouts are reported', () => {
  const awsFiles: FileMap = {
    'node_modules/@aws-sdk/client-s3/index.d.ts': `
      export interface S3ClientConfig { region?: string; requestHandler?: unknown }
      export class S3Client { constructor(config?: S3ClientConfig) }`,
  };
  const source = [
    "import { S3Client } from '@aws-sdk/client-s3';",
    'class LocalClient { constructor(config?: object) {} }',
    'declare const shared: object;',
    "export const bare = new S3Client({ region: 'auto' });",
    'export const none = new S3Client();',
    "export const limited = new S3Client({ region: 'auto', requestHandler: { requestTimeout: 30_000 } });",
    'export const spread = new S3Client({ ...shared });',
    'export const local = new LocalClient({});',
  ].join('\n');
  const reported = findings(source, awsFiles);
  assert.deepEqual(
    reported.map((finding: Finding) => finding.line),
    [4, 5],
  );
  assert.match(reported[0].message, /requestHandler: \{ requestTimeout/);
});

function pathFindings(fileName: string, source: string) {
  return withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) => {
    assert.ok(program.getSourceFiles);
    const sourceFile = program.getSourceFiles().find((candidate) => candidate.fileName.endsWith(fileName));
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === rule);
  });
}

const bareFetch = "export async function run() { await fetch('https://a.test/x'); }";

test('markerless absolute files outside the scan directory retain timeout test exemptions', (context) => {
  const filesystemRoot = path.parse(process.cwd()).root;
  const root = path.join(filesystemRoot, 'loadwise-markerless-source-fixture');
  const production = path.join(root, 'src/request.ts');
  const endToEnd = path.join(root, 'e2e/setup.ts');
  const markedProduction = path.join(root, 'e2e/service/src/request.ts');
  const filenames = [production, endToEnd, markedProduction];
  const options: ts.CompilerOptions = { types: [] };
  const host = ts.createCompilerHost(options, true);
  const readSourceFile = host.getSourceFile.bind(host);
  host.getSourceFile = (filename, languageVersion, ...args) =>
    filenames.includes(path.normalize(filename))
      ? ts.createSourceFile(filename, bareFetch, languageVersion, true)
      : readSourceFile(filename, languageVersion, ...args);
  const program = ts.createProgram(filenames, options, host);
  context.mock.method(
    fs,
    'existsSync',
    (filename: fs.PathLike) => filename === path.join(root, 'e2e/service/package.json'),
  );
  const reported = filenames.filter((filename) => {
    const sourceFile = program.getSourceFile(filename);
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile).some(({ ruleId }) => ruleId === rule);
  });
  assert.deepEqual(reported, [production, markedProduction]);
});

test('a fetch raced against its own timer is contextual, a lone fetch in Promise.race is not', () => {
  const raced = (other: string) =>
    `export async function run() { await Promise.race([fetch('https://a.test').catch(() => null), ${other}]); }`;
  const [withTimer] = findings(raced('new Promise((resolve) => { setTimeout(resolve, 150); })'));
  assert.match(requireContextualReason(withTimer), /not aborted/);
  const [withoutTimer] = findings(raced('new Promise((resolve) => { resolve(null); })'));
  assert.equal(withoutTimer.contextualReason, undefined);
});

test('fetch options only a browser normally uses make the call contextual', () => {
  const [direct] = findings("export async function run(url: string) { await fetch(url, { mode: 'cors' }); }");
  assert.match(requireContextualReason(direct), /browser/);
  const source =
    "export async function run(url: string, credentials?: RequestCredentials) { const options = { method: 'GET', credentials }; return fetch(url, options); }";
  assert.match(requireContextualReason(findings(source)[0]), /browser/);
});

test('a loopback URL is contextual, a remote URL stays at default level', () => {
  const [local] = findings("export async function run() { await fetch('http://localhost:9119/handshake'); }");
  assert.match(requireContextualReason(local), /loopback/);
  const [remote] = findings(bareFetch);
  assert.equal(remote.contextualReason, undefined);
});

test('calls in a seed script, release tool or client SDK are contextual', () => {
  for (const fileName of ['db/seed-saml.ts', 'packages/release-notes-generator/src/a.ts', 'packages/js-sdk/src/a.ts']) {
    const [finding] = pathFindings(fileName, bareFetch);
    assert.ok(finding.contextualReason, fileName);
  }
});

test('a command-line client and a server route stay at default level', () => {
  for (const fileName of ['packages/cli/src/commands/asset.ts', 'app/api/route.ts']) {
    const [finding] = pathFindings(fileName, bareFetch);
    assert.equal(finding.contextualReason, undefined, fileName);
  }
});

test('an AbortController and timer only cover the requests that receive the controller signal', () => {
  const timed = [
    'export async function run(url: string) {',
    '  const controller = new AbortController();',
    '  const timer = setTimeout(() => controller.abort(), 5000);',
    '  const signal = controller.signal;',
    '  try { return await fetch(url, { signal }); } finally { clearTimeout(timer); }',
    '}',
  ].join('\n');
  assert.deepEqual(findings(timed), []);
  const unrelated = [
    'export async function run(url: string, upload: () => Promise<void>) {',
    '  const controller = new AbortController();',
    '  setTimeout(() => controller.abort(), 5000);',
    '  await Promise.all([upload(), fetch(url)]);',
    '}',
  ].join('\n');
  assert.equal(findings(unrelated).length, 1);
  const unrelatedSignal = [
    'export async function run(url: string) {',
    '  const controller = new AbortController();',
    '  use(AbortSignal.timeout(5000));',
    '  return fetch(url, { metadata: controller.signal });',
    '}',
  ].join('\n');
  assert.equal(findings(unrelatedSignal).length, 1);
  const unrelatedTimer = [
    'export async function run(url: string) {',
    '  const controller = new AbortController();',
    '  setTimeout(() => log(controller), 5000);',
    '  return fetch(url, { metadata: controller.signal });',
    '}',
  ].join('\n');
  assert.equal(findings(unrelatedTimer).length, 1);
  const namedAbort = [
    'export async function run(url: string) {',
    '  const controller = new AbortController();',
    '  function cancel() { controller.abort(); }',
    '  setTimeout(cancel, 5000);',
    '  return fetch(url, { signal: controller.signal });',
    '}',
  ].join('\n');
  assert.deepEqual(findings(namedAbort), []);
  const userAbort = [
    'export async function run(url: string, onCancel: (stop: () => void) => void) {',
    '  const controller = new AbortController();',
    '  onCancel(() => controller.abort());',
    '  setTimeout(() => console.log(url), 5000);',
    '  return fetch(url, { signal: controller.signal });',
    '}',
  ].join('\n');
  assert.deepEqual(findings(userAbort), []);
});

function ruleLines(fileName: string, source: string, ruleId: string): number[] {
  return withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) => {
    const sourceFile = program.getSourceFiles?.().find((candidate) => candidate.fileName.endsWith(fileName));
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile)
      .filter((finding) => finding.ruleId === ruleId)
      .map((finding) => finding.line ?? 0);
  });
}

test('server exports in a JSX file are reported while its components and client modules stay quiet', () => {
  const loader = [
    "import { json } from '@remix-run/node';",
    'export async function loader({ ids }: { ids: string[] }) {',
    "  const response = await fetch('https://api.example.com/users');",
    "  for (const id of ids) await fetch('https://api.example.com/users/' + id);",
    '  return json(await response.json());',
    '}',
    "export default function Users() { void fetch('https://api.example.com/users'); return null; }",
  ].join('\n');
  assert.deepEqual(ruleLines('app/routes/users.tsx', loader, rule), [3, 4]);
  assert.deepEqual(ruleLines('app/routes/users.tsx', loader, 'sequential-http-in-loop'), [4]);
  const clientModule = `'use client';\n${loader}`;
  assert.deepEqual(ruleLines('app/routes/users.tsx', clientModule, rule), []);
  assert.deepEqual(ruleLines('app/routes/users.tsx', clientModule, 'sequential-http-in-loop'), []);
  const dataFunction =
    "export const getServerSideProps = async () => ({ props: await (await fetch('https://a.test/x')).json() });";
  assert.deepEqual(ruleLines('pages/users.jsx', dataFunction, rule), [1]);
});
