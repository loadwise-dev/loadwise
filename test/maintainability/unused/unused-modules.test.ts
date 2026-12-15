import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../../shared/temp-project.js';
import { scan } from '../../../lib/maintainability/scan.js';
import { createWorkspaceResolver } from '../../../lib/maintainability/unused/unused-modules.js';
import { defaultLimits } from '../../../lib/maintainability/quality/limits.js';
import type { MaintainabilityPolicy } from '../../../lib/maintainability/types/policy.js';
import type { FileMap } from '../../types/project-files.js';
import type { Finding } from '../../../lib/shared/types.js';
import { fixOf } from '../../types/finding-fix.js';
import { reasonOf } from '../../types/finding-reason.js';
import { dockerNodeEntry, localDockerBuild } from '../../../lib/maintainability/entry-points/docker-entry-points.js';

const policy: MaintainabilityPolicy = { exclude: [], boundaries: [], placement: [], limits: defaultLimits };

async function scanProject(files: FileMap) {
  const root = createTempDirectory('maint-unused-');
  try {
    for (const [name, text] of Object.entries(files)) {
      fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
      fs.writeFileSync(path.join(root, name), text);
    }
    const report = await scan(root, policy);
    return report.findings.filter((finding) => /^unused-export$|^unreferenced-file$/.test(finding.ruleId));
  } finally {
    removeTempDirectory(root);
  }
}

const summary = (findings: Finding[]) => findings.map((finding: Finding) => `${finding.ruleId} ${finding.file}`).sort();

test('test-only imports do not hide unused exports in mock modules', async () => {
  const findings = await scanProject({
    'src/data.mock.ts': 'export const used = 1; export const spare = 2; export const legacy = 3;',
    'src/data.test.ts': 'import { used } from "./data.mock"; console.log(used);',
  });
  assert.deepEqual(findings.map((f) => f.exportName).sort(), ['legacy', 'spare']);
  assert.ok(findings.every((f) => !f.contextualReason));
});

const privateApp: FileMap = {
  'package.json': '{"private":true}',
  'src/index.ts': 'import { run } from "./helpers"; run();',
  'src/helpers.ts': [
    'export interface Payload { id: string }',
    'export type Options = { retry: boolean };',
    'export function run(): string { const p: Payload = {id: "x"}; const o: Options = {retry:true}; return o.retry ? p.id : ""; }',
  ].join('\n'),
};

test('offers only export removal for private-app types with local consumers', async () => {
  const findings = await scanProject(privateApp);
  assert.equal(findings.length, 2);
  for (const finding of findings) {
    const fix = fixOf(finding);
    assert.equal(fix.requiresReview, true);
    const [change] = fix.changes;
    assert.equal(change.file, 'src/helpers.ts');
    assert.equal(change.before, 'export ' + change.after);
    assert.equal(change.before, privateApp[change.file].split('\n')[change.line - 1]);
  }
  const source = privateApp['src/helpers.ts'].replaceAll(/^export (interface|type)/gm, '$1');
  assert.deepEqual(await scanProject({ ...privateApp, 'src/helpers.ts': source }), []);
});

test('withholds export removal for public or published APIs and ambiguous imports', async () => {
  const variants: FileMap[] = [
    { 'package.json': '{}' },
    { 'package.json': '{"private":true,"types":"./dist/public.d.ts"}' },
    { 'src/barrel.ts': 'export * from "./helpers";' },
    { 'src/barrel.ts': 'export type { Payload as PublicData, Options } from "./helpers";' },
    { 'src/external.ts': 'import type {Payload, Options as Policy} from "unknown-alias/helpers";' },
    { 'src/external.ts': 'import type * as Lib from "./unknown";' },
    { 'src/augment.ts': 'declare module "./helpers" { interface Payload { value: string } }\nexport {};' },
  ];
  for (const extra of variants) {
    const findings = await scanProject({ ...privateApp, ...extra });
    assert.ok(!findings.some((item) => item.fix), JSON.stringify(extra));
  }
});

test('withholds export removal for merged, shadowed, unused, ambient and sole module declarations', async () => {
  for (const source of [
    'export interface Payload {}\nexport interface Payload { id: string }\nexport function run(p?: Payload) {}',
    'export type Payload = string;\nexport function run<Payload>(p?: Payload) {}',
    'export type Payload = string;\nexport function run() {}',
    'export declare interface Payload {}\nexport function run(p?: Payload) {}',
    'export type Payload = string;\nfunction run(p?: Payload) {}',
    'export interface Payload {id: string}\nconst p: Payload = {id:"x"};\nexport function run() { return p; }',
    'export interface Payload {id: string}\nexport function run() { const p: Payload = {id:"x"}; return p; }',
    'export interface Payload {id: string}\nexport interface Response { result: Payload }\nexport function run() {}',
  ]) {
    const findings = await scanProject({
      ...privateApp,
      'src/index.ts': 'import "./helpers";',
      'src/helpers.ts': source,
    });
    assert.ok(!findings.some((item) => item.fix), source);
  }
});

