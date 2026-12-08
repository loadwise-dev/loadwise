// command-injection through cross-spawn and the execa and zx `$` templates. The templates quote each
// value as one argument, so only a `sh -c` script or execa's `shell` option reaches a shell parser.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const ruleId = 'command-injection';
const script = [
  'type Script = {',
  '  (pieces: TemplateStringsArray, ...values: unknown[]): Promise<unknown>;',
  '  (options: object): Script;',
  '  sync: Script;',
  '};',
  'export declare const $: Script;',
].join('\n');
const packages = {
  ...stubs.express,
  'node_modules/cross-spawn/index.d.ts': [
    'declare function spawn(command: string, args?: readonly string[], options?: object): unknown;',
    'declare namespace spawn {',
    '  function sync(command: string, args?: readonly string[], options?: object): unknown;',
    '}',
    'export = spawn;',
  ].join('\n'),
  'node_modules/execa/index.d.ts': script,
  'node_modules/zx/index.d.ts': script,
};

function route(...body: string[]) {
  return [
    "import express from 'express';",
    "import spawn = require('cross-spawn');",
    "import { $ } from 'execa';",
    "import { $ as zx } from 'zx';",
    'const app = express();',
    "app.post('/x', (req, res) => {",
    ...body,
    '});',
  ].join('\n');
}

function commandLines(source: string) {
  const { typed } = lintBothWays(source, packages);
  return typed.filter((finding: Finding) => finding.ruleId === ruleId).map((finding: Finding) => finding.line);
}

test('request data in a cross-spawn shell, an execa or zx `sh -c` script and an execa shell template is reported', () => {
  const source = route(
    "spawn('sh', ['-c', `tar xf ${req.body.archive}`]);",
    "spawn.sync('grep', [req.body.pattern], { shell: true });",
    '$`sh -c ${req.body.script}`;',
    '$({ shell: true })`ls ${req.query.dir}`;',
    'zx`bash -c ${req.body.command}`;',
    'zx.sync`sh -c "tar xf ${req.body.file}"`;',
  );
  assert.deepEqual(commandLines(source), [7, 8, 9, 10, 11, 12]);
});

test('array arguments without a shell, quoted template values and positional script arguments are silent', () => {
  const source = route(
    "spawn('git', ['log', req.query.ref]);",
    "spawn('sh', ['-c', 'echo done']);",
    '$`ls ${req.query.dir}`;',
    '$`sh -c echo ${req.body.argument}`;',
    'zx`ls ${req.query.dir}`;',
    'zx({ shell: true })`ls ${req.query.dir}`;',
    'zx`sh -c "echo done" ${req.body.argument}`;',
  );
  assert.deepEqual(commandLines(source), []);
});

test('template arrays split into arguments and a zx script ends at its closing quote', () => {
  const source = route(
    "$`sh -c ${['echo done', req.body.argument]}`;",
    'zx`sh -c "echo done"; printf ${req.body.argument}`;',
    'zx`sh -c "echo \\\\"done\\\\""; printf ${req.body.argument}`;',
    "$`sh -c ${[req.body.script, 'name']}`;",
    'zx`sh -c "echo ${req.body.text}"; printf done`;',
  );
  assert.deepEqual(commandLines(source), [10, 11]);
});

test('a required execa tag, `$` aliases, cmd and PowerShell templates and a required cross-spawn member are reported', () => {
  const source = route(
    "require('execa').$`sh -c ${req.body.script}`;",
    'const run = $;',
    'run`bash -c ${req.body.script}`;',
    'const shell = $({ shell: true });',
    'shell`ls ${req.query.dir}`;',
    '$`cmd /c type ${req.query.file}`;',
    'zx`pwsh -Command Get-Item ${req.query.path}`;',
    "const crossSpawn = require('cross-spawn').spawn;",
    "crossSpawn('grep', [req.body.pattern], { shell: true });",
  );
  assert.deepEqual(commandLines(source), [7, 9, 11, 12, 13, 15]);
});

test('quoted arguments through a required tag or an alias, and a required cross-spawn member without a shell, are silent', () => {
  const source = route(
    "require('execa').$`ls ${req.query.dir}`;",
    "require('other').$`sh -c ${req.body.script}`;",
    'const run = $;',
    'run`ls ${req.query.dir}`;',
    "const crossSpawn = require('cross-spawn').spawn;",
    "crossSpawn('git', ['log', req.query.ref]);",
  );
  assert.deepEqual(commandLines(source), []);
});
