import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { tempProject, type CleanupContext } from '../../shared/temp-project.js';
import { scan } from '../../../lib/maintainability/scan.js';
import { createEntryPoints } from '../../../lib/maintainability/entry-points/entry-points.js';
import { defaultLimits } from '../../../lib/maintainability/quality/limits.js';
import type { MaintainabilityPolicy } from '../../../lib/maintainability/types/policy.js';
import type { FileMap } from '../../types/project-files.js';
import type { Finding } from '../../../lib/shared/types.js';
import { reasonOf } from '../../types/finding-reason.js';
import {
  conventionFrameworks,
  isFrameworkConventionFile,
} from '../../../lib/maintainability/entry-points/framework-entry-points.js';

const policy: MaintainabilityPolicy = { exclude: [], boundaries: [], placement: [], limits: defaultLimits };

async function scanProject(context: CleanupContext, files: FileMap, exclude: string[] = []) {
  const root = tempProject(context, files, { isolate: false, prefix: 'maint-unused-patterns-' });
  const report = await scan(root, { ...policy, exclude });
  return report.findings.filter((finding) => /^unused-export$|^unreferenced-file$/.test(finding.ruleId));
}

const summary = (findings: Finding[]) => findings.map((finding: Finding) => `${finding.ruleId} ${finding.file}`).sort();

const mainOnly = '{"main":"src/index.ts"}';

test('a Nest project without its own root inherits the configured source folder', (context) => {
  const files = {
    'nest-cli.json': '{"sourceRoot":"app-src","projects":{"jobs":{"entryFile":"scheduler"}}}',
    'app-src/scheduler.ts': 'export const jobs = 1;',
    'undefined/scheduler.ts': 'export const unused = 1;',
  };
  const root = tempProject(context, files);
  const entries = createEntryPoints(root, Object.keys(files), ['app-src/scheduler.ts', 'undefined/scheduler.ts']);
  assert.equal(entries.isEntryPoint('app-src/scheduler.ts'), true);
  assert.equal(entries.isEntryPoint('undefined/scheduler.ts'), false);
});

test('sibling imports follow workspace exclusion and re-inclusion order', (context) => {
  const root = tempProject(context, {
    'package.json': '{"workspaces":["packages/*","!packages/app-*","packages/app-current"]}',
    'packages/lib/package.json': '{"name":"@local/lib"}',
    'packages/lib/src/core.ts': 'export const active = 1; export const stale = 2;',
    'packages/app-current/index.ts': "import { active } from '@local/lib/core';",
    'packages/app-legacy/index.ts': "import { stale } from '@local/lib/core';",
  });
  const entries = createEntryPoints(path.join(root, 'packages/lib'), ['package.json', 'src/core.ts'], ['src/core.ts']);
  assert.deepEqual(entries.siblingUsages, [{ to: 'src/core.ts', names: ['active'] }]);
});