test('reviews direct internal function calls and primitive constants, leaving runtime APIs intact by default', async () => {
  const source = [
    'export function clamp(value: number) { return Math.min(value, 10); }',
    'export const LIMIT = 5;',
    'export function run(value: number): number { return clamp(value) < LIMIT ? 0 : 1; }',
  ].join('\n');
  const findings = await scanProject({ ...privateApp, 'src/helpers.ts': source });
  assert.equal(findings.filter((item) => item.fix?.requiresReview).length, 2);
  assert.ok(findings.every((item) => item.fix?.requiresExplicitSelection));
  for (const specifier of ['../dist/helpers.js', 'unresolved-alias']) {
    const actual = await scanProject({
      ...privateApp,
      'src/helpers.ts': source,
      'job.cjs': `require('${specifier}');`,
    });
    assert.ok(!actual.some((item) => item.fix), specifier);
  }
  for (const extra of [
    'export const exposed = {clamp, LIMIT};',
    'console.log(module.exports);',
    'export function shadow(clamp: () => void, LIMIT: number) { clamp(); return LIMIT; }',
  ]) {
    const actual = await scanProject({ ...privateApp, 'src/helpers.ts': source + '\n' + extra });
    assert.ok(!actual.some((item) => item.fix), extra);
  }
});

test('withholds export removal when built output with declarations is loaded by path', async () => {
  const source = [
    'export function clamp(value: number) { return Math.min(value, 10); }',
    'export function run(value: number): number { return clamp(value); }',
  ].join('\n');
  const unloaded = await scanProject({ ...privateApp, 'src/helpers.ts': source });
  assert.ok(unloaded.some((item) => item.fix));
  const runtime = await scanProject({
    ...privateApp,
    'src/helpers.ts': source,
    'job.cjs': "require('./dist/helpers.js');",
    'dist/helpers.d.ts': 'export declare function clamp(value: number): number;',
  });
  assert.ok(!runtime.some((item) => item.fix));
  const types = await scanProject({
    ...privateApp,
    'job.ts': "import type { Payload } from './dist/helpers';\nexport type Seen = Payload;",
    'dist/helpers.d.ts': 'export interface Payload { id: string }',
  });
  const fixedNames = types.filter((item) => item.fix).map((item) => item.exportName);
  assert.deepEqual(fixedNames, ['Options']);
});

test('reviews locally used literal products and ignores prose when checking for module reflection', async () => {
  const source = [
    '// This module and its callers require millisecond precision.',
    'export const LIFETIME = (20 * 60) * 1000;',
    'export function run(now: number) { return now + LIFETIME; }',
  ].join('\n');
  const project = { ...privateApp, 'src/helpers.ts': source };
  const [finding] = await scanProject(project);
  const fix = fixOf(finding);
  assert.equal(fix.requiresReview, true);
  assert.equal(fix.changes[0].after, 'const LIFETIME = (20 * 60) * 1000;');
  for (const usedDynamically of [
    'Reflect.ownKeys(module.exports);',
    'globalThis["eval"]("exports.LIFETIME");',
    'void import("./helpers");',
  ]) {
    const actual = await scanProject({ ...project, 'src/helpers.ts': source + '\n' + usedDynamically });
    assert.ok(!actual.some((item) => item.fix), usedDynamically);
  }
  const computed = await scanProject({ ...project, 'src/helpers.ts': source.replace('20 * 60', 'getRate() * 60') });
  assert.ok(!computed.some((item) => item.fix));
});

test('Node shebangs mark executable files as entries', async () => {
  const findings = await scanProject({
    'package.json': '{}',
    'deploy/env.cjs': '#!/usr/bin/env node\nvoid 0;',
    'deploy/flags.js': '#!/usr/bin/env -S node --no-warnings\nexport * from "./api.js";',
    'deploy/absolute.js': '#!/usr/local/bin/node\nvoid 0;',
    'deploy/api.js': 'export const ready = true;',
    'deploy/other.js': '#!/usr/bin/env node-helper\nvoid 0;',
    'deploy/comment.js': '// #!/usr/bin/env node\nvoid 0;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file deploy/comment.js', 'unreferenced-file deploy/other.js']);
});

