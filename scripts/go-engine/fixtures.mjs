// Replays the JavaScript engine's recorded rule tests ("goldens") through the Go engine and compares the findings.
//
//   node scripts/go-engine/fixtures.mjs [--unit <id>]... [--rule <id>]... [--limit <n>] [--show <n>] [--json <file>]
//                                      [--goldens <folder>]
//
// Selects the goldens that involve a rule the engine reports as ported (`loadwise-engine hello`), restricted by
// --unit (porting unit) and --rule, at most --limit per rule. They go to one `loadwise-engine fixture` process, which
// answers one line each. A golden passes when the Go findings of the ported rules equal the golden's findings of those
// rules as JSON text, finding by finding in order, key order included. The table has one row per rule; --show (default
// 5) lists that many differences per rule, with the engine's note when its replay departs from the recorded test. A
// golden the Go runner cannot reproduce is "unsupported" with a reason and never counts as a pass. Exit code 1 when any golden fails or the engine errors, else 0.
//
// LOADWISE_ENGINE_BINARY selects the binary, else engine/bin/loadwise-engine[.exe].
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import readline from 'node:readline';
import { binaryPath } from './common.mjs';

const defaultGoldens = path.join(
  process.env.USERPROFILE ?? process.env.HOME ?? '',
  'Desktop',
  'AI Output',
  'loadwise-speed-experiments',
  'go-port-research',
  'fixture-export',
);
const defaultShown = 5;
const exampleWidth = 140;

function parseArguments(argv) {
  const options = { units: [], rules: [], show: defaultShown };
  const valueOf = (index, name) => {
    if (index + 1 >= argv.length) throw new Error(`${name} needs a value`);
    return argv[index + 1];
  };
  for (let index = 0; index < argv.length; index++) {
    const name = argv[index];
    if (name === '--unit') options.units.push(valueOf(index++, name));
    else if (name === '--rule') options.rules.push(valueOf(index++, name));
    else if (name === '--limit') options.limit = Number(valueOf(index++, name));
    else if (name === '--show') options.show = Number(valueOf(index++, name));
    else if (name === '--json') options.json = valueOf(index++, name);
    else if (name === '--goldens') options.goldens = valueOf(index++, name);
    else throw new Error(`Unknown option ${name}`);
  }
  if ([options.limit, options.show].some((count) => count !== undefined && !(count >= 0)))
    throw new Error('--limit and --show need a number');
  return options;
}

function engineBinary() {
  const binary = process.env.LOADWISE_ENGINE_BINARY ?? binaryPath();
  if (!fs.existsSync(binary)) throw new Error(`The engine binary ${binary} does not exist. Build it first.`);
  return binary;
}

function hello(binary) {
  const run = spawnSync(binary, ['hello'], { encoding: 'utf8' });
  if (run.status !== 0) throw new Error(`loadwise-engine hello failed: ${run.stderr || run.error}`);
  return JSON.parse(run.stdout);
}

function selectedRules(ported, options) {
  const wanted = new Set(options.rules);
  for (const unit of options.units) {
    // hello leaves `units` out when no entry is registered, and lists only units that register one.
    if (!ported.units?.[unit])
      throw new Error(
        `The engine has no entry of unit ${unit} (a helper unit registers none and has no goldens of its own). Units with entries: ${Object.keys(ported.units ?? {})}`,
      );
    for (const ruleId of ported.units[unit]) wanted.add(ruleId);
  }
  const rules = options.rules.length || options.units.length ? [...wanted] : ported.rules;
  const unknown = rules.filter((ruleId) => !ported.rules.includes(ruleId));
  if (unknown.length) throw new Error(`Not ported rules: ${unknown.join(', ')}`);
  return rules.sort();
}

/** Golden files per selected rule, from the index, which lists every rule a golden involves. */
function selectGoldens(root, rules, limit) {
  const index = JSON.parse(fs.readFileSync(path.join(root, 'index.json'), 'utf8'));
  const byRule = new Map(rules.map((ruleId) => [ruleId, []]));
  for (const { file, ruleIds } of index.files) for (const ruleId of ruleIds) byRule.get(ruleId)?.push(file);
  const files = new Map();
  for (const [ruleId, list] of byRule) {
    for (const file of list.slice(0, limit ?? list.length)) {
      if (!files.has(file)) files.set(file, new Set());
      files.get(file).add(ruleId);
    }
  }
  return files;
}

