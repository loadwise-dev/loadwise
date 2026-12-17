// The editor's watcher reports security's source findings, and `loadwise sec` beside it only the project files:
// together they must equal a full `loadwise sec` run, also after an edit that changes another file's taint finding.
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { cliEntryPath } from '../../../lib/shared/package-root.js';
import { tempProject } from '../../shared/temp-project.js';
import type { Finding } from '../../../lib/shared/types.js';
import { withReviewFirstOptIn } from '../../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

// An explicit heap limit keeps the CLI from re-spawning itself, so killing the child stops the whole watch.
const heapFlag = '--max-old-space-size=4096';
const reportTimeout = 60_000;
const editorEnv = { ...process.env, LOADWISE_AGENT: '0', LOADWISE_EDITOR_SCAN: '1' };

interface WatchReport {
  findings: Finding[];
  security?: { findings: Finding[] };
}

const helperCall = '  runTool(req.query.name as string);';
const files = {
  'tsconfig.json': JSON.stringify({
    compilerOptions: { target: 'ES2022', module: 'commonjs', strict: true, esModuleInterop: true, types: [] },
    files: ['app.ts', 'helper.ts'],
  }),
  // The sink sits in another file, so its finding depends on the caller in app.ts.
  'helper.ts': [
    "import { exec } from 'node:child_process';",
    'export function runTool(argument: string) {',
    '  exec(`tool ${argument}`);',
    '}',
  ].join('\n'),
  'app.ts': [
    "import express from 'express';",
    "import { exec } from 'node:child_process';",
    "import { runTool } from './helper';",
    '',
    "const API_KEY = 'sk_live_4eC39HqLyjWDarjtT1zdp7dc';",
    'const app = express();',
    '',
    "app.get('/direct', (req, res) => {",
    '  exec(`ls ${req.query.dir}`);',
    "  res.send('ok');",
    '});',
    "app.get('/helper', (req, res) => {",
    helperCall,
    '  res.send(API_KEY);',
    '});',
  ].join('\n'),
  Dockerfile: 'FROM node:22\nCMD ["node"]\n',
};

const keyOf = ({ id, ruleId, file, line, column, message, impactLevel }: Finding) =>
  [id, ruleId, file, line, column, message, impactLevel].join('|');
const keysOf = (findings: readonly Finding[]) => findings.map(keyOf).sort();

function securityRun(directory: string, sourcesWatched: boolean): Finding[] {
  const run = spawnSync(process.execPath, [heapFlag, cliEntryPath, 'sec', '-p', 'tsconfig.json', '--json'], {
    cwd: directory,
    encoding: 'utf8',
    windowsHide: true,
    env: { ...editorEnv, LOADWISE_EDITOR_WATCH_SECURITY: sourcesWatched ? '1' : '0' },
  });
  const report: { findings: Finding[] } = JSON.parse(run.stdout);
  return report.findings;
}

function startWatch(directory: string, security: boolean, editor = true) {
  const child = spawn(process.execPath, [heapFlag, cliEntryPath, 'perf', '--watch', '--json', '-p', 'tsconfig.json'], {
    cwd: directory,
    windowsHide: true,
    stdio: ['ignore', 'pipe', 'pipe'],
    env: {
      ...editorEnv,
      LOADWISE_EDITOR_SCAN: editor ? '1' : '0',
      LOADWISE_EDITOR_WATCH_EVENTS: '1',
      LOADWISE_EDITOR_WATCH_SECURITY: security ? '1' : '0',
    },
  });
  const reports: WatchReport[] = [];
  let pending = '';
  let notify = () => {};
  child.stdout.setEncoding('utf8').on('data', (text: string) => {
    pending += text;
    let newline: number;
    while ((newline = pending.indexOf('\n')) !== -1) {
      const line = pending.slice(0, newline).trim();
      pending = pending.slice(newline + 1);
      if (line) reports.push(JSON.parse(line));
      notify();
    }
  });
  child.stderr.resume();
  const closed = new Promise((resolve) => child.once('exit', resolve));
  return {
    /** Resolves with the report numbered `count`, counting from 1. */
    report(count: number): Promise<WatchReport> {
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error(`No watch report ${count}`)), reportTimeout);
        notify = () => {
          if (reports.length < count) return;
          clearTimeout(timer);
          resolve(reports[count - 1]);
        };
        notify();
      });
    },
    async stop() {
      child.kill();
      await closed;
    },
  };
}

test(
  'the editor watcher reports the source findings of a full sec run, and refreshes taint across files',
  { timeout: 180_000 },
  async (context) => {
    const directory = optedInProject(context, files);
    const watch = startWatch(directory, true);
    try {
      const first = await watch.report(1);
      assert.ok(first.security, 'the watch report has a security section');
      const watched = first.security.findings;
      const projectFiles = securityRun(directory, true);
      // Secrets, Dockerfiles and other project files stay with `loadwise sec`; taint findings come from the watcher.
      assert.ok(projectFiles.some(({ file }) => file === 'Dockerfile'));
      assert.ok(!projectFiles.some(({ ruleId }) => ruleId === 'command-injection'));
      assert.ok(watched.some(({ ruleId, file }) => ruleId === 'command-injection' && file === 'helper.ts'));
      assert.deepEqual(keysOf([...watched, ...projectFiles]), keysOf(securityRun(directory, false)));

      // Without the caller in app.ts, the sink in helper.ts receives no request data.
      fs.writeFileSync(path.join(directory, 'app.ts'), files['app.ts'].replace(helperCall, '  runTool("fixed");'));
      const edited = await watch.report(2);
      const refreshed = edited.security?.findings ?? [];
      assert.ok(!refreshed.some(({ file }) => file === 'helper.ts'));
      assert.deepEqual(keysOf([...refreshed, ...securityRun(directory, true)]), keysOf(securityRun(directory, false)));
    } finally {
      // The project folder can only be removed once the watcher has exited.
      await watch.stop();
    }
  },
);

test('the watcher leaves security out unless the editor asks for it', async (context) => {
  const directory = optedInProject(context, files);
  const watch = startWatch(directory, false);
  try {
    const report = await watch.report(1);
    assert.equal(report.security, undefined);
  } finally {
    await watch.stop();
  }
});

test('a terminal perf watch reports performance findings only, while the editor watch keeps every checker', async (context) => {
  const directory = optedInProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, files: ['a.ts'] }),
    'a.ts': 'export function pick() {\n  try {\n    return 1;\n  } finally {\n    return 2;\n  }\n}\n',
  });
  const reportedRules = async (editor: boolean) => {
    const watch = startWatch(directory, false, editor);
    try {
      return (await watch.report(1)).findings.map(({ ruleId }) => ruleId);
    } finally {
      await watch.stop();
    }
  };
  assert.deepEqual(await reportedRules(false), []);
  assert.ok((await reportedRules(true)).includes('return-in-finally'));
});