test('a package Docker build traces a literal Node command to its copied local script', async () => {
  const findings = await scanProject({
    'package.json': '{"scripts":{"image":"docker build -f docker/Dockerfile -t worker ./backend"}}',
    'docker/Dockerfile': [
      'FROM node:22',
      'WORKDIR /app',
      'COPY package.json ./',
      'RUN npm install --omit=dev',
      'COPY tasks/report.cjs ./workers/',
      '# CMD ["node", "tasks/container-only.cjs"]',
      'CMD ["node", "./workers/report.cjs", "nightly"]',
    ].join('\n'),
    'backend/tasks/report.cjs': 'module.exports = 1;',
    'backend/tasks/container-only.cjs': 'module.exports = 2;',
    'tasks/report.cjs': 'module.exports = 3;',
  });
  assert.deepEqual(summary(findings), [
    'unreferenced-file backend/tasks/container-only.cjs',
    'unreferenced-file tasks/report.cjs',
  ]);
});

test('image entry points need a literal Node command and traceable local file', () => {
  const known = new Set(['ops/job.js']);
  const dockerfile = ['FROM node:22', 'WORKDIR /app', 'COPY ops/job.js ./'];
  const entry = (...lines: string[]) => dockerNodeEntry([...dockerfile, ...lines].join('\n'), '.', known);
  assert.equal(entry('CMD ["node","job.js"]\r'), 'ops/job.js');
  assert.equal(entry('ENTRYPOINT ["node","job.js"]'), 'ops/job.js');
  for (const lines of [
    ['CMD ["node","other.js"]'],
    ['CMD ["node","$FILE.js"]'],
    ['CMD ["node","--require","job.js"]'],
    ['CMD ["node","node_modules/pkg/job.js"]'],
    ['CMD node job.js'],
    ['ENTRYPOINT ["other"]', 'CMD ["node","job.js"]'],
    ['RUN npm install some-package', 'CMD ["node","job.js"]'],
    ['COPY --from=build /out/job.js ./', 'CMD ["node","job.js"]'],
    ['FROM node:22', 'WORKDIR /app', 'CMD ["node","job.js"]'],
  ])
    assert.equal(entry(...lines), undefined, lines.join('\n'));
  assert.equal(localDockerBuild('docker build "$CONTEXT"', '.'), undefined);
  assert.equal(localDockerBuild('docker build ../outside', '.'), undefined);
});

test('an export nothing imports and a file nothing imports are reported', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': 'import { used } from "./helpers";\nused();',
    'src/helpers.ts': 'export const used = () => 1;\nexport const unused = () => 2;',
    'src/orphan.ts': 'export const lonely = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/orphan.ts', 'unused-export src/helpers.ts']);
  const unused = findings.find((finding) => finding.ruleId === 'unused-export');
  assert.ok(unused);
  assert.deepEqual([unused.line, unused.column], [2, 14]);
  assert.match(unused.message, /`unused`/);
});

test('destructured CommonJS imports consume only the requested keys and default imports keep all keys', async () => {
  for (const source of [
    'module.exports = { kept: 1, spare: 2 };',
    'exports.kept = 1; exports.spare = 2;',
    'module.exports.kept = 1; module.exports.spare = 2;',
  ]) {
    const project = { 'src/items.cjs': source };
    const findings = await scanProject({
      ...project,
      'src/index.js': "const { kept: first } = require('./items.cjs');",
    });
    assert.deepEqual(
      findings.map(({ exportName }) => exportName),
      ['spare'],
    );
    assert.deepEqual(await scanProject({ ...project, 'src/index.js': "import items from './items.cjs';" }), []);
    assert.deepEqual(
      await scanProject({ ...project, 'src/index.js': "const { kept, ...rest } = require('./items.cjs');" }),
      [],
    );
  }
});

test('shadowed require does not load files or add uncertainty, while Node factories do load files', async () => {
  const target = { 'src/items.js': 'export const first = 1;' };
  const shadow = "function local(require, name) { require(name); require('./items'); }";
  const findings = await scanProject({ ...target, 'src/index.js': shadow });
  assert.deepEqual(summary(findings), ['unreferenced-file src/items.js']);
  assert.equal(findings[0].contextualReason, undefined);
  for (const factory of [
    "import * as nodeModule from 'node:module'; const load = nodeModule.createRequire(import.meta.url);",
    "const { createRequire: make } = require('module'); const load = make(__filename);",
    "const nodeModule = require('node:module'); const load = nodeModule.createRequire(__filename);",
  ]) {
    assert.deepEqual(await scanProject({ ...target, 'src/index.js': factory + " load('./items');" }), []);
  }
});

test('type imports, namespace imports, require and literal dynamic imports count as use', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': [
      'import type { Shape } from "./types";',
      'import * as math from "./math";',
      'const legacy = require("./legacy");',
      'export const lazy = () => import("./lazy");',
      'export const shape: Shape = math.area(legacy);',
    ].join('\n'),
    'src/types.ts': 'export interface Shape { size: number }',
    'src/math.ts': 'export const area = (x) => x;\nexport const perimeter = (x) => x;',
    'src/legacy.js': 'module.exports = 1;',
    'src/lazy.ts': 'export default 1;',
  });
  assert.deepEqual(findings, []);
});