/**
 * What the Go runner needs of a golden: no library lists, and of each expected finding only what decides support and
 * the pillar Node's rule registry files its rule under.
 */
function runnerInput(golden) {
  const { config } = golden;
  return {
    // The analyzer that ran: the performance analyzer also reports rules filed under reliability.
    checker: golden.analyzerChecker ?? golden.checker,
    entry: golden.entry,
    compiler: golden.compiler,
    policy: golden.policy,
    config: {
      comments: config.comments,
      programs: config.programs?.map(({ compiler, rootNames, targets, analyzers }) => ({
        compiler,
        rootNames,
        targets,
        analyzers,
      })),
    },
    root: golden.root,
    rootNames: golden.rootNames,
    target: golden.target,
    reportedAs: golden.reportedAs,
    files: golden.files,
    virtualFiles: golden.virtualFiles,
    scriptKind: golden.scriptKind,
    expected: golden.expected.map(({ ruleId, file, pillar, ...rest }) => ({
      ruleId,
      file,
      pillar,
      ...('fix' in rest && { fix: true }),
    })),
  };
}

function replayAll(binary, lines) {
  return new Promise((resolve, reject) => {
    const child = spawn(binary, ['fixture'], { stdio: ['pipe', 'pipe', 'inherit'] });
    const replies = new Map();
    readline.createInterface({ input: child.stdout }).on('line', (line) => {
      const reply = JSON.parse(line);
      replies.set(reply.path, reply);
    });
    child.on('error', reject);
    child.on('close', (code) => (code === 0 ? resolve(replies) : reject(new Error(`fixture process exited ${code}`))));
    child.stdin.on('error', () => {});
    let next = 0;
    const pump = () => {
      while (next < lines.length) {
        if (!child.stdin.write(lines[next++] + '\n')) return void child.stdin.once('drain', pump);
      }
      child.stdin.end();
    };
    pump();
  });
}

const short = (value) => {
  const text = typeof value === 'string' ? value : JSON.stringify(value);
  return text === undefined ? 'undefined' : text.length > exampleWidth ? `${text.slice(0, exampleWidth)}...` : text;
};

function describe(finding) {
  return `${finding.ruleId}@${finding.line}:${finding.column}`;
}

/** The first difference of two findings: a class for grouping and a readable detail. */
function firstDifference(expected, actual) {
  const expectedKeys = Object.keys(expected);
  const actualKeys = Object.keys(actual);
  for (const key of new Set([...expectedKeys, ...actualKeys])) {
    if (!(key in actual))
      return { kind: `missing key ${key}`, detail: `key ${key} missing, expected ${short(expected[key])}` };
    if (!(key in expected)) return { kind: `extra key ${key}`, detail: `key ${key} extra: ${short(actual[key])}` };
  }
  for (const key of expectedKeys) {
    if (JSON.stringify(expected[key]) !== JSON.stringify(actual[key]))
      return { kind: `value of ${key}`, detail: `${key}: expected ${short(expected[key])} got ${short(actual[key])}` };
  }
  return { kind: 'key order', detail: `key order: expected [${expectedKeys}] got [${actualKeys}]` };
}

function compare(expected, actual) {
  const count = Math.max(expected.length, actual.length);
  for (let index = 0; index < count; index++) {
    if (index >= actual.length)
      return {
        kind: 'missing finding',
        detail: `finding ${index + 1}/${expected.length} missing: ${describe(expected[index])}`,
      };
    if (index >= expected.length)
      return {
        kind: 'extra finding',
        detail: `finding ${index + 1} extra: ${describe(actual[index])} ${short(actual[index].message)}`,
      };
    if (JSON.stringify(expected[index]) !== JSON.stringify(actual[index])) {
      const { kind, detail } = firstDifference(expected[index], actual[index]);
      return { kind, detail: `finding ${index + 1} (${describe(expected[index])}): ${detail}` };
    }
  }
  return undefined;
}