test('import.meta.glob uses the files its literal patterns match', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': "export const views = import.meta.glob('./views/*.ts');",
    'src/views/home.ts': 'export const home = 1;',
    'src/views/deep/nested.ts': 'export const nested = 1;',
    'src/orphan.ts': 'export const lonely = 1;',
  });
  assert.deepEqual(summary(findings), [
    'unreferenced-file src/orphan.ts',
    'unreferenced-file src/views/deep/nested.ts',
  ]);
});

test('import.meta.glob takes arrays, negated patterns and root-relative patterns', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts':
      "export const views = import.meta.glob(['./views/**/*.ts', '!./views/skip.ts', '/src/widgets/*.ts']);",
    'src/views/home.ts': 'export const home = 1;',
    'src/views/deep/nested.ts': 'export const nested = 1;',
    'src/views/skip.ts': 'export const skipped = 1;',
    'src/widgets/chart.ts': 'export const chart = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/views/skip.ts']);
});

test('a non-literal import.meta.glob argument behaves like a non-literal import, a changed base is unmatched', async (context) => {
  const calls: [call: string, reason: RegExp][] = [
    ['import.meta.glob(pattern)', /non-literal/],
    ["import.meta.glob('./views/*.ts', { base: '/other' })", /could not be matched/],
  ];
  for (const [call, reason] of calls) {
    const findings = await scanProject(context, {
      'package.json': mainOnly,
      'src/index.ts': `export const load = (pattern) => ${call};`,
      'src/views/home.ts': 'export const home = 1;',
    });
    assert.deepEqual(summary(findings), ['unreferenced-file src/views/home.ts'], call);
    assert.match(reasonOf(findings[0]), reason, call);
  }
});

test('require.context respects lexical bindings and ambient webpack declarations', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': [
      'declare const require: { context(path: string): unknown };',
      "export const views = require.context('./views');",
      "export function useLocal(require) { return require.context('./local'); }",
      "export function useBlock(loader) { const require = loader; return require.context('./block'); }",
    ].join('\n'),
    'src/views/home.ts': 'export const home = 1;',
    'src/local/foo.ts': 'export const foo = 1;',
    'src/block/bar.ts': 'export const bar = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/block/bar.ts', 'unreferenced-file src/local/foo.ts']);
});

test('require.context uses the files of its directory, recursion flag and regular expression', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': [
      "export const locales = require.context('./locales', true, /\\.json\\.ts$/);",
      "export const flat = require.context('./flat', false);",
    ].join('\n'),
    'src/locales/en.json.ts': 'export const en = 1;',
    'src/locales/fr/fr.json.ts': 'export const fr = 1;',
    'src/locales/notes.ts': 'export const notes = 1;',
    'src/flat/top.ts': 'export const top = 1;',
    'src/flat/below/deeper.ts': 'export const deeper = 1;',
  });
  assert.deepEqual(summary(findings), [
    'unreferenced-file src/flat/below/deeper.ts',
    'unreferenced-file src/locales/notes.ts',
  ]);
});

test('require.context accepts webpack\'s "./" directory and nested directories with a trailing slash', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': [
      "export const own = require.context('./', true, /\\.js$/);",
      "export const nested = require.context('./sub/', true, /\\.ts$/);",
    ].join('\n'),
    'src/own.js': 'export const own = 1;',
    'src/sub/inner.ts': 'export const inner = 1;',
    'src/other.ts': 'export const other = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/other.ts']);
});

test('require.context patterns inside the budget still match files', async (context) => {
  const patterns = ['/\\.js$/', '/\\.(js|ts)x?$/', '/^\\.\\/.*\\.vue$/', '/\\.stories\\.(js|jsx|ts|tsx)$/'];
  const loaded = ['a.js', 'b.tsx', 'c.vue', 'd.stories.jsx'];
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': patterns
      .map((pattern, index) => `export const load${index} = require.context('./c${index}', true, ${pattern});`)
      .join('\n'),
    ...Object.fromEntries(loaded.map((name, index) => [`src/c${index}/${name}`, 'export const value = 1;'])),
  });
  assert.deepEqual(summary(findings), []);
});

test('a stacked-alternation require.context pattern is not run and falls back to unresolvable', async (context) => {
  const groups = 29;
  const pattern = `/^\\.\\/${'(?:a|a)'.repeat(groups)}$/`;
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': `export const load = require.context('./', true, ${pattern});`,
    [`src/${'a'.repeat(groups)}.ts`]: 'export const value = 1;',
  });
  // A pattern that had been run would have matched the file, leaving no finding to carry this reason.
  assert.match(reasonOf(findings[0]), /could not be matched/);
});

test('a non-literal require.context directory behaves like a non-literal import', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': 'export const load = (directory) => require.context(directory, true);',
    'src/views/home.ts': 'export const home = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/views/home.ts']);
  assert.match(reasonOf(findings[0]), /non-literal/);
});

test('an unresolved aliased import marks findings as possibly missing usage', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': "import { helper } from '@/lib/helper'; export const run = helper;",
    'src/orphan.ts': 'export const lonely = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/orphan.ts']);
  assert.match(reasonOf(findings[0]), /`@\/lib\/helper` in src\/index\.ts could not be resolved/);
});

test('an unresolved relative import only affects the folder it names', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': "import { made } from './generated/client'; import './styles.css'; export const run = made;",
    'src/generated/other.ts': 'export const other = 1;',
    'src/elsewhere/orphan.ts': 'export const lonely = 1;',
  });
  const byFile = new Map(findings.map((finding) => [finding.file, finding.contextualReason]));
  assert.match(byFile.get('src/generated/other.ts') ?? '', /`\.\/generated\/client` in src\/index\.ts/);
  assert.equal(byFile.get('src/elsewhere/orphan.ts'), undefined);
  assert.ok(byFile.has('src/elsewhere/orphan.ts'));
});

const frameworkFiles: [dependency: string, file: string][] = [
  ['nuxt', 'composables/use-user.ts'],
  ['nuxt', 'utils/user.ts'],
  ['nuxt', 'app/utils/user.ts'],
  ['nuxt', 'plugins/analytics.ts'],
  ['nuxt', 'layouts/default.ts'],
  ['nuxt', 'middleware/auth.ts'],
  ['nuxt', 'server/api/users.ts'],
  ['nuxt', 'server/middleware/log.ts'],
  ['nuxt', 'server/plugins/cache.ts'],
  ['@sveltejs/kit', 'src/hooks.server.ts'],
  ['@sveltejs/kit', 'src/hooks.client.ts'],
  ['@sveltejs/kit', 'src/hooks.ts'],
  ['@sveltejs/kit', 'src/params.ts'],
  ['@sveltejs/kit', 'src/params/id.js'],
  ['astro', 'src/content/config.ts'],
  ['astro', 'src/content.config.ts'],
  ['astro', 'src/middleware.ts'],
  ['astro', 'src/middleware.js'],
  ['astro', 'src/middleware/index.ts'],
];

test('framework convention files count only for a package that depends on the framework', () => {
  for (const [dependency, file] of frameworkFiles) {
    assert.equal(isFrameworkConventionFile(conventionFrameworks([dependency]), file), true, file);
    assert.equal(isFrameworkConventionFile(conventionFrameworks(['left-pad']), file), false, file);
    assert.equal(isFrameworkConventionFile(undefined, file), false, file);
  }
});

test('a framework convention file is not reported as unreferenced in a project that depends on the framework', async (context) => {
  const [dependency, file] = frameworkFiles[0];
  const files = { 'src/index.ts': 'export const entry = 1;', [file]: 'export const handler = () => 1;' };
  const withFramework = await scanProject(context, {
    'package.json': `{"main":"src/index.ts","dependencies":{"${dependency}":"1.0.0"}}`,
    ...files,
  });
  assert.deepEqual(summary(withFramework), []);
  const without = await scanProject(context, { 'package.json': mainOnly, ...files });
  assert.deepEqual(summary(without), [`unreferenced-file ${file}`]);
});

test('an asset or framework-virtual import behind an alias does not hedge every finding', async (context) => {
  const imports = [
    "import logo from '@/assets/logo.svg';",
    "import Foo from '@/components/Foo.vue';",
    "import '~/styles/app.css';",
    "import { useState } from '#imports';",
  ];
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': `${imports.join('\n')}\nexport const run = [logo, Foo, useState];`,
    'src/orphan.ts': 'export const lonely = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/orphan.ts']);
  assert.equal(findings[0].contextualReason, undefined);
});

test('a relative import that resolves to an unscanned file or carries a bundler query does not hedge findings', async (context) => {
  const findings = await scanProject(
    context,
    {
      'package.json': mainOnly,
      'src/index.ts': [
        "import type { Paths } from './schema';",
        "import Worker from './worker?worker';",
        "import './ignored-sibling';",
        'export const run = (paths: Paths) => Worker;',
      ].join('\n'),
      'src/schema.d.ts': 'export interface Paths { a: 1 }',
      'src/worker.ts': 'export default class Worker {}',
      'src/ignored-sibling.ts': 'export const hidden = 1;',
      'src/orphan.ts': 'export const lonely = 1;',
    },
    ['src/ignored-sibling.ts'],
  );
  const orphan = findings.find((finding) => finding.file === 'src/orphan.ts');
  assert.ok(orphan);
  assert.equal(orphan.contextualReason, undefined);
});

test('a relative import of an existing non-code file does not hedge findings, a missing one does', async (context) => {
  const assets = ['shader.glsl', 'page.hbs', 'config.toml', 'addon.node', 'manual.pdf'];
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': `${assets.map((asset, index) => `import asset${index} from './${asset}';`).join('\n')}\nexport const run = 1;`,
    ...Object.fromEntries(assets.map((asset) => [`src/${asset}`, 'asset'])),
    'src/orphan.ts': 'export const lonely = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/orphan.ts']);
  assert.equal(findings[0].contextualReason, undefined);
  const missing = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': "import shader from './absent.glsl';\nexport const run = shader;",
    'src/orphan.ts': 'export const lonely = 1;',
  });
  assert.match(reasonOf(missing[0]), /`\.\/absent\.glsl` in src\/index\.ts could not be resolved/);
});

test('a literal pattern call with an unusable regex is scoped and does not call itself non-literal', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': "export const load = require.context('./views', true, /^\\.\\/(?!index).*\\.js$/);",
    'src/views/page.ts': 'export const page = 1;',
    'other/orphan.ts': 'export const lonely = 1;',
  });
  assert.equal(findings.find((finding) => finding.file === 'other/orphan.ts')?.contextualReason, undefined);
  const scoped = findings.find((finding) => finding.file === 'src/views/page.ts');
  assert.ok(scoped);
  assert.match(reasonOf(scoped), /could not be matched against project files/);
  assert.doesNotMatch(reasonOf(scoped), /non-literal/);
});

test('an alias pattern matches the files its tail names and keeps fixes elsewhere', async (context) => {
  const calls = [
    "import.meta.glob(['@/views/**/*.ts', '@/components/*.ts'])",
    "[require.context('@/components', true, /\\.ts$/), require.context('@/views', false)]",
    "[require.context('@/components', true, /^\\.\\/(?!index).*\\.ts$/), require.context('~/views', true)]",
  ];
  for (const call of calls) {
    const findings = await scanProject(context, {
      'package.json': '{"private":true}',
      'src/index.ts': `import { run } from './helpers'; run(); export const load = ${call};`,
      'src/helpers.ts':
        'export interface Payload { id: string }\nexport function run(): string { const p: Payload = {id: "x"}; return p.id; }',
      'src/views/Home.ts': 'export const home = 1;',
      'src/components/Card.ts': 'export const card = 1;',
    });
    assert.deepEqual(summary(findings), ['unused-export src/helpers.ts'], call);
    assert.ok(findings[0].fix, call);
    assert.equal(findings[0].contextualReason, undefined, call);
  }
});

test('an alias pattern with nothing after the alias keeps the whole-project scope and its reason', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': "export const load = import.meta.glob('@/**');",
    'src/orphan.ts': 'export const lonely = 1;',
  });
  assert.match(reasonOf(findings[0]), /could not be matched against project files/);
});

test('tsconfig paths aliases scope globs and missing imports to their folders, not other packages', async (context) => {
  const findings = await scanProject(context, {
    'package.json': '{"private":true}',
    'packages/web/package.json': '{"name":"web","main":"src/index.ts"}',
    'packages/web/tsconfig.json': '{"compilerOptions":{"paths":{"~/*":["./src/*"],"@modules/*":["./src/modules/*"]}}}',
    'packages/web/src/index.ts': [
      "import { query } from '~/helpers/backend/graphql';",
      "export const modules = import.meta.glob('@modules/*.ts', { eager: true }); query();",
    ].join('\n'),
    'packages/web/src/modules/router.ts': 'export default {};',
    'packages/web/src/helpers/backend/client.ts': 'export const client = 1;',
    'packages/web/src/orphan.ts': 'export const lonely = 1;',
    'packages/api/package.json': '{"name":"api","main":"src/main.ts"}',
    'packages/api/src/main.ts': "import { used } from './errors'; console.log(used);",
    'packages/api/src/errors.ts': "export const used = 'used';\nexport const nobodyImports = 'unused';",
    'packages/api/src/types/Email.ts': 'export interface Email { to: string }',
  });
  const reasons = Object.fromEntries(findings.map((finding) => [finding.file, finding.contextualReason]));
  assert.deepEqual(Object.keys(reasons).sort(), [
    'packages/api/src/errors.ts',
    'packages/api/src/types/Email.ts',
    'packages/web/src/helpers/backend/client.ts',
    'packages/web/src/orphan.ts',
  ]);
  assert.match(reasons['packages/web/src/helpers/backend/client.ts'] ?? '', /`~\/helpers\/backend\/graphql`/);
  for (const file of ['packages/api/src/errors.ts', 'packages/api/src/types/Email.ts', 'packages/web/src/orphan.ts'])
    assert.equal(reasons[file], undefined, file);
});

test('an alias resolving to excluded project code leaves its siblings unqualified', async (context) => {
  const findings = await scanProject(
    context,
    {
      'package.json': mainOnly,
      'tsconfig.json': '{"compilerOptions":{"paths":{"@modules/*":["./src/modules/*"]}}}',
      'src/index.ts': "import '@modules/generated';",
      'src/modules/generated.ts': 'export const generated = 1;',
      'src/modules/client.ts': 'export const client = 1;',
    },
    ['src/modules/generated.ts'],
  );
  assert.deepEqual(summary(findings), ['unreferenced-file src/modules/client.ts']);
  assert.equal(findings[0].contextualReason, undefined);
});

test('missing tsconfig aliases with scoped package names only affect their mapped folder', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'tsconfig.json': '{"compilerOptions":{"paths":{"@modules/*":["./src/modules/*"]}}}',
    'src/index.ts': "import '@modules/generated';",
    'src/modules/client.ts': 'export const client = 1;',
    'src/other.ts': 'export const other = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/modules/client.ts', 'unreferenced-file src/other.ts']);
  assert.match(reasonOf(findings.find(({ file }) => file === 'src/modules/client.ts')), /@modules\/generated/);
  assert.equal(findings.find(({ file }) => file === 'src/other.ts')?.contextualReason, undefined);
});

test('glob character classes and alias exclusions preserve unrelated matches', async (context) => {
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'tsconfig.json': '{"compilerOptions":{"paths":{"@/*":["./src/*"]}}}',
    'src/index.ts': "export const views = import.meta.glob(['./**/views/[ab].ts', '!@/views/*.ts', '!~/views/*.ts']);",
    'src/views/a.ts': 'export const excluded = 1;',
    'src/nested/views/a.ts': 'export const first = 1;',
    'src/nested/views/b.ts': 'export const second = 1;',
    'src/nested/views/c.ts': 'export const third = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file src/nested/views/c.ts', 'unreferenced-file src/views/a.ts']);
});

test('an unprobeable asset leaves unresolved evidence', async (context) => {
  const basename = 'a'.repeat(300);
  const findings = await scanProject(context, {
    'package.json': mainOnly,
    'src/index.ts': "import './" + basename + ".glsl';",
    'src/other.ts': 'export const other = 1;',
  });
  assert.match(reasonOf(findings[0]), /glsl.*could not be resolved/);
});

test('a root-absolute glob resolves against the package that holds the calling file', async (context) => {
  const findings = await scanProject(context, {
    'package.json': '{"private":true}',
    'apps/web/package.json': '{"name":"web","main":"src/index.ts"}',
    'apps/web/src/index.ts': "export const pages = import.meta.glob('/src/pages/*.ts');",
    'apps/web/src/pages/home.ts': 'export const home = 1;',
    'apps/web/src/other.ts': 'export const other = 1;',
  });
  assert.deepEqual(summary(findings), ['unreferenced-file apps/web/src/other.ts']);
});