test('JavaScript JSDoc type imports keep their exports without claiming unrelated names', async () => {
  const findings = await scanProject({
    'package.json': '{"private":true,"main":"src/index.js"}',
    'src/index.js': [
      '/** @import { Ticket as Item } from "./records" */',
      '/** @typedef {import("./types").Queue.Job} Job */',
      '/** @param {Item} value @returns {import("./types").Receipt} */',
      'export function send(value) { return { id: value.id }; }',
      '/** An example in prose: import("./demo").send */',
      'export const example = 1;',
    ].join('\n'),
    'src/records.ts': 'export interface Ticket { id: string }\nexport interface Spare {}',
    'src/types.ts':
      'export namespace Queue { export type Job = string }\nexport type Receipt = { id: string };\nexport type Other = number;',
    'src/demo.ts': 'export const send = 1;',
  });
  assert.deepEqual(summary(findings), [
    'unreferenced-file src/demo.ts',
    'unused-export src/records.ts',
    'unused-export src/types.ts',
  ]);
  assert.deepEqual(findings.flatMap((finding) => finding.exportName ?? []).sort(), ['Other', 'Spare']);
});

test('a JSDoc consumer prevents a private export edit for its type alone', async () => {
  const findings = await scanProject({
    ...privateApp,
    'src/index.ts': privateApp['src/index.ts'] + '\nimport "./client.js";',
    'src/client.js': '/** @type {import("./helpers").Options} */\nconst opts = {retry: true};',
  });
  assert.deepEqual(
    findings.map((finding) => finding.exportName),
    ['Payload'],
  );
  assert.equal(fixOf(findings[0]).requiresReview, true);
});

test('qualified TypeScript import types consume their root export and ignore comments in TypeScript', async () => {
  const findings = await scanProject({
    'src/index.ts': ['/** @type {import("./types").Other} */', 'export type Work = import("./types").Queue.Job;'].join(
      '\n',
    ),
    'src/types.ts': 'export namespace Queue { export type Job = string }\nexport type Other = number;',
  });
  assert.deepEqual(summary(findings), ['unused-export src/types.ts']);
  assert.equal(findings[0].exportName, 'Other');
});

test('an awaited dynamic import destructured by name uses only those exports', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': [
      'export async function run() {',
      '  const { area, side: edge } = await import("./math");',
      '  const { default: legacy } = await import("./legacy");',
      '  const { ...shapes } = await import("./shapes");',
      '  return [area(1), edge, legacy, shapes];',
      '}',
    ].join('\n'),
    'src/math.ts':
      'export const area = (x) => x;\nexport const side = 1;\nexport const perimeter = (x) => x;\nexport function then(resolve) { resolve({ area }); }',
    'src/legacy.ts': 'export default 1;\nexport const extra = 2;',
    'src/shapes.ts': 'export const circle = 1;',
  });
  assert.deepEqual(
    findings.map((finding) => `${finding.file} ${finding.message.match(/`(\w+)`/)?.[1]}`),
    ['src/math.ts perimeter'],
  );
});

test('a destructured dynamic import uses every export when the exported then reads this', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': [
      'export async function run() {',
      '  const { area } = await import("./math");',
      '  const { size } = await import("./renamed");',
      '  const { width } = await import("./nested");',
      '  const { load } = await import("./overloaded");',
      '  const { name } = await import("./method");',
      '  return [area, size, width, load, name];',
      '}',
    ].join('\n'),
    'src/math.ts':
      'export const area = 1;\nexport const helper = 2;\nexport function then(resolve) { resolve({ area: this.helper }); }',
    'src/renamed.ts': [
      'export const size = 1;',
      'export const scale = 2;',
      'const settle = function (resolve) { resolve(this.scale); };',
      'export { settle as then };',
    ].join('\n'),
    'src/overloaded.ts': [
      'export const load = 1;',
      'export const cache = 2;',
      'export function then(resolve: (value: number) => void): void;',
      'export function then(resolve) { resolve(this.cache); }',
    ].join('\n'),
    // `this` inside a nested function or object method is not the namespace, so `depth` and `label` stay unused.
    'src/nested.ts': [
      'export const width = 1;',
      'export const depth = 2;',
      'export function then(resolve) { resolve([1].map(function () { return this; })); }',
    ].join('\n'),
    'src/method.ts': [
      'export const name = 1;',
      'export const label = 2;',
      'export function then(resolve) { resolve({ read() { return this; } }); }',
    ].join('\n'),
  });
  assert.deepEqual(
    findings
      .map(({ ruleId, file, line, column, exportName }) => `${ruleId} ${file}:${line}:${column} ${exportName}`)
      .sort(),
    ['unused-export src/method.ts:2:14 label', 'unused-export src/nested.ts:2:14 depth'],
  );
});

