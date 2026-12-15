// command-injection: request data in a command line a shell parses. Fixed commands, array arguments
// without a shell, environment values and untraced wrapper parameters (contextual) are covered.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, lintWithoutTypes, stubs } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const ruleId = 'command-injection';
const packages = {
  ...stubs.express,
  'node_modules/@types/node/index.d.ts': [
    "declare module 'child_process' {",
    '  export function exec(command: string, callback?: unknown): void;',
    '  export function execSync(command: string): string;',
    '  export function execFile(file: string, args: string[], options?: object): void;',
    '  export function spawn(command: string, args?: string[], options?: object): void;',
    '}',
    "declare module 'node:child_process' { export * from 'child_process'; }",
    "declare module 'util' { export function promisify<T>(fn: T): (...args: unknown[]) => Promise<unknown>; }",
    'declare const process: { env: Record<string, string | undefined> };',
  ].join('\n'),
  'node_modules/execa/index.d.ts': [
    'export declare function execa(file: string, args?: string[], options?: object): Promise<unknown>;',
    'export declare function execaCommand(command: string): Promise<unknown>;',
  ].join('\n'),
};

function route(...body: string[]) {
  return [
    "import express from 'express';",
    "import { exec, execSync, execFile, spawn } from 'node:child_process';",
    "import * as cp from 'child_process';",
    "import { promisify } from 'util';",
    "import { execa, execaCommand } from 'execa';",
    'const execAsync = promisify(exec);',
    'const app = express();',
    "app.post('/x', (req, res) => {",
    ...body,
    '});',
  ].join('\n');
}

function commandFindings(source: string) {
  const { typed } = lintBothWays(source, packages);
  return typed
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => [finding.line, finding.contextualReason ? 'C' : 'D']);
}

test('shell launch follows constant arguments and absolute PowerShell paths', () => {
  const source = route(
    "const options = ['-c', req.body.script];",
    "spawn('/usr/local/bin/sh', options);",
    "spawn('/opt/pwsh', ['-EncodedCommand', req.body.script]);",
    "spawn('/opt/tool', options);",
  );
  assert.deepEqual(commandFindings(source), [
    [9, 'D'],
    [11, 'D'],
  ]);
});

test('combined shell flags and cmd /K select script arguments, not positional data', () => {
  const source = route(
    "spawn('bash', ['-lc', req.body.script]);",
    "spawn('/bin/sh', ['-ec', req.body.script]);",
    "spawn('cmd.exe', ['/K', req.body.script]);",
    "spawn('bash', ['-lc', 'echo done', req.body.value]);",
    "spawn('bash', ['--norc', req.body.value]);",
  );
  assert.deepEqual(commandFindings(source), [
    [9, 'D'],
    [10, 'D'],
    [11, 'D'],
  ]);
});

test('request data in exec, a promisified exec, a shell spawn and execa commands is reported', () => {
  const source = route(
    'exec(`convert ${req.body.file} out.png`);',
    "const name = req.query.name;\ncp.execSync('git log ' + name);",
    'execAsync(`ping ${req.query.host}`);',
    "spawn('sh', ['-c', `tar xf ${req.body.archive}`]);",
    "execFile('grep', [req.body.pattern], { shell: true });",
    'execaCommand(`ls ${req.query.dir}`);',
    "execa('ls', [req.query.dir], { shell: true });",
  );
  assert.deepEqual(commandFindings(source), [
    [9, 'D'],
    [11, 'D'],
    [12, 'D'],
    [13, 'D'],
    [14, 'D'],
    [15, 'D'],
    [16, 'D'],
  ]);
  assert.equal(
    lintWithoutTypes(source, packages)[0].message,
    '`req.body.file` reaches a shell command line, so shell metacharacters in it run as commands. Call `execFile`/`spawn` without `shell` and pass the value as an array element.',
  );
});

test('fixed commands, argument arrays without a shell and environment values are silent', () => {
  const source = route(
    "exec('git status');",
    "execFile('convert', [req.body.file, 'out.png']);",
    "spawn('git', ['log', req.query.ref]);",
    "spawn('sh', ['-c', 'echo done']);",
    'execSync(`deploy ${process.env.TARGET}`);',
    "execa('ls', [req.query.dir]);",
    "execFile('grep', [req.body.pattern], { shell: false });",
  );
  assert.deepEqual(commandFindings(source), []);
});

