import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { loadPolicy } from '../../../lib/maintainability/project.js';
import { scan } from '../../../lib/maintainability/scan.js';
import { tempProject } from '../../shared/temp-project.js';
import type { CleanupContext, ProjectFiles } from '../../shared/temp-project.js';

function project(
  context: CleanupContext,
  options: { manifest?: Record<string, unknown>; sources?: ProjectFiles } = {},
): string {
  return tempProject(context, {
    'package.json': JSON.stringify(
      {
        private: true,
        scripts: { tools: 'package-tool --update' },
        dependencies: {
          'unused-formatter': '^1.0.0',
          'used-formatter': '^1.0.0',
          '@example/types-heavy': '^1.0.0',
          'used-reexport': '^1.0.0',
          'tool-provider': '^1.0.0',
          'tool-package': '^1.0.0',
          'peer-provider': '^1.0.0',
          'used-via-config': '^1.0.0',
          'not-installed': '^1.0.0',
        },
        devDependencies: { 'test-tool': '^1.0.0' },
        ...options.manifest,
      },
      null,
      2,
    ),
    'src/index.ts': [
      'import { format } from "used-formatter/helpers";',
      'import type { Options } from "@example/types-heavy";',
      'export { run } from "used-reexport";',
      'import "peer-provider";',
      'export const result = format({} as Options);',
    ].join('\n'),
    'toolrc.json': '{"plugins":["used-via-config"]}',
    'node_modules/unused-formatter/package.json': '{"name":"unused-formatter"}',
    'node_modules/used-formatter/package.json': '{"name":"used-formatter"}',
    'node_modules/@example/types-heavy/package.json': '{"name":"@example/types-heavy"}',
    'node_modules/used-reexport/package.json': '{"name":"used-reexport"}',
    'node_modules/tool-provider/package.json': '{"name":"tool-provider","bin":{"package-tool":"index.js"}}',
    'node_modules/tool-package/package.json': '{"name":"tool-package"}',
    'node_modules/peer-provider/package.json': '{"name":"peer-provider","peerDependencies":{"tool-package":"*"}}',
    'node_modules/used-via-config/package.json': '{"name":"used-via-config"}',
    'node_modules/test-tool/package.json': '{"name":"test-tool"}',
    ...options.sources,
  });
}

async function findings(root: string, inScope?: (filename: string) => boolean) {
  const result = await scan(root, loadPolicy(), { inScope });
  return result.findings.filter(({ ruleId }) => ruleId === 'unused-dependency');
}

test('reports only an unreferenced installed runtime dependency at its manifest declaration', async (context) => {
  const root = project(context);
  const [finding, ...others] = await findings(root);
  assert.ok(finding);
  assert.deepEqual(others, []);
  assert.equal(finding.file, 'package.json');
  assert.equal(finding.line, 7);
  assert.equal(finding.column, 5);
  assert.match(finding.message, /unused-formatter/);
  assert.equal(finding.fix, undefined);
});

test('withholds unused dependency findings with incomplete source visibility', async (context) => {
  const cases: NonNullable<Parameters<typeof project>[1]>[] = [
    { sources: { 'src/loader.ts': 'export const load = (name: string) => import(name);' } },
    {
      sources: {
        'src/loader.ts':
          'export const load = (name: string) => import(' +
          String.fromCharCode(96) +
          '@plugins/$' +
          '{name}' +
          String.fromCharCode(96) +
          ');',
      },
    },
    { sources: { 'packages/lib/package.json': '{"workspaces":["nested/*"]}' } },
    { manifest: { private: false } },
    { manifest: { workspaces: ['packages/*'] } },
  ];
  for (const options of cases) assert.deepEqual(await findings(project(context, options)), []);
  assert.deepEqual(await findings(project(context), (filename) => filename.startsWith('src/')), []);
});

test('binary files leave the evidence complete, while unreadable text still withholds findings', async (context) => {
  const nonUtf8Bytes = [0xff, 0xfe, 0x80, 0x81];
  const root = project(context);
  fs.writeFileSync(path.join(root, 'manual.pdf'), Buffer.from([...nonUtf8Bytes, 0x25]));
  fs.writeFileSync(path.join(root, 'fixture.dat'), Buffer.from([0x80, 0x81, 0x00, 0x01]));
  assert.match((await findings(root))[0]?.message ?? '', /unused-formatter/);
  const script = project(context);
  fs.writeFileSync(path.join(script, 'tools.ps1'), "\ufeffrequire('unused-formatter')", 'utf16le');
  assert.deepEqual(await findings(script), []);
  const latin1 = project(context);
  fs.writeFileSync(path.join(latin1, 'notes.txt'), Buffer.from([...nonUtf8Bytes, 0x61]));
  assert.deepEqual(await findings(latin1), []);
});