test('literal import.meta.url module URLs are referenced without consuming their exports', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': [
      'new Worker(new URL("./jobs/background.ts", import.meta.url));',
      'new SharedWorker(new URL("./jobs/shared.js", import.meta.url));',
      'new URL("./jobs/url-only.ts", import.meta.url);',
      'new Worker(new URL("./jobs/other-base.ts", configurationUrl));',
      'function localWorker(Worker) { return new Worker(new URL("./jobs/shadowed-worker.ts", import.meta.url)); }',
      'function localUrl(URL) { return new Worker(new URL("./jobs/shadowed-url.ts", import.meta.url)); }',
    ].join('\n'),
    'src/jobs/background.ts': 'self.onmessage = () => {}; export const unused = 1;',
    'src/jobs/shared.ts': 'self.onconnect = () => {};',
    'src/jobs/url-only.ts': 'export const unused = 1;',
    'src/jobs/other-base.ts': 'export const unused = 1;',
    'src/jobs/shadowed-worker.ts': 'export const unused = 1;',
    'src/jobs/shadowed-url.ts': 'export const unused = 1;',
  });
  assert.deepEqual(summary(findings), [
    'unreferenced-file src/jobs/other-base.ts',
    'unreferenced-file src/jobs/shadowed-url.ts',
    'unused-export src/jobs/background.ts',
    'unused-export src/jobs/shadowed-worker.ts',
    'unused-export src/jobs/url-only.ts',
  ]);
});

test('re-exports and export-star forward use to the original module', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': 'import { a, c } from "./barrel";\nexport const all = [a, c];',
    'src/barrel.ts': 'export { a, b as renamed } from "./one";\nexport * from "./two";',
    'src/one.ts': 'export const a = 1;\nexport const b = 2;',
    'src/two.ts': 'export const c = 3;\nexport const d = 4;',
  });
  assert.deepEqual(summary(findings), ['unused-export src/one.ts', 'unused-export src/two.ts']);
  assert.deepEqual(findings.map((finding) => finding.message.match(/`(.+?)`/)?.[1]).sort(), ['b', 'd']);
});

