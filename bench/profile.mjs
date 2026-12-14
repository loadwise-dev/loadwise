// Run the real checker processes on an isolated fixture. Production scanner code is unchanged.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';

const cli = fileURLToPath(new URL('../dist/bin/loadwise.js', import.meta.url));
const preload = new URL('./profile-rss.mjs', import.meta.url);
const { values } = parseArgs({ options: { files: { type: 'string', default: '12' } } });
const moduleCount = Number(values.files);
assert.ok(Number.isSafeInteger(moduleCount) && moduleCount > 0, '--files must be a positive integer');
const mib = (bytes) => Number((bytes / 1048576).toFixed(1));
const commands = ['performance', 'reliability', 'maintainability', 'security', 'accessibility'];

function fixture(project) {
  fs.mkdirSync(project);
  const write = (file, text) => fs.writeFileSync(path.join(project, file), text);
  write('package.json', JSON.stringify({ name: 'profile-fixture', private: true }));
  write(
    'tsconfig.json',
    JSON.stringify({ compilerOptions: { target: 'ES2022', strict: true, jsx: 'preserve', types: [] } }),
  );
  write('avatar.tsx', 'export const Avatar = () => <img src="/avatar.png" />;\n');
  for (let i = 0; i < moduleCount; i++) {
    write(
      'service-' + i + '.ts',
      [
        'declare function send(value: string): Promise<void>;',
        'export async function publish' + i + '(input: string, rows: number[]) {',
        '  const data = JSON.parse(input) as {name: string};',
        '  try { await send(data.name); } catch {}',
        '  send(input);',
        '  return rows.sort();',
        '}',
      ].join('\n'),
    );
  }
}

// Attribute each sample once to the outermost reliability check in its stack, including callees.
// A check can implement several diagnostic IDs. There is no per-ID split for shared work.
function summarizeProfiles(directory) {
  const stats = new Map();
  const names = fs.readdirSync(directory);
  const read = (file) => JSON.parse(fs.readFileSync(path.join(directory, file), 'utf8'));
  function owner(node, inherited) {
    if (inherited) return inherited;
    const { url, functionName } = node.callFrame;
    if (!url?.replaceAll('\\', '/').includes('/lib/reliability/') || !functionName?.startsWith('check')) return;
    if (!stats.has(functionName)) stats.set(functionName, { check: functionName, cpuUs: 0, retainedBytes: 0 });
    return stats.get(functionName);
  }
  const cpu = names.filter((name) => name.endsWith('.cpuprofile'));
  const heaps = names.filter((name) => name.endsWith('.heapprofile'));
  assert.ok(cpu.length && heaps.length, 'Expected V8 CPU and heap profiles');
  for (const file of cpu) {
    const { nodes, samples = [], timeDeltas } = read(file);
    const byId = new Map(nodes.map((node) => [node.id, node]));
    const owners = new Map();
    function visit(id, parent) {
      const node = byId.get(id);
      const check = owner(node, parent);
      owners.set(id, check);
      for (const child of node.children ?? []) visit(child, check);
    }
    visit(nodes[0].id);
    for (const [index, id] of samples.entries()) {
      const check = owners.get(id);
      if (check) check.cpuUs += timeDeltas?.[index] ?? 0;
    }
  }
  for (const file of heaps) {
    function visit(node, parent) {
      const check = owner(node, parent);
      if (check) check.retainedBytes += node.selfSize;
      for (const child of node.children ?? []) visit(child, check);
    }
    visit(read(file).head);
  }
  const processes = names.filter((name) => name.endsWith('.rss.json')).map(read);
  assert.ok(processes.length && processes.every((p) => p.maxKiB > 0), 'Missing Node RSS measurements');
  // Combine observations from the same 25ms window. Never add per-process lifetime peaks.
  const windows = new Map();
  for (const { samples } of processes) {
    const last = new Map(samples.map(([time, rss]) => [Math.floor(time / 25), rss]));
    for (const [time, rss] of last) windows.set(time, (windows.get(time) ?? 0) + rss);
  }
  return {
    sampledTreeMiB: mib(Math.max(...windows.values())),
    processes: processes.map(({ pid, command, maxKiB, samples }) => ({
      pid,
      command,
      peakMiB: mib(maxKiB * 1024),
      samples: samples.length,
    })),
    reliability: [...stats.values()].sort((a, b) => b.cpuUs - a.cpuUs),
  };
}

function scan(root, project, phase) {
  const directory = path.join(root, phase);
  fs.mkdirSync(directory);
  const destination = directory.replaceAll('\\', '/');
  const options = [
    process.env.NODE_OPTIONS,
    '--import=' + preload.href,
    '--cpu-prof',
    '--cpu-prof-interval=250',
    '--cpu-prof-dir="' + destination + '"',
    '--heap-prof',
    '--heap-prof-interval=16384',
    '--heap-prof-dir="' + destination + '"',
  ].filter(Boolean);
  const start = performance.now();
  const result = spawnSync(process.execPath, [cli, 'check', '--json'], {
    cwd: project,
    encoding: 'utf8',
    windowsHide: true,
    maxBuffer: 64 * 1024 * 1024,
    timeout: 180000,
    env: {
      ...process.env,
      LOADWISE_AGENT: '0',
      LOADWISE_CRASH_REPORTS: '0',
      LOADWISE_SCAN_CACHE_ROOT: path.join(root, 'cache'),
      LOADWISE_NO_CACHE: '0',
      NODE_OPTIONS: options.join(' '),
      BENCH_RSS_DIRECTORY: directory,
    },
  });
  const elapsedMs = Math.round(performance.now() - start);
  if (result.error) throw result.error;
  assert.equal(result.status, 1, result.stderr);
  const report = JSON.parse(result.stdout);
  const signature = commands.map((name) => {
    const section = report[name];
    assert.equal(section?.scannedFiles, moduleCount + 1, name + ' did not cover the fixture');
    const skipped = Array.isArray(section.skippedFiles) ? section.skippedFiles.length : section.skippedFiles;
    assert.ok(!skipped && !report._coverage?.[name], name + ' has incomplete coverage');
    const sites = section.findings
      .map(({ file, line, column, ruleId }) => JSON.stringify([file, line, column, ruleId]))
      .sort();
    return { name, scannedFiles: section.scannedFiles, sites };
  });
  assert.ok(report.reliability.findings.length && report.accessibility.findings.length, 'Missing fixture diagnostics');
  return {
    phase,
    elapsedMs,
    notes: result.stderr.trim(),
    signature: createHash('sha256').update(JSON.stringify(signature)).digest('hex'),
    coverage: signature.map(({ name, scannedFiles, sites }) => ({ name, scannedFiles, findings: sites.length })),
    ...summarizeProfiles(directory),
  };
}

const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-profile-'));
try {
  const project = path.join(root, 'project');
  fixture(project);
  const cold = scan(root, project, 'cold');
  fs.appendFileSync(path.join(project, 'service-0.ts'), '\n// Edited without changing the findings.\n');
  const edited = scan(root, project, 'edited');
  assert.equal(edited.signature, cold.signature, 'An edit changed the diagnostic or coverage signature');
  console.log(
    JSON.stringify(
      {
        node: process.version,
        platform: process.platform,
        arch: process.arch,
        moduleCount,
        workerLimit: process.env.LOADWISE_MAINT_WORKERS ?? 'auto',
        cold,
        edited,
      },
      null,
      2,
    ),
  );
} finally {
  fs.rmSync(root, { recursive: true, force: true });
}
