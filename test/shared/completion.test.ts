import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';

const bin = packagePath('dist/bin/loadwise.js');

interface Generated {
  status: number | null;
  stdout: string;
  stderr: string;
}

// Generating a script reads every command's help, so each shell is generated once per file and shared by every test
// that needs it.
function generate(shell: string, directory: string): Promise<Generated> {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [bin, 'completion', shell], {
      cwd: directory,
      env: { ...process.env, LOADWISE_AGENT: '1' },
      windowsHide: true,
    });
    let stdout = '';
    let stderr = '';
    child.stdout.setEncoding('utf8').on('data', (chunk: string) => (stdout += chunk));
    child.stderr.setEncoding('utf8').on('data', (chunk: string) => (stderr += chunk));
    child.on('error', reject);
    child.on('close', (status) => resolve({ status, stdout, stderr }));
  });
}

const generatedScripts = new Map<string, Promise<Generated>>();
function generateOnce(shell: string, directory: string): Promise<Generated> {
  const cached = generatedScripts.get(shell) ?? generate(shell, directory);
  generatedScripts.set(shell, cached);
  return cached;
}

test('shell completion emits scripts for supported shells and rejects unknown shell names', async (context) => {
  const directory = tempDirectory(context, 'loadwise-shell-output-');
  const registrations = [
    ['bash', /complete -.*loadwise/],
    ['powershell', /Register-ArgumentCompleter/],
  ] as const;
  const outputs = await Promise.all(registrations.map(([shell]) => generateOnce(shell, directory)));
  for (const [index, [, registration]] of registrations.entries()) {
    const output = outputs[index];
    assert.equal(output.status, 0, output.stderr);
    assert.equal(output.stderr, '');
    assert.match(output.stdout, registration);
    const fixLine = output.stdout
      .split(/\r?\n/)
      .find((line) => (index === 0 ? line.includes("'fix') options=") : line.startsWith('{"commands":')));
    assert.ok(fixLine, 'missing fix completion scope');
    const options: string[] =
      index === 0 ? fixLine.split("options='")[1].split("'")[0].split(' ') : JSON.parse(fixLine).scopes.fix.options;
    for (const flag of [
      '--apply',
      '--all',
      '--yes',
      '--id',
      '--interactive',
      '--dry-run',
      '--only',
      '--config',
      '--workspace',
      '--staged',
      '--uncommitted',
      '--changed-since',
    ]) {
      assert.ok(options.includes(flag), `missing ${flag} in ${registrations[index][0]} fix completions`);
    }
    assert.match(output.stdout, /reliability/);
  }
  assert.deepEqual(fs.readdirSync(directory), []);
  const invalid = await generate('unknown', directory);
  assert.equal(invalid.status, 2);
  assert.match(invalid.stderr, /completion.*bash.*powershell/i);
});