test('entry points and framework conventions are never reported', async () => {
  const findings = await scanProject({
    'package.json':
      '{"main":"dist/main.js","bin":{"tool":"bin/tool.js"},"scripts":{"seed":"ts-node tools/seed-data.ts"}}',
    'nest-cli.json': '{"entryFile":"worker"}',
    'src/main.ts': 'export const boot = 1;',
    'src/worker.ts': 'export const run = 1;',
    'bin/tool.js': 'module.exports = 1;',
    'tools/seed-data.ts': 'export const seed = 1;',
    'src/user.entity.ts': 'export class User {}',
    'src/users.spec.ts': 'export const fixture = 1;',
    'jest.config.ts': 'export default {};',
    'migrations/1700000000000-init.ts': 'export class Init {}',
    'pages/index.tsx': 'export default function Page() {}',
    'public/app.js': 'window.ready = true;',
    'static/widget.js': 'window.widget = 1;',
    'e2e.global-setup.ts': 'export default async function setup() {}',
    'src/orphan.service.ts': 'export class Orphan {}',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/orphan.service.ts']);
});

test('workflow Node steps allow literal flags and script arguments but exclude expression mode', async () => {
  const { workflowNodeEntries } = await import('../../../lib/maintainability/entry-points/workflow-entry-points.js');
  const workflow = [
    'jobs:',
    '  build:',
    '    steps:',
    '      - run: node --experimental-strip-types scripts/build.ts --prod',
    "      - run: node -r ts-node/register 'src/check.ts' --level 2",
    '      - run: node --import=tsx src/validate.ts --ci',
    "      - run: node -e 'check' fake.js",
    '      - run: node --print fake.js',
    '      - run: node --unknown fake.js',
  ].join('\n');
  assert.deepEqual([...workflowNodeEntries(workflow)], ['scripts/build.ts', 'src/check.ts', 'src/validate.ts']);
});

test('HTML application scripts resolve at the package root after XML and CDATA', async () => {
  const findings = await scanProject({
    'site/package.json': '{}',
    'site/docs/page.html': [
      '<?xml version="1.0"?>',
      '<![CDATA[<script src="/src/dead.ts"></script>]]>',
      '<script src="//src/other.ts"></script>',
      '<script type="module" src="/src/start.ts"></script>',
    ].join('\n'),
    'site/src/start.ts': 'run();',
    'site/src/dead.ts': 'run();',
    'site/src/other.ts': 'run();',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file site/src/dead.ts', 'unreferenced-file site/src/other.ts']);
});

test('forwarded types and private exports cannot both remove the last module marker', async () => {
  const findings = await scanProject({
    'package.json': '{"private":true}',
    'src/index.ts': "import './helpers';",
    'src/schema.ts': 'export type Pending = string;',
    'src/helpers.ts': [
      "import type { Pending } from './schema';",
      'export type { Pending };',
      '',
      'export const limit = 10;',
      'consume(limit);',
    ].join('\n'),
  });
  const helperFindings = findings.filter(({ file }) => file === 'src/helpers.ts');
  assert.ok(helperFindings.find(({ exportName }) => exportName === 'Pending')?.fix);
  assert.equal(helperFindings.find(({ exportName }) => exportName === 'limit')?.fix, undefined);
});

test('literal Node entries in GitHub workflow steps count as entry points', async () => {
  const findings = await scanProject({
    'package.json': '{}',
    '.github/workflows/integration.yml': [
      'jobs:',
      '  test:',
      '    steps:',
      '      - name: Start integration server',
      '        run: |',
      '          # node integration/comment.js',
      '          node integration/server.js &',
      "      - run: node 'integration/inline.cjs'",
      '      - run: |-',
      '          node integration/inline-block.js',
      '      - uses: owner/action@v1',
      '        with:',
      '          run: node integration/input.js',
      '      - run: node integration/custom-cwd.js',
      '        working-directory: other',
      '      - run: node integration/chained.js && echo done',
      '  other:',
      '    defaults:',
      '      run:',
      '        working-directory: other',
      '    steps:',
      '      - run: node integration/default-cwd.js',
    ].join('\n'),
    'integration/server.js': 'module.exports = 1;',
    'integration/inline.cjs': 'module.exports = 2;',
    'integration/inline-block.js': 'module.exports = 8;',
    'integration/comment.js': 'module.exports = 3;',
    'integration/input.js': 'module.exports = 4;',
    'integration/custom-cwd.js': 'module.exports = 5;',
    'integration/chained.js': 'module.exports = 6;',
    'integration/default-cwd.js': 'module.exports = 7;',
  });
  assert.deepEqual(summary(findings), [
    'unreferenced-file integration/chained.js',
    'unreferenced-file integration/comment.js',
    'unreferenced-file integration/custom-cwd.js',
    'unreferenced-file integration/default-cwd.js',
    'unreferenced-file integration/input.js',
  ]);
});

test('operator commands run scripts without consuming their exports; documentary mentions need corroboration', async () => {
  const cli = 'launch().catch(error => { console.error(error); process.exitCode = 1; });';
  const findings = await scanProject({
    'package.json': '{}',
    'ops/RUNBOOK.md': [
      '```text',
      'node ops/launch.js --verbose',
      '# node ops/comment.js',
      'cd other',
      'node ops/different-working-directory.js',
      '```',
      '```js',
      'node ops/not-a-command.js',
      '```',
      'The runners are `ops/smoke.cjs`, `server.js` and `ops/bootstrap.js`.',
      'Older versions used `old.js` and `ops/nested.js`. Do not invoke them.',
    ].join('\n'),
    'ops/Dockerfile': 'FROM node:22\nCMD ["node","ops/server.js"]',
    'ops/compose.yaml': 'services:\n  worker:\n    command: [node, ops/bootstrap.js]',
    'ops/launch.js': 'export const neverImported = 1;',
    'ops/server.js': 'console.log("listening");',
    'ops/bootstrap.js': 'console.log("bootstrapping");',
    'ops/smoke.cjs': cli,
    'ops/undocumented.cjs': cli,
    'ops/nested.js': 'function optional() { ' + cli + ' }',
    'ops/old.js': 'export const old = 1;',
    'ops/comment.js': 'console.log(1);',
    'ops/different-working-directory.js': 'console.log(1);',
    'ops/not-a-command.js': 'console.log(2);',
  });
  assert.deepEqual(summary(findings), [
    'unreferenced-file ops/comment.js',
    'unreferenced-file ops/different-working-directory.js',
    'unreferenced-file ops/nested.js',
    'unreferenced-file ops/not-a-command.js',
    'unreferenced-file ops/old.js',
    'unreferenced-file ops/undocumented.cjs',
    'unused-export ops/launch.js',
  ]);
});

test('inventory HTML pages use literal local script entry points', async () => {
  const names = [
    'support',
    'module',
    'bare',
    'parent',
    'comment',
    'text',
    'inert',
    'inline',
    'data-attribute',
    'non-script',
    'external',
    'absolute',
    'dynamic',
    'changed-base',
  ];
  const findings = await scanProject({
    'package.json': '{}',
    'html-project/Parent Portal/page.html': [
      '<script src="./support.js"></script>',
      '<SCRIPT TYPE="module" src="module.js"></SCRIPT>',
      '<script src=bare.js></script>',
      '<script src="../js/parent.js"></script>',
      '<!-- <script src="comment.js"></script> -->',
      '<textarea><script src="text.js"></script></textarea>',
      '<template><script src="inert.js"></script></template>',
      '<script>const text = \'<script src="inline.js">\';</script>',
      '<script data-reference=\'src="data-attribute.js"\'></script>',
      '<script type="application/json" src="non-script.js"></script>',
      '<script src="https://example.invalid/external.js"></script>',
      '<script src="/absolute.js"></script>',
      '<script src="{{ dynamic }}.js"></script>',
    ].join('\n'),
    'html-project/Parent Portal/changed-base.html': [
      '<base href="/different-folder/">',
      '<script src="changed-base.js"></script>',
    ].join('\n'),
    ...Object.fromEntries(
      names.map((name) => [
        name === 'parent' ? 'html-project/js/parent.js' : `html-project/Parent Portal/${name}.js`,
        'const loaded = true;',
      ]),
    ),
  });
  assert.deepEqual(
    summary(findings),
    names
      .slice(4)
      .sort()
      .map((name) => `unreferenced-file html-project/Parent Portal/${name}.js`),
  );
});

test('a non-literal dynamic import makes findings contextual', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': 'export const load = (name) => import(name);',
    'src/orphan.ts': 'export const lonely = 1;',
  });
  assert.equal(findings.length, 1);
  assert.match(reasonOf(findings[0]), /non-literal/);
});

test('a dynamic import with a relative prefix only affects that folder', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': 'export const load = (name) => import(`./locales/${name}`);',
    'src/locales/en.ts': 'export const messages = {};',
    'src/other/orphan.ts': 'export const lonely = 1;',
  });
  assert.deepEqual(
    findings.map((finding) => [finding.file, Boolean(finding.contextualReason)]),
    [
      ['src/locales/en.ts', true],
      ['src/other/orphan.ts', false],
    ],
  );
});

