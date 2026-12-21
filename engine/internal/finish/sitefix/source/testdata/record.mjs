// Records what the JavaScript site-fix builders attach to the real findings of fixture projects, for sourcetest.Recorded.
// Each <folder>/projects/<name> is copied outside the checkout, checked with
// `loadwise check --all-findings --json` under the finisher capture hook, and every
// performance/site-fix.js#attachSiteFixes call it made is written to <folder>/recorded.json, with the copy's path
// replaced by <<ROOT>> (native separators) or <<ROOT/>> (forward slashes):
//   node record.mjs --dist <built loadwise dist folder> --hook <capture-hook.mjs> <folder>
import { spawnSync } from 'node:child_process';
import { cpSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import zlib from 'node:zlib';

function option(name) {
  const index = process.argv.indexOf(name);
  if (index === -1) throw new Error('usage: node record.mjs --dist <dist> --hook <capture-hook.mjs> <folder>');
  return path.resolve(process.argv[index + 1]);
}

const dist = option('--dist');
const hook = option('--hook');
const folder = path.resolve(process.argv.at(-1));
const scratch = mkdtempSync(path.join(os.tmpdir(), 'lw-record-'));
const recorded = [];
try {
  for (const project of readdirSync(path.join(folder, 'projects')).sort()) {
    const cwd = path.join(scratch, project);
    cpSync(path.join(folder, 'projects', project), cwd, { recursive: true });
    const captures = path.join(scratch, `${project}.calls`);
    const env = {
      ...process.env,
      LW_FINISH_CAPTURE_DIR: captures,
      NODE_OPTIONS: `--import=${pathToFileURL(hook).href}`,
      LOADWISE_NO_CACHE: '1',
      LOADWISE_AGENT: '0',
      NO_COLOR: '1',
    };
    delete env.CI;
    delete env.LOADWISE_ENGINE;
    const result = spawnSync(process.execPath, [path.join(dist, 'bin', 'loadwise.js'), 'check', '--all-findings', '--json'], {
      cwd,
      env,
      windowsHide: true,
      maxBuffer: 1024 ** 3,
    });
    const calls = [];
    for (const pid of readdirSync(captures).sort()) {
      for (const name of readdirSync(path.join(captures, pid)).sort()) {
        if (!name.endsWith('.json.gz')) continue;
        const call = JSON.parse(zlib.gunzipSync(readFileSync(path.join(captures, pid, name))));
        if (call.name === 'performance/site-fix.js#attachSiteFixes') calls.push(call);
      }
    }
    let findings = 0;
    for (const call of calls) {
      const [before] = call.args;
      if (!before.length) continue;
      findings += before.length;
      recorded.push({ project, stderr: call.stderr, findings: before, after: call.after[0] });
    }
    console.log(`${project}: exit ${result.status}, ${calls.length} attachSiteFixes calls, ${findings} findings`);
    if (result.status !== 0 && result.status !== 1) console.log(String(result.stderr).slice(0, 2000));
  }
} finally {
  rmSync(scratch, { recursive: true, force: true });
}
let text = JSON.stringify(recorded, null, 1);
for (const [root, placeholder] of [
  [scratch, '<<ROOT>>'],
  [scratch.replaceAll('\\', '/'), '<<ROOT/>>'],
]) {
  for (const project of new Set(recorded.map((call) => call.project))) {
    const projectRoot = root + (placeholder === '<<ROOT>>' ? path.sep : '/') + project;
    text = text.replaceAll(JSON.stringify(projectRoot).slice(1, -1), placeholder);
  }
}
writeFileSync(path.join(folder, 'recorded.json'), `${text}\n`);