test('finite whole-token guards protect proven primitive strings in a fixed command', () => {
  for (const [declaration, guard] of [
    ['const first = String(req.body.choice);', 'if (!/^short$/.test(first)) return;'],
    ['const first = `${req.body.choice}`;', 'if (!/^(short|long)$/.test(String(first))) return;'],
    [
      "const first = String(req.body.choice).split(',').join('');",
      'if (!/^(?:short|long)$/.test(String(first))) return;',
    ],
    ["const [first] = String(req.body.choice).split(',');", 'if (!/^(short|long)$/.test(String(first))) return;'],
  ]) {
    const source = route(
      declaration,
      guard,
      'const choice = first;',
      "exec('echo ' + choice);",
      'spawn(`printf ${choice}`, [], { shell: true });',
    );
    assert.deepEqual(commandFindings(source), [], declaration);
  }
});

test('shell token proof requires a stable primitive, a dominant exact guard and a complete token', () => {
  const declaration = 'const choice = String(req.body.choice);';
  const guard = 'if (!/^(short|long)$/.test(String(choice))) return;';
  const call = "exec('echo ' + choice);";
  const cases = [
    [declaration, 'if (!/(short|long)/.test(String(choice))) return;', call],
    [declaration, 'if (!/^(short|long)$/m.test(String(choice))) return;', call],
    [declaration, 'if (req.body.enabled && !/^(short|long)$/.test(String(choice))) return;', call],
    [declaration, 'if (!/^(short|long)$/.test(String(req.body.other))) return;', call],
    ['const choice = req.body.choice as string;', guard, call],
    ['function readChoice(value) { return value; }', 'const choice = readChoice(req.body.choice);', guard, call],
    ['const String = (value) => value;', declaration, guard, call],
    [declaration, guard, 'let copy = choice; copy = req.body.other;', "exec('echo ' + copy);"],
    [declaration, guard, "exec('echo ' + choice + req.body.other);"],
  ];
  for (const body of cases) {
    const commandLine = 8 + body.length; // The last line follows the eight-line route prelude.
    assert.deepEqual(commandFindings(route(...body)), [[commandLine, 'D']], body.join('\n'));
  }
});

test('a finite guard on String() of a proven string pins the value for any command, as the bare guard does', () => {
  const declaration = 'const choice = String(req.body.choice);';
  for (const guard of [
    'if (!/^(short|long)$/.test(String(choice))) return;',
    'if (!/^(short|long)$/.test(choice)) return;',
  ]) {
    for (const call of [
      "exec('echo' + choice);",
      'exec(choice);',
      "exec('other-tool ' + choice);",
      "exec('echo ' + choice, { shell: 'custom-shell' });",
    ]) {
      assert.deepEqual(commandFindings(route(declaration, guard, call)), [], `${guard}\n${call}`);
    }
  }
});

test('an interpolated wrapper parameter with no traced caller is contextual; a bare one is silent', () => {
  const source = [
    "import { exec } from 'child_process';",
    'export function run(directory: string, command: string) {',
    '  exec(`cd ${directory} && make`);',
    '  exec(command);',
    '}',
  ].join('\n');
  const findings = lintBothWays(source, packages).typed.filter((finding: Finding) => finding.ruleId === ruleId);
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.contextualReason]),
    [[3, 'The interpolated value is a parameter with no traced caller; confirm no caller passes request data.']],
  );
});

test('a request value reaching a helper is default', () => {
  const source = [
    "import express from 'express';",
    "import { exec } from 'child_process';",
    'function thumbnail(file: string) { exec(`convert ${file} thumb.png`); }',
    'const app = express();',
    "app.post('/x', (req, res) => thumbnail(req.body.file));",
  ].join('\n');
  assert.deepEqual(commandFindings(source), [[3, 'D']]);
});

test('an exec function that is not from child_process is not a sink', () => {
  const source = route('const db = { exec(text: string) {} };', 'db.exec(`VACUUM ${req.query.table}`);');
  assert.deepEqual(commandFindings(source), []);
});

test('shell options held in a constant or spread into the options object still run a shell', () => {
  const source = route(
    'const shellOptions = { shell: true };',
    'execFile(req.body.program, [], shellOptions);',
    'spawn(req.query.cmd, [], { ...shellOptions });',
    'const plainOptions = { shell: false };',
    "execFile('grep', [req.body.pattern], plainOptions);",
    'exec(...[req.body.command]);',
  );
  assert.deepEqual(commandFindings(source), [
    [10, 'D'],
    [11, 'D'],
    [14, 'D'],
  ]);
});

test('the last shell setting wins across spreads, aliases and later field writes', () => {
  const source = route(
    'const on = { shell: true };',
    'const off = { shell: false };',
    "const plain = { cwd: '/' };",
    "spawn('grep', [req.body.pattern], { ...on, ...off });",
    "spawn('grep', [req.body.pattern], { ...on, ...plain });",
    'const deep = { ...{ ...{ ...{ ...on } } } };',
    "spawn('grep', [req.body.pattern], deep);",
    'const renamed = on;',
    'const again = renamed;',
    "spawn('grep', [req.body.pattern], again);",
    "const later: { cwd: string; shell?: boolean } = { cwd: '/' };",
    'later.shell = true;',
    "spawn('grep', [req.body.pattern], later);",
    'const disabled = { shell: true };',
    'disabled.shell = false;',
    "spawn('grep', [req.body.pattern], disabled);",
  );
  assert.deepEqual(commandFindings(source), [
    [13, 'D'],
    [15, 'D'],
    [18, 'D'],
    [21, 'D'],
  ]);
});

