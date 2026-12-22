// Runs the commands that stay in TypeScript and checks what their processes really loaded: TypeScript is not installed
// with the package, so none may load it through a require the import graph does not show.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { cliEntryPath, packageRoot } from '../../lib/shared/package-root.js';
import { resolveEngineBinary } from '../../lib/shared/system/engine-binary.js';
import { tempProject } from './temp-project.js';

const hook = pathToFileURL(path.join(packageRoot, 'dist/test/shared/module-trace-hook.js')).href;
const binary = resolveEngineBinary({ packageRoot, environment: process.env, cwd: process.cwd() }, false);
const needsEngine = { skip: !binary && 'the Go engine binary is not built' };
const project = {
  'tsconfig.json': '{ "compilerOptions": { "strict": true }, "include": ["src"] }\n',
  'src/a.ts': 'export function parse(text: string) {\n  try {\n    return JSON.parse(text);\n  } catch {}\n}\n',
  'script.py': 'import requests\nrequests.get("https://example.com")\n',
};

const commands = [
  ['agent', 'pending'],
  ['perf', 'db', '--help'],
  ['perf', 'traces', '--help'],
  ['perf', 'plan', '--help'],
  ['perf', 'polyglot', 'script.py'],
  ['rel', 'polyglot', '--help'],
  ['sec', 'polyglot', 'script.py'],
  ['sec', 'deps', '--help'],
  ['maint', 'agent', '--help'],
  ['completion', 'bash'],
  ['fix', '--help'],
  ['fix'],
  ['maint', '--fix', '--yes'],
  ['baseline', 'prune', '--dry-run'],
  ['perf', '--watch', '-p', 'missing'],
  ['check', '--watch', '--review'],
];

for (const command of commands) {
  test(`loadwise ${command.join(' ')} does not load TypeScript`, needsEngine, (context) => {
    const directory = tempProject(context, project);
    const traceFile = path.join(directory, 'modules.txt');
    const environment: NodeJS.ProcessEnv = {
      ...process.env,
      LOADWISE_MODULE_TRACE: traceFile,
      NODE_OPTIONS: `${process.env.NODE_OPTIONS ?? ''} --import ${hook}`,
      NODE_DISABLE_COMPILE_CACHE: '1',
    };
    const result = spawnSync(process.execPath, [cliEntryPath, ...command], {
      cwd: directory,
      env: environment,
      encoding: 'utf8',
      windowsHide: true,
    });
    const traced = fs.readFileSync(traceFile, 'utf8').split('\n').filter(Boolean);
    assert.ok(
      traced.some((url) => url.endsWith('/dist/bin/loadwise.js')),
      result.stderr,
    );
    assert.deepEqual(
      traced.filter((url) => url.includes('/node_modules/typescript/')),
      [],
      result.stderr,
    );
  });
}