test('declaration files count as users and are not reported themselves', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': 'export const entry = 1;',
    'src/shapes.ts': 'export interface Shape { size: number }\nexport interface Unused { id: number }',
    'src/globals.d.ts': 'import type { Shape } from "./shapes";\ndeclare global { var shape: Shape }\nexport {};',
    'src/lazy.ts': 'export const lazy = 1;',
    'src/lazy-types.d.ts': 'declare const lazyValue: import("./lazy").lazy;\nexport { lazyValue };',
    'src/augment.ts': 'export interface Options { debug: boolean }',
    'src/augment.d.ts': 'declare module "./augment" { interface Options { extra: boolean } }',
    'src/legacy.ts': 'export const legacy = 1;',
    'src/refs.d.ts': '/// <reference path="./legacy.ts" />',
  });
  assert.deepEqual(summary(findings), ['unused-export src/shapes.ts']);
  assert.match(findings[0].message, /`Unused`/);
});

test('a package.json exports wildcard publishes every file it matches', async () => {
  const findings = await scanProject({
    'package.json': '{"exports":{".":"./src/index.ts","./features/*":"./src/features/*.ts"}}',
    'src/index.ts': 'export const entry = 1;',
    'src/features/billing.ts': 'export const billing = 1;',
    'src/features/auth.ts': 'export const auth = 1;',
    'src/internal/orphan.ts': 'export const lonely = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/internal/orphan.ts']);
});

test('every wildcard in an export target uses the same subpath, including build-to-source paths', async () => {
  const findings = await scanProject({
    'package.json': '{"exports":{"./features/*":"./dist/features/*/load-*.js"}}',
    'src/features/orders/load-orders.ts': 'export const load = 1;',
    'src/features/orders/load-other.ts': 'export const other = 2;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/features/orders/load-other.ts']);
});

test('parenthesized or type-asserted new URL / import.meta.dirname / __dirname dynamic loads mark targets as used', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/task-url.ts': 'console.log("url task"); export {};',
    'src/task-job.ts': 'console.log("job task"); export {};',
    'src/index.ts': [
      "import { Worker } from 'node:worker_threads';",
      "import path from 'node:path';",
      "export const urlRef = new URL(('./task-url.ts') as string, (import.meta.url));",
      "export const workerRef = new Worker(path.join((__dirname), ('task-job.ts')));",
    ].join('\n'),
  });
  assert.deepEqual(summary(findings), []);
});

test('HTML scripts following self-closing <svg/> or <math/> stay reachable while nested ones stay inert', async () => {
  const { htmlScriptEntries } = await import('../../../lib/maintainability/entry-points/html-entry-points.js');
  assert.deepEqual(
    htmlScriptEntries(
      '<svg/><script src="after-svg.js"></script><math/><script type="module" src="after-math.js"></script>',
    ),
    ['after-svg.js', 'after-math.js'],
  );
  assert.deepEqual(
    htmlScriptEntries('<svg><script src="inside-svg.js"></script></svg><script src="outside.js"></script>'),
    ['outside.js'],
  );
  assert.deepEqual(htmlScriptEntries('<svg data-icon=icons /><script src="a.js"></script>'), ['a.js']);
  assert.deepEqual(
    htmlScriptEntries('<svg data-icon=icons/><base href="/ignored"></base></svg><script src="app.js"></script>'),
    ['app.js'],
  );

  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': 'export const ok = 1;\n',
    'public/index.html':
      '<!doctype html><html><body><svg/><script type="module" src="../src/app.ts"></script></body></html>',
    'src/app.ts': 'export const boot = true;\n',
  });
  assert.deepEqual(summary(findings), []);
});

