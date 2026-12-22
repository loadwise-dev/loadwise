// Records what the TypeScript engine reports for every analyzer call its tests make, as the frozen cases the Go test
// engine/internal/engine/replay_test.go replays. Run from anywhere after `npm run build`:
//
//   node scripts/go-engine/record-cases/record.mjs
//
// Lives only until the TypeScript engine is deleted. The expected side is always the TypeScript result.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { writeCases } from './write.mjs';

const here = path.dirname(fileURLToPath(import.meta.url));
const project = path.resolve(here, '../../..');
const dist = path.join(project, 'dist');
const workers = 6;
const workerTimeout = 10 * 60 * 1000;
// Each worker may write only below this folder, so the tests run on a real disk as they normally do.
const temporary = fs.mkdtempSync(path.join(fs.realpathSync.native(os.tmpdir()), 'lw-record-'));
const nodeArguments = [
  '--permission',
  '--allow-fs-read=*',
  '--allow-worker',
  '--allow-child-process',
  `--allow-fs-write=${path.join(temporary, '*')}`,
];
const environment = {
  ...process.env,
  PERF_CHECK_TEST_NATIVE: '0',
  LOADWISE_ENGINE: 'js',
  LOADWISE_GO_CHECK: '0',
  NODE_OPTIONS: '',
  NODE_DISABLE_COMPILE_CACHE: '1',
};

const testFiles = fs
  .readdirSync(path.join(dist, 'test'), { recursive: true })
  .map((name) => 'test/' + name.replaceAll('\\', '/'))
  .filter((name) => name.endsWith('.test.js') && (!process.argv[2] || name.includes(process.argv[2])))
  .sort();

const jobs = testFiles.flatMap((file) => {
  const usesMaintainability = fs.readFileSync(path.join(dist, file), 'utf8').includes('lib/maintainability/');
  return [
    { file, worker: 'capture.mjs', prefix: '@@golden ' },
    ...(usesMaintainability ? [{ file, worker: 'maint-worker.mjs', prefix: '@@maint ' }] : []),
  ];
});

async function run(job) {
  const tempRoot = fs.mkdtempSync(path.join(temporary, 'w-'));
  const child = spawn(process.execPath, [...nodeArguments, path.join(here, job.worker)], {
    cwd: project,
    env: environment,
    windowsHide: true,
    timeout: workerTimeout,
  });
  const exit = new Promise((resolve, reject) => {
    child.on('error', reject);
    child.on('close', (code, signal) => resolve(signal ?? code));
  });
  child.stderr.resume();
  child.stdin.on('error', () => {});
  child.stdin.end(JSON.stringify({ file: job.file, tempRoot }));
  const results = [];
  for await (const line of createInterface({ input: child.stdout, crlfDelay: Infinity }))
    if (line.startsWith(job.prefix)) results.push(JSON.parse(line.slice(job.prefix.length)));
  const status = await exit;
  fs.rmSync(tempRoot, { recursive: true, force: true, maxRetries: 3 });
  if (status !== 0) console.error(`${job.worker} ${job.file}: exit ${status}`);
  for (const result of results)
    if (result.loadError) console.error(`${job.worker} ${job.file}: load error ${result.loadError} ${result.detail}`);
  return results.filter((result) => !result.loadError).map((result) => ({ ...result, worker: job.worker }));
}

const results = Array.from({ length: jobs.length });
let next = 0;
let done = 0;
async function drain() {
  while (next < jobs.length) {
    const index = next++;
    results[index] = await run(jobs[index]);
    if (++done % 100 === 0) console.log(`${done}/${jobs.length}`);
  }
}
await Promise.all(Array.from({ length: workers }, drain));
fs.rmSync(temporary, { recursive: true, force: true, maxRetries: 3 });
await writeCases(project, results.flat());