test('shell option resolution respects constant values, shorthand and unknown overrides', () => {
  const source = route(
    'const shell = true; const enabled = shell; let mutable = true;',
    "spawn('tool', [req.body.value], { shell });",
    "spawn('tool', [req.body.value], { shell: enabled });",
    "spawn('tool', [req.body.value], { shell: '' });",
    "spawn('tool', [req.body.value], { shell: mutable });",
    "spawn('tool', [req.body.value], { shell, ...req.body.options });",
    "spawn('tool', [req.body.value], { ...req.body.options, shell });",
    "spawn('tool', [req.body.value], { shell: false });",
  );
  assert.deepEqual(commandFindings(source), [
    [10, 'D'],
    [11, 'D'],
    [15, 'D'],
  ]);
});

test('only field writes before the call change its shell setting, and an unresolved write disables it', () => {
  const source = route(
    'const enabled = true;',
    'const early = { shell: false };',
    "spawn('tool', [req.body.value], early);",
    'early.shell = enabled;',
    'const dynamic = { shell: enabled };',
    'dynamic[req.body.optionName] = false;',
    "spawn('tool', [req.body.value], dynamic);",
    'const kept = { shell: enabled };',
    "spawn('tool', [req.body.value], kept);",
    'const before = { shell: false };',
    'before.shell = enabled;',
    "spawn('tool', [req.body.value], before);",
  );
  assert.deepEqual(commandFindings(source), [
    [17, 'D'],
    [20, 'D'],
  ]);
});

test('a compound shell assignment does not replace the setting, while a plain one does', () => {
  const source = route(
    'const enabled = true;',
    'const andAssigned = { shell: false };',
    'andAssigned.shell &&= enabled;',
    "spawn('tool', [req.body.value], andAssigned);",
    'const nullishAssigned = { shell: false };',
    'nullishAssigned.shell ??= enabled;',
    "spawn('tool', [req.body.value], nullishAssigned);",
    'const plainAssigned = { shell: false };',
    'plainAssigned.shell = enabled;',
    "spawn('tool', [req.body.value], plainAssigned);",
  );
  assert.deepEqual(commandFindings(source), [[18, 'D']]);
});

test('a write in another function is unresolved, and a spread copies only writes made before it', () => {
  const source = route(
    'const shared = { shell: true };',
    'function run() {',
    "  spawn('tool', [req.body.value], shared);",
    '}',
    'shared.shell = false;',
    'run();',
    'const copied = { shell: false };',
    'const copy = { ...copied };',
    'copied.shell = true;',
    "spawn('tool', [req.body.value], copy);",
    'const early = { shell: false };',
    'early.shell = true;',
    'const late = { ...early };',
    "spawn('tool', [req.body.value], late);",
  );
  assert.deepEqual(commandFindings(source), [[22, 'D']]);
});

test('a literal spread passes its elements in order, so a later element is not the command', () => {
  const source = route("exec(...['echo fixed', { cwd: req.body.dir }]);", "exec(...[req.body.command, { cwd: '/' }]);");
  assert.deepEqual(commandFindings(source), [[10, 'D']]);
});

test('every argument after `cmd /c` and a PowerShell `-c` in any case reaches the shell', () => {
  const source = route(
    "spawn('cmd', ['/c', 'echo', req.body.text]);",
    "spawn('cmd.exe', ['/S', '/C', 'type', req.query.file]);",
    "spawn('powershell', ['-COMMAND', 'Get-Item', req.query.path]);",
    "spawn('pwsh', ['-c', req.body.script]);",
    "execFile('powershell.exe', ['-NoProfile', '-Com', `Write-Output ${req.body.text}`]);",
  );
  assert.deepEqual(commandFindings(source), [
    [9, 'D'],
    [10, 'D'],
    [11, 'D'],
    [12, 'D'],
    [13, 'D'],
  ]);
});

test('positional arguments after `sh -c`, `sh -C` and PowerShell `-File` arguments are silent', () => {
  const source = route(
    "spawn('sh', ['-c', 'echo \"$1\"', 'sh', req.body.text]);",
    "spawn('sh', ['-C', req.body.text]);",
    "spawn('powershell', ['-File', 'report.ps1', req.body.text]);",
    "spawn('cmd', ['/d', 'report.cmd']);",
  );
  assert.deepEqual(commandFindings(source), []);
});