test('workspace lookup reuses hits and misses only for the current inventory', (context) => {
  const packages = new Map([['@app/ui', 'ui']]);
  // External specifiers stop at the package lookup and never probe the file set.
  const packageLookups = context.mock.method(packages, Symbol.iterator);
  const files = new Set(['ui/src/widget.ts']);
  const probe = context.mock.method(files, 'has');
  const resolver = createWorkspaceResolver(files, packages);
  const imports = ['@app/ui/widget.js', '@app/ui/icon', 'external'];
  const expected = ['ui/src/widget.ts', undefined, undefined];
  assert.deepEqual(imports.map(resolver.resolveSpecifier), expected);
  assert.equal(packageLookups.mock.callCount(), imports.length);
  const initial = probe.mock.callCount();
  assert.ok(initial > 0);
  assert.deepEqual(imports.map(resolver.resolveSpecifier), expected);
  assert.equal(packageLookups.mock.callCount(), imports.length);
  assert.equal(probe.mock.callCount(), initial);
  assert.deepEqual([...resolver.incompleteDirectories], ['ui']);

  const next = createWorkspaceResolver(new Set(['ui/src/icon.ts']), packages);
  assert.deepEqual(imports.map(next.resolveSpecifier), [undefined, 'ui/src/icon.ts', undefined]);
});

test('uninstalled workspace package subpaths resolve directory index.jsx and index.mts fallbacks', async () => {
  const findings = await scanProject({
    'package.json': '{"workspaces":["packages/*","apps/*"]}',
    'packages/ui/package.json': '{"name":"@acme/ui"}',
    'packages/ui/src/widget/index.jsx': 'export const Widget = () => null;',
    'packages/ui/src/utils/index.mts': 'export const helper = () => 1;',
    'packages/ui/src/missing/index.jsx': 'export const Unused = () => null;',
    'apps/web/package.json': '{"main":"src/index.ts"}',
    'apps/web/src/index.ts': [
      "import { Widget } from '@acme/ui/widget';",
      "import { helper } from '@acme/ui/utils';",
      "import { nope } from '@acme/ui/unknown';",
      'export const app = [Widget, helper, nope];',
    ].join('\n'),
  });
  assert.deepEqual(summary(findings), ['unreferenced-file packages/ui/src/missing/index.jsx']);
  assert.match(findings[0].contextualReason ?? '', /could not be resolved/);
});

test('uninstalled workspace package directory indexes prefer index.js over index.mts', async () => {
  const findings = await scanProject({
    'package.json': '{"workspaces":["packages/*","apps/*"]}',
    'packages/ui/package.json': '{"name":"@acme/ui"}',
    'packages/ui/src/widget/index.js': 'export const Widget = () => null;',
    'packages/ui/src/widget/index.mts': 'export const Other = () => null;',
    'apps/web/package.json': '{"main":"src/index.ts"}',
    'apps/web/src/index.ts': ["import { Widget } from '@acme/ui/widget';", 'export const app = [Widget];'].join('\n'),
  });
  assert.deepEqual(
    summary(findings).filter((finding) => finding.includes('index.js')),
    [],
  );
});

test('dual-format targets map to source trees and root entries', async () => {
  const issues = await scanProject({
    'package.json': '{"exports":{".":"./dist/main.js","./tools/*":"./dist/esm/tools/*.mjs"}}',
    'main.ts': 'export const main = 1;',
    'lib/tools/job.ts': 'export const job = 2;',
    'src/tools/start.ts': 'export const start = 3;',
    'lib/other.ts': 'export const other = 4;',
  });
  assert.deepEqual(summary(issues), ['unreferenced-file lib/other.ts']);
});

test('a public star export cannot keep a default export alive', async () => {
  const issues = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': "export * from './lib';",
    'src/lib.ts': 'export const used=1;export default function hidden() {}',
  });
  assert.deepEqual(summary(issues), ['unused-export src/lib.ts']);
});

test('config files follow local bases and tolerate non-array lists', async () => {
  const findings = await scanProject({
    'package.json': '{"main":"src/index.ts"}',
    'src/index.ts': 'export const entry=1;',
    'tsconfig.json': '{"extends":"./config/base"}',
    'config/base.json': '{"files":["../src/run.ts"]}',
    'tsconfig.other.json': '{"files":true}',
    'src/run.ts': 'export const run=1;',
    'src/other.ts': 'export const other=2;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/other.ts']);
});
