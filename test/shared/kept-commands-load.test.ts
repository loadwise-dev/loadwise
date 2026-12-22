// Runs commands that stay in TypeScript with the Go engine and checks what their processes really loaded: no module of
// the old scan engine and no compiler, so neither can come back through an import the static graph does not show.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { pathToFileURL } from 'node:url';
import { cliEntryPath, packageRoot } from '../../lib/shared/package-root.js';
import { resolveEngineBinary } from '../../lib/shared/system/engine-binary.js';
import { bannedPackages, isEngineModule } from './engine-folders.js';
import { tempProject } from './temp-project.js';

const hook = pathToFileURL(path.join(packageRoot, 'dist/test/shared/module-trace-hook.js')).href;
const binary = resolveEngineBinary({ packageRoot, environment: {}, cwd: packageRoot });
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

/** The modules under Loadwise and its dependencies that no kept command may load, out of the URLs a run traced. */
function forbiddenModules(urls: readonly string[]): string[] {
  const builtRoot = pathToFileURL(path.join(packageRoot, 'dist')).href + '/';
  return urls.filter((url) => {
    const packagePathStart = url.lastIndexOf('/node_modules/');
    if (packagePathStart !== -1) return bannedPackages.test(url.slice(packagePathStart + '/node_modules/'.length));
    return url.startsWith(builtRoot) && isEngineModule(url.slice(builtRoot.length).replace(/\.c?js$/, ''));
  });
}

for (const command of commands) {
  test(`loadwise ${command.join(' ')} loads neither the scan engine nor the compiler`, needsEngine, (context) => {
    const directory = tempProject(context, project);
    const traceFile = path.join(directory, 'modules.txt');
    const environment: NodeJS.ProcessEnv = {
      ...process.env,
      LOADWISE_MODULE_TRACE: traceFile,
      NODE_OPTIONS: `${process.env.NODE_OPTIONS ?? ''} --import ${hook}`,
      NODE_DISABLE_COMPILE_CACHE: '1',
    };
    delete environment.LOADWISE_ENGINE;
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
    assert.deepEqual(forbiddenModules(traced), [], result.stderr);
  });
}
