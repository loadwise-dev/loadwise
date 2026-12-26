import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import { tempProject } from './temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const octalScript = "const banner = '\\033[1;92mpnpm\\033[0;31m';\nconsole.error(banner, 0777, 08);\n";
const closureJSDoc = [
  '/**',
  ' * @typedef {function(): Promise<object>} GetFreeTier',
  ' */',
  'module.exports = class Routing {',
  '  /** @typedef {URL} */',
  '  #siteUrl;',
  '};',
  '',
].join('\n');
const strictFunction = "function run() {\n  'use strict';\n  return '\\033';\n}\n";

// The files each checker could not parse, by name, with the reason it gave.
function skippedFiles(directory: string, checker: string) {
  const result = spawnSync(process.execPath, [bin, checker, '--json'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
  });
  assert.equal(result.status, 2, `${checker}: ${result.stderr}`);
  const report: { skippedFiles?: { file: string; reason: string }[] } = JSON.parse(result.stdout);
  return new Map((report.skippedFiles ?? []).map(({ file, reason }) => [path.basename(file), reason]));
}

test('checkers scan valid JavaScript that strict parsing or a Closure JSDoc type used to skip', (context) => {
  const directory = tempProject(context, {
    'package.json': '{ "private": true, "type": "commonjs" }\n',
    'jsconfig.json': JSON.stringify({ compilerOptions: { checkJs: false, module: 'nodenext', strict: true } }),
    // Legacy octal forms are valid in a sloppy-mode script.
    'banner.js': octalScript,
    'banner.cjs': octalScript,
    'routing.js': closureJSDoc,
    'broken.mjs': "export const banner = '\\033';\n",
    'module.js': `${octalScript}export {};\n`,
    'strict.js': `'use strict';\n${octalScript}`,
    'types.ts': octalScript,
    'function.js': strictFunction,
    'class.js': "class Banner {\n  text = '\\033';\n}\n",
    'template.js': 'const banner = `\\033`;\n',
    'esm/package.json': '{ "type": "module" }\n',
    'esm/script.js': octalScript,
    'binding.mjs': 'request.then(({ return }) => {});',
    'extra.mjs': 'const invalid = call());',
  });
  for (const checker of ['perf', 'rel', 'maint']) {
    const skipped = skippedFiles(directory, checker);
    assert.deepEqual(
      [...skipped.keys()].sort(),
      [
        'binding.mjs',
        'broken.mjs',
        'class.js',
        'extra.mjs',
        'function.js',
        'module.js',
        'script.js',
        'strict.js',
        'template.js',
        'types.ts',
      ],
      checker,
    );
    assert.match(skipped.get('binding.mjs') ?? '', /TS1005.*reserved property name/, checker);
    assert.doesNotMatch(skipped.get('extra.mjs') ?? '', /reserved property name/, checker);
  }
});
