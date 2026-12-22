import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from './temp-project.js';

const cli = path.join(import.meta.dirname, '..', '..', 'bin', 'loadwise.js');
const loaderSource =
  'export async function load(url: string) {\n  const response = await fetch(url);\n  return response.json();\n}\n';

function runChecker(args: readonly string[], cwd?: string) {
  return spawnSync(process.execPath, [cli, ...args], { cwd, encoding: 'utf8', windowsHide: true });
}

const escapeRegExp = (text: string) => text.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');

for (const [folder, base, command] of [
  ['.astro', '.astro/tsconfig.json', 'astro sync'],
  ['.nitro', '.nitro/types/tsconfig.json', 'nitro prepare'],
  ['.next', '.next/types/tsconfig.json', 'next typegen'],
  ['.output', '.output/types/tsconfig.json', 'the framework build'],
] as const) {
  for (const checker of ['perf', 'rel', 'sec', 'a11y']) {
    test(`${checker} scans past an ungenerated ${folder} base with a note`, (context) => {
      const root = tempProject(context, {
        'tsconfig.json': `{"extends":"./${base}","include":["src"]}`,
        'src/load.ts': loaderSource,
      });
      const result = runChecker([checker, '-p', root, '--json']);
      assert.notEqual(result.status, 2, result.stderr);
      if (checker === 'a11y') return;
      assert.match(result.stderr, new RegExp(`Note: .*${escapeRegExp(folder)}.*${escapeRegExp(command)}`));
    });
  }
}

test('a missing relative base outside a generated folder is named and the rest is still scanned', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': '{"extends":"./.config/tsconfig.json","include":["src"]}',
    'src/load.ts': loaderSource,
  });
  const result = runChecker(['rel', '-p', root, '--json', '--include-contextual'], root);
  assert.equal(result.status, 2);
  assert.match(result.stderr, /Note: .*\.config[\\/]tsconfig\.json/);
  assert.match(result.stdout, /"file": ?"src\/load\.ts"/);
});

// immich's web package before it moved to `$app/tsconfig`: a nested SvelteKit package, scanned from its own folder
// as the recall harness does, whose JSONC tsconfig extends the never-synced `.svelte-kit/tsconfig.json`.
test('every checker reports findings for a nested SvelteKit package that was never synced', (context) => {
  const root = tempProject(context, {
    'package.json': '{"name":"immich-monorepo","private":true}',
    'web/package.json': '{"name":"immich-web","private":true,"type":"module"}',
    'web/tsconfig.json':
      '{\n  "extends": "./.svelte-kit/tsconfig.json",\n  "compilerOptions": {\n    "allowJs": true,\n    "checkJs": true,\n    "strict": true,\n    "types": ["vitest/globals"],\n  }\n}\n',
    'web/src/lib/modals/SecretModal.svelte':
      '<script lang="ts">\n  let secret = "";\n</script>\n\n<input type="text" bind:value={secret} />\n',
    'web/src/lib/api.ts': loaderSource,
  });
  const web = path.join(root, 'web');
  for (const [checker, section] of [
    ['perf', 'performance'],
    ['rel', 'reliability'],
    ['sec', 'security'],
    ['a11y', 'accessibility'],
  ] as const) {
    const result = runChecker(['check', web, '--json', '--include-contextual', '--only', checker], web);
    assert.notEqual(result.status, 2, `${checker}: ${result.stderr}`);
    const report: Record<string, { findings?: { ruleId: string }[] } | null> = JSON.parse(result.stdout);
    const findings = report[section]?.findings;
    assert.ok(Array.isArray(findings), `${checker} produced no findings section`);
    if (checker === 'a11y') {
      assert.ok(findings.some((finding) => finding.ruleId === 'a11y-missing-form-label'));
    } else {
      assert.match(result.stderr, /Note: .*\.svelte-kit.*svelte-kit sync/);
    }
  }
});