function judge(golden, reply, portedRules) {
  if (!reply) return { status: 'fail', kind: 'no reply', detail: 'the engine did not answer' };
  if (reply.status === 'unsupported') return { status: 'unsupported', reason: reply.reason };
  if (reply.status === 'error') return { status: 'fail', kind: 'engine error', detail: reply.reason.split('\n')[0] };
  const expected = golden.expected.filter((finding) => portedRules.has(finding.ruleId));
  const difference = compare(expected, reply.findings);
  if (!difference) return { status: 'pass' };
  // The engine's note says where its replay departs from the recorded test, which can be the whole difference.
  const detail = reply.note ? `${difference.detail}\n    note: ${reply.note}` : difference.detail;
  return { status: 'fail', ...difference, detail };
}

function tally(results, rules) {
  const rows = new Map(rules.map((ruleId) => [ruleId, { goldens: 0, pass: 0, fail: 0, unsupported: 0, shown: [] }]));
  for (const result of results) {
    for (const ruleId of result.rules) {
      const row = rows.get(ruleId);
      row.goldens++;
      row[result.status]++;
      if (result.status === 'fail') row.shown.push(result);
    }
  }
  return rows;
}

function printTable(rows, show) {
  const width = Math.max('rule'.length, ...[...rows.keys()].map((name) => name.length));
  console.log(`${'rule'.padEnd(width)} | goldens | pass | fail | unsupported`);
  for (const [ruleId, row] of rows)
    console.log(
      `${ruleId.padEnd(width)} | ${String(row.goldens).padStart(7)} | ${String(row.pass).padStart(4)} | ${String(row.fail).padStart(4)} | ${String(row.unsupported).padStart(11)}`,
    );
  for (const [ruleId, row] of rows) {
    if (!row.shown.length || !show) continue;
    console.log(`\n${ruleId}: ${Math.min(show, row.shown.length)} of ${row.fail} differences`);
    for (const result of row.shown.slice(0, show))
      console.log(`  ${result.path}\n    [${result.kind}] ${result.detail}`);
  }
}

function groupBy(results, status, keyOf) {
  const groups = new Map();
  for (const result of results) {
    if (result.status !== status) continue;
    const key = keyOf(result);
    const group = groups.get(key) ?? { count: 0, example: result.path };
    group.count++;
    groups.set(key, group);
  }
  return [...groups].sort((left, right) => right[1].count - left[1].count);
}

function printGroups(title, groups) {
  if (!groups.length) return;
  console.log(`\n${title}`);
  for (const [key, { count, example }] of groups)
    console.log(`  ${String(count).padStart(5)}  ${key}\n         e.g. ${example}`);
}

async function main() {
  const options = parseArguments(process.argv.slice(2));
  const binary = engineBinary();
  const ported = hello(binary);
  const rules = selectedRules(ported, options);
  const root = path.resolve(options.goldens ?? defaultGoldens);
  const files = selectGoldens(root, rules, options.limit);
  const goldens = new Map();
  const lines = [];
  for (const file of files.keys()) {
    const golden = JSON.parse(fs.readFileSync(path.join(root, file), 'utf8'));
    goldens.set(file, golden);
    lines.push(JSON.stringify({ path: file, golden: runnerInput(golden) }));
  }
  const replies = await replayAll(binary, lines);
  const portedRules = new Set(ported.rules);
  const results = [...files].map(([file, ruleIds]) => ({
    path: file,
    rules: [...ruleIds].sort(),
    ...judge(goldens.get(file), replies.get(file), portedRules),
  }));
  console.log(`${results.length} goldens, engine ${binary}\n`);
  printTable(tally(results, rules), options.show);
  printGroups(
    'unsupported',
    groupBy(results, 'unsupported', (result) => result.reason),
  );
  printGroups(
    'failures by cause',
    groupBy(results, 'fail', (result) => result.kind),
  );
  if (options.json) fs.writeFileSync(options.json, JSON.stringify(results, null, 2));
  if (results.some((result) => result.status === 'fail')) process.exitCode = 1;
}

main().catch((error) => {
  console.error(error.message);
  process.exitCode = 2;
});
