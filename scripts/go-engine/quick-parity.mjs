// A quick look at one checker on one project: runs the JS engine (cached) and the Go engine and compares, rule by
// rule, the ordered list of whole findings. The full harness is `npm run bench:go-parity`; this is the inner loop.
//
//   node scripts/go-engine/quick-parity.mjs <perf|rel|sec|a11y> <project folder> <rule id> [rule id ...]
//
// LOADWISE_ENGINE_BINARY selects the engine binary. The JS report is cached under .scratch/go-parity; delete the
// file to refresh it after the TypeScript rules change.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const [command, project, ...rules] = process.argv.slice(2);
if (!command || !project || !rules.length) {
  console.error('usage: quick-parity.mjs <perf|rel|sec|a11y> <project folder> <rule id> [rule id ...]');
  process.exit(2);
}
const root = path.resolve(import.meta.dirname, '..', '..');
const cli = path.join(root, 'dist', 'bin', 'loadwise.js');
const cacheFolder = path.join(root, '.scratch', 'go-parity');
const runTimeoutMs = 25 * 60 * 1000;
const maxDifferences = 5;

function scan(engine) {
  const run = spawnSync(
    process.execPath,
    [cli, command, '-p', project, '--json', '--all-findings', '--engine', engine],
    {
      encoding: 'utf8',
      maxBuffer: 2 ** 31 - 1,
      timeout: runTimeoutMs,
      env: { ...process.env, LOADWISE_NO_CACHE: '1' },
      windowsHide: true,
    },
  );
  if (!run.stdout)
    throw new Error(`${engine} run printed no report (exit ${run.status}): ${run.stderr.slice(0, 2000)}`);
  return run.stdout;
}

function jsReport() {
  const file = path.join(cacheFolder, `${path.basename(project)}-${command}-js.json`);
  if (!fs.existsSync(file)) {
    fs.mkdirSync(cacheFolder, { recursive: true });
    fs.writeFileSync(file, scan('js'));
  }
  return JSON.parse(fs.readFileSync(file, 'utf8'));
}

// JSON.stringify keeps key order, so equal text means equal payload in equal key order.
const payloads = (report, rule) =>
  report.findings.filter((finding) => finding.ruleId === rule).map((finding) => JSON.stringify(finding));

const js = jsReport();
const go = JSON.parse(scan('go'));
let failed = false;
for (const rule of rules) {
  const expected = payloads(js, rule);
  const actual = payloads(go, rule);
  const same = expected.length === actual.length && expected.every((text, index) => text === actual[index]);
  console.log(`${same ? 'PASS' : 'FAIL'} ${rule}: js ${expected.length}, go ${actual.length}`);
  if (same) continue;
  failed = true;
  let shown = 0;
  for (let index = 0; index < Math.max(expected.length, actual.length) && shown < maxDifferences; index++) {
    if (expected[index] === actual[index]) continue;
    shown++;
    console.log(`  #${index}\n    js: ${expected[index] ?? '(none)'}\n    go: ${actual[index] ?? '(none)'}`);
  }
}
process.exit(failed ? 1 : 0);