test('completion reads every help text in process, including wrapped usage lines', (context) => {
  const directory = tempDirectory(context, 'loadwise-shell-in-process-');
  // Every child-process entry point throws, so a help text read through a child CLI would fail the run.
  const preload = path.join(directory, 'no-child-process.mjs');
  fs.writeFileSync(
    preload,
    [
      "import childProcess from 'node:child_process';",
      "import { syncBuiltinESMExports } from 'node:module';",
      "for (const name of ['spawn', 'spawnSync', 'exec', 'execSync', 'execFile', 'execFileSync', 'fork']) {",
      '  childProcess[name] = () => { throw new Error(`completion started a child process with ${name}`); };',
      '}',
      'syncBuiltinESMExports();',
    ].join('\n'),
  );
  const result = spawnSync(process.execPath, ['--import', pathToFileURL(preload).href, bin, 'completion', 'bash'], {
    cwd: directory,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, '');
  const scope = (name: string) => result.stdout.split('\n').find((line) => line.trimStart().startsWith(`'${name}')`));
  const agentInit = scope('agent init');
  const agentInitOptions = agentInit?.split("options='")[1].split("'")[0].split(' ') ?? [];
  for (const flag of [
    '--edit-hooks',
    '--no-edit-hooks',
    '--mcp',
    '--no-mcp',
    '--tools',
    '--global',
    '--write-config',
  ]) {
    assert.ok(agentInitOptions.includes(flag), `missing ${flag} in ${agentInit}`);
  }
  const secDeps = scope('sec deps');
  assert.match(secDeps ?? '', /paths='--baseline --write-baseline';/);
  assert.match(secDeps ?? '', /operands='directory';/);
  const baseline = scope('baseline');
  assert.match(baseline ?? '', /children='prune';/);
  const baselinePrune = scope('baseline prune');
  assert.match(baselinePrune ?? '', /checker_options='--only --skip';/);
  const baselinePruneOptions = baselinePrune?.split("options='")[1].split("'")[0].split(' ') ?? [];
  for (const flag of ['--baseline', '--dry-run', '--only', '--skip', '--config', '--online']) {
    assert.ok(baselinePruneOptions.includes(flag), `missing ${flag} in ${baselinePrune}`);
  }
  const agentTriage = scope('agent triage');
  assert.match(agentTriage ?? '', /checker_options='--only';/);
  assert.match(scope('agent verify') ?? '', /operands='file'; checker_options='--checker';/);
  assert.match(scope('agent prompt') ?? '', /checker_options='--checkers';/);
  assert.match(scope('explain') ?? '', /checker_options='--checker';/);
  const agentVerdicts = scope('agent verdicts');
  assert.match(agentVerdicts ?? '', /children='list revoke stats';/);
  const agentVerdictsOptions = agentVerdicts?.split("options='")[1].split("'")[0].split(' ') ?? [];
  for (const flag of ['--rule', '--json']) {
    assert.ok(agentVerdictsOptions.includes(flag), `missing ${flag} in ${agentVerdicts}`);
  }
  const perfOptions = scope('perf')?.split("options='")[1].split("'")[0].split(' ') ?? [];
  for (const checker of ['perf', 'rel', 'a11y']) {
    assert.match(scope(checker) ?? '', /--watch\b/, `missing --watch in ${checker} completion`);
  }
  assert.doesNotMatch(scope('maint') ?? '', /--watch\b/);
  assert.match(scope('perf plan') ?? '', /--json\b/);
  assert.match(scope('perf traces') ?? '', /--threshold\b/);
  assert.ok(!perfOptions.includes('--schema-snapshot'), 'prose flag --schema-snapshot leaked into perf completion');
  assert.ok(
    !perfOptions.includes('--include-contextual'),
    'prose alias --include-contextual leaked into perf completion',
  );
  const secOptions = scope('sec')?.split("options='")[1].split("'")[0].split(' ') ?? [];
  assert.ok(
    !secOptions.includes('--include-contextual'),
    'prose alias --include-contextual leaked into sec completion',
  );
  for (const command of ['perf db', 'rel migrations', 'maint agent', 'editor setup'])
    assert.ok(scope(command), command);
});

test('Bash completion offers commands, scope options, checker names, and project paths', async (context) => {
  const gitForWindows = 'C:/Program Files/Git/bin/bash.exe';
  const configured = process.env.LOADWISE_TEST_BASH;
  const bash = configured || (process.platform === 'win32' && fs.existsSync(gitForWindows) ? gitForWindows : 'bash');
  const probeVersion = spawnSync(bash, ['--version'], { windowsHide: true, encoding: 'utf8' });
  if (!configured && probeVersion.status !== 0) return context.skip('Bash is unavailable');
  assert.ifError(probeVersion.error);
  assert.equal(probeVersion.status, 0, `LOADWISE_TEST_BASH failed with status ${probeVersion.status}.`);

  const directory = tempDirectory(context, 'loadwise-shell-bash-');
  const completion = await generateOnce('bash', directory);
  assert.equal(completion.status, 0, completion.stderr);
  const script = path.join(directory, 'completion.bash');
  fs.writeFileSync(script, completion.stdout);
  fs.mkdirSync(path.join(directory, 'project setup'));
  fs.writeFileSync(path.join(directory, 'custom-config.json'), '{}');
  fs.writeFileSync(path.join(directory, 'first.ts'), '');
  fs.writeFileSync(path.join(directory, '--baseline-example.ts'), '');
  const probe = [
    'source "$1"',
    'check_completion() {',
    '  COMP_WORDS=(loadwise "$@")',
    '  COMP_CWORD=$(($#))',
    '  _loadwise_complete',
    '  printf \'%s\\n\' "${COMPREPLY[@]}"',
    '}',
    'check_completion fi',
    'check_completion check --cha',
    'check_completion fix --only re',
    'check_completion check --only=re',
    'check_completion check --only=',
    'check_completion check --skip=perf,re',
    'check_completion agent prompt --checkers=perf,re',
    'check_completion agent verify --checker=acc',
    'check_completion agent verify --checker=perf,re',
    'check_completion explain --list --checker=maint',
    'check_completion check --config=custom',
    'check_completion check --only = per',
    'check_completion agent pe',
    'check_completion check --config custom',
    'check_completion check ./pro',
    'check_completion perf -- first.ts --base',
  ].join('\n');
  const result = spawnSync(bash, ['--noprofile', '--norc', '-c', probe, 'test', script.replaceAll('\\', '/')], {
    cwd: directory,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /^fix\r?$/m);
  assert.match(result.stdout, /^--changed-since\r?$/m);
  assert.match(result.stdout, /^reliability\r?$/m);
  assert.match(result.stdout, /^--only=reliability\r?$/m);
  assert.match(result.stdout, /^--only=maintainability\r?$/m);
  assert.match(result.stdout, /^--skip=perf,reliability\r?$/m);
  assert.match(result.stdout, /^--checkers=perf,reliability\r?$/m);
  assert.match(result.stdout, /^--checker=accessibility\r?$/m);
  assert.match(result.stdout, /^--checker=maintainability\r?$/m);
  assert.doesNotMatch(result.stdout, /^--checker=perf,/m);
  assert.match(result.stdout, /^--config=custom-config\.json\r?$/m);
  assert.match(result.stdout, /^performance\r?$/m);
  assert.match(result.stdout, /^pending\r?$/m);
  assert.match(result.stdout, /custom-config\.json/);
  assert.match(result.stdout, /project setup/);
  assert.match(result.stdout, /--baseline-example\.ts/);
  assert.doesNotMatch(result.stdout, /^--baseline\r?$/m);
});

test('PowerShell native completion uses the same command and project scope', async (context) => {
  if (spawnSync('pwsh', ['-NoProfile', '-Command', 'exit 0'], { windowsHide: true }).status !== 0)
    return context.skip('PowerShell is unavailable');
  const directory = tempDirectory(context, 'loadwise-shell-pwsh-');
  const completion = await generateOnce('powershell', directory);
  assert.equal(completion.status, 0, completion.stderr);
  fs.writeFileSync(path.join(directory, 'completion.ps1'), completion.stdout);
  fs.mkdirSync(path.join(directory, 'project setup'));
  fs.writeFileSync(path.join(directory, 'custom-config.json'), '{}');
  fs.writeFileSync(path.join(directory, 'first.ts'), '');
  fs.writeFileSync(path.join(directory, '--baseline-example.ts'), '');
  const probe = path.join(directory, 'probe.ps1');
  fs.writeFileSync(
    probe,
    [
      "$ErrorActionPreference = 'Stop'",
      '. (Join-Path $PSScriptRoot completion.ps1)',
      'foreach ($line in @(',
      "  'loadwise fi', 'loadwise check --cha', 'loadwise fix --only re', 'loadwise agent pe',",
      "  'loadwise check --config custom', 'loadwise check --config=custom', 'loadwise check --config=',",
      "  'loadwise check ./pro', 'loadwise check --only=re', 'loadwise check --skip=perf,re',",
      "  'loadwise agent verify --checker=acc', 'loadwise agent verify --checker=perf,re',",
      "  'loadwise agent prompt --checkers=perf,re', 'loadwise perf -- first.ts --base'",
      ')) {',
      '  $completion = TabExpansion2 $line $line.Length',
      '  foreach ($match in $completion.CompletionMatches) {',
      `    if ($line.Contains('=')) { $line.Remove($completion.ReplacementIndex, $completion.ReplacementLength).Insert($completion.ReplacementIndex, $match.CompletionText) }`,
      '    else { $match.CompletionText }',
      '  }',
      '}',
    ].join('\n'),
  );
  const result = spawnSync('pwsh', ['-NoProfile', '-NonInteractive', '-File', probe], {
    cwd: directory,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /^fix\r?$/m);
  assert.match(result.stdout, /^--changed-since\r?$/m);
  assert.match(result.stdout, /^reliability\r?$/m);
  assert.match(result.stdout, /^pending\r?$/m);
  assert.match(result.stdout, /custom-config\.json/);
  assert.match(result.stdout, /project setup/);
  assert.match(result.stdout, /^loadwise check --only=reliability\r?$/m);
  assert.match(result.stdout, /^loadwise check --skip=perf,reliability\r?$/m);
  assert.match(result.stdout, /^loadwise agent prompt --checkers=perf,reliability\r?$/m);
  assert.match(result.stdout, /^loadwise agent verify --checker=accessibility\r?$/m);
  assert.doesNotMatch(result.stdout, /^loadwise agent verify --checker=perf,reliability\r?$/m);
  assert.match(result.stdout, /^loadwise check --config=(?:\.[\\/])?custom-config\.json\r?$/m);
  assert.match(result.stdout, /^loadwise check --config=(?:\.[\\/])?first\.ts\r?$/m);
  assert.match(result.stdout, /--baseline-example\.ts/);
  assert.doesNotMatch(result.stdout, /^--baseline\r?$/m);
});