test('ordinary nested tooling contributes usage without hiding unrelated unused dependencies', async (context) => {
  const toolkit = 'tools/eslint/package.json';
  const unrelated = project(context, { sources: { [toolkit]: '{"name":"local-eslint-plugin"}' } });
  assert.match((await findings(unrelated))[0]?.message ?? '', /unused-formatter/);
  const declared = project(context, {
    sources: { [toolkit]: '{"name":"local-eslint-plugin","dependencies":{"unused-formatter":"^1.0.0"}}' },
  });
  assert.deepEqual(await findings(declared), []);
});

test('scripts and styles can load a package by its installed file path', async (context) => {
  const root = project(context, {
    manifest: {
      dependencies: { 'unused-formatter': '*', '@example/style': '*', 'tool-package': '*' },
      scripts: { worker: 'node ./node_modules/unused-formatter/worker.js' },
    },
    sources: {
      'node_modules/@example/style/package.json': '{"name":"@example/style"}',
      'styles/index.css': '@import "../node_modules/@example/style/base.css";',
    },
  });
  const remaining = await findings(root);
  assert.equal(remaining.length, 1);
  assert.match(remaining[0].message, /tool-package/);
});

test('framework metadata and compiler helpers count as implicit runtime usage', async (context) => {
  const root = project(context, {
    manifest: { dependencies: { framework: '*', sharp: '*', pg: '*', tslib: '*' } },
    sources: {
      'node_modules/framework/package.json': JSON.stringify({
        name: 'framework',
        optionalDependencies: { sharp: '*' },
        peerDependenciesMeta: { pg: { optional: true } },
      }),
      'node_modules/sharp/package.json': '{"name":"sharp"}',
      'node_modules/pg/package.json': '{"name":"pg"}',
      'node_modules/tslib/package.json': '{"name":"tslib"}',
      'tsconfig.json': '{"compilerOptions":{"importHelpers":true}}',
      'src/index.ts': 'import "framework";',
    },
  });
  assert.deepEqual(await findings(root), []);
});

test('markup, templates and extensionless config contribute dependency evidence', async (context) => {
  for (const filename of ['page.mdx', 'view.ejs', '.configrc', '.env.production', 'schema.prisma']) {
    const root = project(context, { sources: { [filename]: 'import "unused-formatter";' } });
    assert.deepEqual(await findings(root), [], filename);
  }
});

test('a linked consumer withholds unused dependency findings without traversing its target', async (context) => {
  const root = project(context);
  const external = tempProject(context, { 'index.js': 'require("unused-formatter");' });
  fs.symlinkSync(external, path.join(root, 'linked-consumer'), 'junction');
  assert.deepEqual(await findings(root), []);
});

test('computed module and script loaders leave package usage uncertain', async (context) => {
  const computed = project(context, { sources: { 'src/load.js': 'module.require(process.env.PLUGIN);' } });
  assert.deepEqual(await findings(computed), []);
  const preload = project(context, { manifest: { scripts: { start: 'node --require="$PLUGIN" server.js' } } });
  assert.deepEqual(await findings(preload), []);
});

test('a nested installed peer or an escaped external re-export supplies usage evidence', async (context) => {
  const root = project(context, {
    sources: {
      'node_modules/peer-provider/package.json':
        '{"name":"peer-provider","dependencies":{"nested":"*"},"peerDependencies":{"tool-package":"*"}}',
      'node_modules/peer-provider/node_modules/nested/package.json':
        '{"name":"nested","peerDependencies":{"unused-formatter":"*"}}',
    },
  });
  assert.deepEqual(await findings(root), []);
  const reexport = project(context, {
    sources: {
      'node_modules/unused-formatter/index.js': 'exports.run = () => {};',
      'src/reexports.js': 'export { run } from "unused\\x2dformatter";',
    },
  });
  assert.deepEqual(await findings(reexport), []);
});

test('a verified npm alias is reported under its declared name', async (context) => {
  const root = project(context, {
    manifest: { dependencies: { 'old-name': 'npm:@example/other@^1' } },
    sources: {
      'node_modules/old-name/package.json': '{"name":"@example/other"}',
    },
  });
  const [finding] = await findings(root);
  assert.match(finding.message, /"old-name"/);
});

test('project-local pnpm virtual-store manifests count as installed', async (context) => {
  const name = 'pnpm-fixture';
  const packageDirectory = 'node_modules/.pnpm/pnpm-fixture@1/node_modules/' + name;
  const root = project(context, {
    manifest: { dependencies: { [name]: '*' } },
    sources: { [packageDirectory + '/package.json']: JSON.stringify({ name }) },
  });
  fs.symlinkSync(path.join(root, packageDirectory), path.join(root, 'node_modules', name), 'junction');
  const [finding] = await findings(root);
  assert.match(finding.message, /"pnpm-fixture"/);
});
