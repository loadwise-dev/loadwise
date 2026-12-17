// A Nuxt 4 checkout's root tsconfig.json only references the configs `nuxi prepare` writes into `.nuxt/`, so a fresh
// checkout must still be scanned rather than fail on configs that do not exist yet.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { executable } from '../../lib/performance/engine/native-runtime.js';
import { tempProject } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const cli = path.join(import.meta.dirname, '..', '..', 'bin', 'loadwise.js');
const [nodeMajor, nodeMinor] = process.versions.node.split('.').map(Number);
let nativeSkip: string | false =
  nodeMajor < 22 || (nodeMajor === 22 && nodeMinor < 13) ? 'native requires Node 22.13+' : false;
try {
  if (!nativeSkip) executable();
} catch {
  nativeSkip = 'optional native compiler is absent';
}

const unpreparedNote = /references configs that are not generated yet/g;
const sequentialFetch = (name: string) =>
  `export async function ${name}(urls: string[]) {\n  const responses = [];\n  for (const url of urls) {\n    responses.push(await fetch(url));\n  }\n  return responses;\n}\n`;

const nuxtFiles = {
  'package.json': '{"name":"nuxt4-app","private":true,"type":"module","dependencies":{"nuxt":"^4.0.0"}}',
  'nuxt.config.ts': 'export default defineNuxtConfig({});\n',
  'app/app.vue':
    '<template>\n  <input type="text" v-model="name" />\n</template>\n\n<script setup lang="ts">\nconst name = ref("");\n</script>\n',
  'app/utils/load.ts': sequentialFetch('loadItems'),
  'server/api/items.ts': sequentialFetch('readItems'),
  'server/utils/run.ts':
    "import { exec } from 'node:child_process';\nexport function run(command: string) {\n  exec('ls ' + command);\n}\n",
};

const nuxtReferences = JSON.stringify({
  files: [],
  references: ['app', 'server', 'shared', 'node'].map((name) => ({ path: `./.nuxt/tsconfig.${name}.json` })),
});

interface CheckerReport {
  findings: { ruleId: string; file: string }[];
}

function runChecker(root: string, args: readonly string[], environment: NodeJS.ProcessEnv = {}) {
  return spawnSync(process.execPath, [cli, ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...process.env, ...environment },
  });
}

function findingFiles(stdout: string): string[] {
  const report: CheckerReport = JSON.parse(stdout);
  return [...new Set(report.findings.map(({ file }) => file.replaceAll('\\', '/')))].sort();
}

function nuxtProject(context: TestContext, references = nuxtReferences, extraFiles: Record<string, string> = {}) {
  return optedInProject(context, { ...nuxtFiles, 'tsconfig.json': references, ...extraFiles }, { isolate: false });
}

const expectedFiles: Record<string, string[]> = {
  perf: ['app/utils/load.ts', 'server/api/items.ts'],
  rel: ['app/utils/load.ts', 'server/api/items.ts'],
  sec: ['server/utils/run.ts'],
  a11y: ['app/app.vue'],
};

for (const engine of ['js', 'native'] as const) {
  for (const [checker, files] of Object.entries(expectedFiles)) {
    test(
      `${checker} --engine ${engine} checks an unprepared Nuxt 4 project with one note`,
      { skip: engine === 'native' && nativeSkip },
      (context) => {
        const root = nuxtProject(context);
        const result = runChecker(root, [checker, '-p', '.', '--json', '--include-contextual', '--engine', engine]);
        assert.ok(result.status === 0 || result.status === 1, result.stderr);
        assert.equal(result.stderr.match(unpreparedNote)?.length, 1, result.stderr);
        assert.match(
          result.stderr,
          /checked the sources in .* with default settings\. Run `nuxi prepare` for full coverage\./,
        );
        const found = findingFiles(result.stdout);
        for (const file of files) assert.ok(found.includes(file), `${file} has no finding: ${found.join(', ')}`);
      },
    );
  }

  test(
    `--engine ${engine} still fails on a missing reference outside a generated folder`,
    { skip: engine === 'native' && nativeSkip },
    (context) => {
      const references = JSON.stringify({
        files: [],
        references: [{ path: './.nuxt/tsconfig.app.json' }, { path: './packages/web/tsconfig.json' }],
      });
      const root = nuxtProject(context, references);
      const result = runChecker(root, ['perf', '-p', '.', '--json', '--engine', engine]);
      assert.equal(result.status, 2);
      assert.match(result.stderr, /Project config does not exist: .*packages[\\/]web[\\/]tsconfig\.json/);
    },
  );

  test(
    `--engine ${engine} follows the references that exist and notes the ungenerated ones`,
    { skip: engine === 'native' && nativeSkip },
    (context) => {
      const references = JSON.stringify({
        files: [],
        references: [{ path: './tsconfig.app.json' }, { path: './.nuxt/tsconfig.server.json' }],
      });
      const root = nuxtProject(context, references, { 'tsconfig.app.json': '{"include":["app/**/*.ts"]}' });
      const result = runChecker(root, ['rel', '-p', '.', '--json', '--engine', engine]);
      assert.ok(result.status === 0 || result.status === 1, result.stderr);
      assert.equal(result.stderr.match(unpreparedNote)?.length, 1, result.stderr);
      assert.match(result.stderr, /\(\.nuxt\/tsconfig\.server\.json\); checked the project without them\./);
      assert.ok(findingFiles(result.stdout).includes('app/utils/load.ts'));
    },
  );

  test(
    `--engine ${engine} checks the folder when the config lists only declarations and missing files`,
    { skip: engine === 'native' && nativeSkip },
    (context) => {
      const references = JSON.stringify({
        files: ['env.d.ts', 'missing.ts'],
        references: [{ path: './.nuxt/tsconfig.app.json' }],
      });
      const root = nuxtProject(context, references, { 'env.d.ts': 'declare const buildId: string;\n' });
      const result = runChecker(root, ['perf', '-p', '.', '--json', '--include-contextual', '--engine', engine]);
      assert.ok(result.status === 0 || result.status === 1, result.stderr);
      assert.match(result.stderr, /checked the sources in .* with default settings/);
      const found = findingFiles(result.stdout);
      for (const file of expectedFiles.perf)
        assert.ok(found.includes(file), `${file} has no finding: ${found.join(', ')}`);
    },
  );
}

test('worker threads report the same findings as the main thread beside an ungenerated reference', (context) => {
  const references = JSON.stringify({
    files: [],
    references: [
      { path: './tsconfig.app.json' },
      { path: './tsconfig.server.json' },
      { path: './.nuxt/tsconfig.node.json' },
    ],
  });
  const root = nuxtProject(context, references, {
    'tsconfig.app.json': '{"include":["app/**/*.ts"]}',
    'tsconfig.server.json': '{"include":["server/**/*.ts"]}',
  });
  const args = ['perf', '-p', '.', '--json', '--include-contextual'];
  const sequential = runChecker(root, args, { LOADWISE_CONCURRENCY: 'off' });
  const parallel = runChecker(root, args, { LOADWISE_CONCURRENCY: '2' });
  assert.ok(sequential.status === 0 || sequential.status === 1, sequential.stderr);
  assert.equal(parallel.stdout, sequential.stdout);
  assert.deepEqual(findingFiles(parallel.stdout), ['app/utils/load.ts', 'server/api/items.ts']);
});
