// Replays the JavaScript engine's recorded rule tests ("goldens") through the Go engine and compares the findings.
//
//   node scripts/go-engine/fixtures.mjs [--unit <id>]... [--rule <id>]... [--limit <n>] [--show <n>] [--json <file>]
//                                      [--goldens <folder>] [--maint] [--strict] [--coverage <file>]
//
// Selects the goldens that involve a rule the engine reports as ported (`loadwise-engine hello`), restricted by
// --unit (porting unit) and --rule, at most --limit per rule. They go to one `loadwise-engine fixture` process, which
// answers one line each. A golden passes when the Go findings of the selected rules (the ported ones, or what --unit and
// --rule name) equal the golden's findings of those rules as JSON text, finding by finding in order, key order included,
// so a unit is judged by its own rules only. The `fix` key Node attaches after the scan is left out on both sides. The table has one row per rule; --show (default
// 5) lists that many differences per rule, with the engine's note when its replay departs from the recorded test. A
// golden the Go runner cannot reproduce is "unsupported" with a reason and never counts as a pass. Exit code 1 when
// any golden fails. For perf, rel, maint and a11y, --strict also fails on unexpected omissions and unsupported cases.
// --json keeps the selected replay array. --coverage writes the four checkers' totals, exclusions and replay notes.
//
// LOADWISE_ENGINE_BINARY selects the binary, else engine/bin/loadwise-engine[.exe].
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import readline from 'node:readline';
import { pathToFileURL } from 'node:url';
import { binaryPath, compareCodeUnits } from './common.mjs';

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
const require = createRequire(import.meta.url);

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
    else if (name === '--coverage') options.coverage = valueOf(index++, name);
    else if (name === '--strict') options.strict = true;
    else if (name === '--goldens') options.goldens = valueOf(index++, name);
    else if (name === '--maint') options.maint = true;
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
  // Markup scans run outside the source rule registry.
  const available = new Set(ported.rules);
  if (ported.scanKinds?.includes('markup')) {
    available.add('a11y-competing-autofocus');
    for (const id of ['svelte-each-missing-key', 'svelte-index-as-key', 'vue-index-as-key', 'vue-v-if-with-v-for'])
      available.add(id);
  }
  for (const unit of options.units) {
    // hello leaves `units` out when no entry is registered, and lists only units that register one.
    if (!ported.units?.[unit])
      throw new Error(
        `The engine has no entry of unit ${unit} (a helper unit registers none and has no goldens of its own). Units with entries: ${Object.keys(ported.units ?? {})}`,
      );
    for (const ruleId of ported.units[unit]) wanted.add(ruleId);
  }
  const rules = options.rules.length || options.units.length ? [...wanted] : [...available];
  const unknown = rules.filter((ruleId) => !available.has(ruleId));
  if (unknown.length) throw new Error(`Not ported rules: ${unknown.join(', ')}`);
  return rules.sort(compareCodeUnits);
}

const inCoverage = (file) => /^goldens\/(a11y|rel|perf|maint)\//.test(file);

// Only these explicit JavaScript entry points are outside the Go analysis boundary.
// A missing rule registration or an unfamiliar unsupported reason alone is never evidence of a Node-only call.
function nodeOnlyCategory({ checker, entry, config }, reason) {
  const custom = config?.customAnalyzers;
  if (
    entry === 'analyzeSources' &&
    Array.isArray(custom) &&
    custom.length &&
    reason === `the test injects JavaScript analyzer callbacks for ${custom.join(', ')}`
  )
    return 'custom analyzer callbacks';
  if (checker === 'perf') {
    if (entry === 'inspectTraces') return 'traces';
    if (
      ['postgresCatalogFindings', 'mysqlCatalogFindings', 'inspectMongo', 'planFinding', 'inspectPlan'].includes(entry)
    )
      return 'database';
  }
  if (checker === 'rel') {
    if (['compareOpenApi', 'compareGraphql'].includes(entry)) return 'contracts';
    if (['checkPostgresUnit', 'checkMysqlUnit', 'checkSqliteUnit'].includes(entry)) return 'migrations';
    if (entry === 'verifyFix.scanProject' && config?.migrations === true) return 'migrations';
  }
  if (checker === 'maint') {
    if (entry === 'validateDataAccess') return 'configuration';
    if (entry === 'attachVerifiedPrivateTypes') return 'fix attachment';
  }
  return undefined;
}

/** Golden files per selected rule, from the index, which lists every rule a golden involves. */
export function selectGoldens(index, rules, options) {
  const { limit } = options;
  const byRule = new Map(rules.map((ruleId) => [ruleId, []]));
  const includeHelpers = !options.rules.length && !options.units.length;
  for (const { file, ruleIds } of index.files) {
    if (includeHelpers && file.startsWith('goldens/maint/')) {
      byRule.get('maint')?.push(file);
    } else if (includeHelpers && !ruleIds.length && /^goldens\/(a11y|rel|perf)\//.test(file)) {
      byRule.get('unattributed')?.push(file);
    } else {
      for (const ruleId of ruleIds) byRule.get(ruleId)?.push(file);
    }
  }
  const files = new Map();
  for (const [ruleId, list] of byRule) {
    for (const file of list.slice(0, limit ?? list.length)) {
      if (!files.has(file)) files.set(file, new Set());
      files.get(file).add(ruleId);
    }
  }
  // A file can be selected by several rules or fall past one limit but inside another.
  const eligible = new Set([...byRule.values()].flat());
  const skipped = [];
  for (const { file, ruleIds } of index.files) {
    if (files.has(file) || !inCoverage(file)) continue;
    const limited = eligible.has(file);
    if (limited || (includeHelpers && !options.maint)) skipped.push({ path: file, rules: ruleIds, limited });
  }
  return { files, skipped };
}

/**
 * What the Go runner needs of a golden: no library lists, and of each expected finding only what decides support and
 * the pillar Node's rule registry files its rule under.
 */
function runnerInput(golden, disk) {
  const { config } = golden;
  return {
    // The analyzer that ran: the performance analyzer also reports rules filed under reliability.
    checker: golden.analyzerChecker ?? golden.checker,
    storedChecker: golden.checker,
    entry: golden.entry,
    compiler: golden.compiler,
    policy: fixturePolicy(golden),
    maintConfig: maintainabilityInputs(golden),
    config: {
      comments: config.comments,
      migrations: config.migrations,
      analyzers: config.analyzers,
      customAnalyzers: config.customAnalyzers,
      files: config.files,
      snapshot: config.snapshot,
      programView: config.programView,
      programs: config.programs?.map(({ compiler, rootNames, targets, analyzers }) => ({
        compiler,
        rootNames,
        targets,
        analyzers,
      })),
      checks: config.checks,
    },
    ruleIds: golden.ruleIds,
    root: golden.root,
    // process.cwd() of the exporting worker and the real-disk files below the golden's root that its `files` lack.
    cwd: disk.cwd,
    diskFiles: diskFilesOf(golden.root, disk),
    rootNames: golden.rootNames,
    target: golden.target,
    reportedAs: golden.reportedAs,
    files: golden.files,
    virtualFiles: golden.virtualFiles,
    scriptKind: golden.scriptKind,
    expected: golden.expected.map(({ ruleId, file, pillar }) => ({ ruleId, file, pillar })),
  };
}

function maintainabilityInputs(golden) {
  if (golden.checker !== 'maint') return undefined;
  const { threw: _threw, ...inputs } = golden.config;
  if (golden.entry === 'createResolver')
    inputs.calls = golden.result.calls.map(({ method, args }) => ({ method, args }));
  return inputs;
}

function fixturePolicy(golden) {
  if (golden.entry === 'checkRedundantSchemaIndexes') return { ...golden.policy, options: golden.config.options };
  if (golden.entry !== 'analyzeTemplateFile' || !golden.target?.endsWith('.astro')) return golden.policy;
  const { parse } = require('@astrojs/compiler/sync');
  let astroDocument;
  try {
    astroDocument = parse(golden.files[golden.target], { position: true });
  } catch {
    astroDocument = null;
  }
  return { ...golden.policy, astroDocument };
}

const normalizeRoot = (root) => String(root).replaceAll('\\', '/').toLowerCase();

/** The `disk-inputs.json` the exporter writes beside the goldens (disk-inputs.mjs); without it a replay has no cwd. */
function readDiskInputs(root) {
  const file = path.join(root, 'disk-inputs.json');
  if (!fs.existsSync(file)) return { cwd: undefined, roots: new Map(), goldens: {} };
  const { cwd, roots, goldens } = JSON.parse(fs.readFileSync(file, 'utf8'));
  return {
    cwd,
    roots: new Map(Object.entries(roots).map(([name, files]) => [normalizeRoot(name), files])),
    // Goldens whose project root the exporter recorded wrongly, re-captured by reexport-roots.mjs.
    goldens: goldens ?? {},
  };
}

function diskFilesOf(root, disk) {
  return root === undefined ? undefined : disk.roots.get(normalizeRoot(root));
}

/** A finding as the scan reports it: the `fix` Node attaches from the plans is not the engine's to produce. */
function withoutFix({ fix: _fix, ...finding }) {
  return finding;
}

function replayAll(binary, lines, temporaryDirectory) {
  return new Promise((resolve, reject) => {
    // The exporter mounts a virtual temp directory. Parent searches must stop there, just as in the JS tests.
    const env = temporaryDirectory
      ? { ...process.env, TEMP: temporaryDirectory, TMP: temporaryDirectory, TMPDIR: temporaryDirectory }
      : process.env;
    const child = spawn(binary, ['fixture'], { stdio: ['pipe', 'pipe', 'inherit'], env });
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

function judge(golden, reply, selectedRuleIds) {
  if (!reply) return { status: 'fail', kind: 'no reply', detail: 'the engine did not answer' };
  if (reply.status === 'unsupported') return { status: 'unsupported', reason: reply.reason };
  if (golden.checker === 'maint' && golden.config.threw) {
    const message = golden.config.threw.message;
    if (reply.status === 'error' && reply.reason === message) return { status: 'pass' };
    return {
      status: 'fail',
      kind: 'expected error',
      detail: `expected ${message}, got ${reply.reason ?? reply.status}`,
    };
  }
  if (reply.status === 'error') return { status: 'fail', kind: 'engine error', detail: reply.reason.split('\n')[0] };
  if (golden.kind === 'data') {
    const actual = reply.findings;
    if (JSON.stringify([golden.result]) === JSON.stringify(actual)) return { status: 'pass' };
    return { status: 'fail', kind: 'data', detail: `expected ${short(golden.result)} got ${short(actual)}` };
  }
  // Quiet helper calls have no rule ids. Any unexpected finding still fails the replay.
  const wholeCall =
    (golden.checker === 'maint' && selectedRuleIds.has('maint')) ||
    (!golden.ruleIds.length && selectedRuleIds.has('unattributed'));
  const selected = (finding) => wholeCall || selectedRuleIds.has(finding.ruleId);
  const expected = golden.expected.filter(selected).map(withoutFix);
  const actual = (reply.findings ?? []).filter(selected).map(withoutFix);
  const difference = compare(expected, actual);
  if (!difference && golden.checker === 'maint' && ['scan', 'scanChangedFiles'].includes(golden.entry)) {
    if (JSON.stringify(golden.result) !== JSON.stringify(reply.result)) {
      return { status: 'fail', ...firstDifference(golden.result, reply.result ?? {}) };
    }
  }
  if (!difference) return { status: 'pass' };
  // The engine's note says where its replay departs from the recorded test, which can be the whole difference.
  const detail = reply.note ? `${difference.detail}\n    note: ${reply.note}` : difference.detail;
  return { status: 'fail', ...difference, detail };
}

export function replayResult(file, golden, ruleIds, reply, selectedRuleIds) {
  const result = {
    path: file,
    entry: golden.entry,
    rules: [...ruleIds].sort(compareCodeUnits),
    ...judge(golden, reply, selectedRuleIds),
  };
  if (inCoverage(file)) {
    if (reply?.note) result.note = reply.note;
    if (result.status === 'unsupported') result.nodeOnly = nodeOnlyCategory(golden, result.reason);
  }
  return result;
}

export function fixtureCoverage(results, skipped, readGolden) {
  const selected = results.filter((result) => inCoverage(result.path));
  const unsupported = selected.filter((result) => result.status === 'unsupported');
  const notes = selected.filter((result) => result.note).map(({ path, entry, note }) => ({ path, entry, note }));
  const limited = skipped.filter((row) => row.limited).map((row) => row.path);
  const omitted = skipped
    .filter((row) => !row.limited)
    .map(({ path, rules }) => {
      let golden;
      try {
        golden = readGolden(path);
      } catch (error) {
        // A partial export can omit files that the selected replay never needed.
        return { path, rules, reason: `cannot classify omitted fixture: ${error.message}` };
      }
      return { path, entry: golden.entry, rules, nodeOnly: nodeOnlyCategory(golden) };
    });
  const nodeOnly = {};
  let unexpected = 0;
  for (const row of [...unsupported, ...omitted]) {
    if (row.nodeOnly) nodeOnly[row.nodeOnly] = (nodeOnly[row.nodeOnly] ?? 0) + 1;
    else unexpected++;
  }
  const totals = {
    inScope: selected.length + skipped.length,
    selected: selected.length,
    pass: selected.filter((result) => result.status === 'pass').length,
    fail: selected.filter((result) => result.status === 'fail').length,
    unsupported: unsupported.length,
    omitted: omitted.length,
    limited: limited.length,
    nodeOnly: unsupported.length + omitted.length - unexpected,
    unexpected,
    notes: notes.length,
  };
  return { totals, nodeOnly, unsupported, omitted, limited, notes };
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

export function replayFailed(results, coverage, strict) {
  return results.some((result) => result.status === 'fail') || Boolean(strict && coverage.totals.unexpected);
}

function printCoverage({ totals, nodeOnly, omitted, unsupported }, show) {
  if (!totals.inScope) return;
  console.log(
    `\nperf/rel/maint/a11y: ${totals.inScope} in scope, ${totals.selected} selected, ${totals.omitted} omitted, ${totals.limited} limited`,
    `\n  selected: ${totals.pass} pass, ${totals.fail} fail, ${totals.unsupported} unsupported, ${totals.notes} with replay notes`,
    `\n  omitted or unsupported: ${totals.nodeOnly} Node-only ${JSON.stringify(nodeOnly)}, ${totals.unexpected} unexpected`,
  );
  if (totals.unexpected) {
    for (const row of [...omitted, ...unsupported].filter((result) => !result.nodeOnly).slice(0, show))
      console.log(`  ${row.path} (${row.entry ?? 'unknown entry'}): ${row.reason ?? 'no matching rule or scan kind'}`);
  }
}

async function main() {
  const options = parseArguments(process.argv.slice(2));
  if (options.maint && (options.units.length || options.rules.length))
    throw new Error('Use --maint alone or select individual rules.');
  const binary = engineBinary();
  const ported = hello(binary);
  const rules = options.maint ? ['maint'] : selectedRules(ported, options);
  if (!options.maint && !options.rules.length && !options.units.length) {
    if (ported.scanKinds?.includes('maint')) rules.push('maint');
    if (ported.scanKinds?.includes('markup')) rules.push('unattributed');
  }
  const root = path.resolve(options.goldens ?? defaultGoldens);
  const index = JSON.parse(fs.readFileSync(path.join(root, 'index.json'), 'utf8'));
  const { files, skipped } = selectGoldens(index, rules, options);
  const disk = readDiskInputs(root);
  const readGolden = (file) => ({
    ...JSON.parse(fs.readFileSync(path.join(root, file), 'utf8')),
    ...disk.goldens[file],
  });
  const goldens = new Map();
  const lines = [];
  for (const file of files.keys()) {
    const golden = readGolden(file);
    goldens.set(file, golden);
    lines.push(JSON.stringify({ path: file, golden: runnerInput(golden, disk) }));
  }
  const temporaryDirectory = [...goldens.values()]
    .map(({ root }) => normalizeRoot(root).match(/^\/\/\.\/nul(\/vfs\/\d+)(?:\/|$)/)?.[1])
    .find(Boolean);
  const replies = await replayAll(binary, lines, temporaryDirectory);
  const selectedRuleIds = new Set(rules);
  const results = [...files].map(([file, ruleIds]) =>
    replayResult(file, goldens.get(file), ruleIds, replies.get(file), selectedRuleIds),
  );
  const coverage = fixtureCoverage(results, skipped, readGolden);
  console.log(`${results.length} goldens, engine ${binary}\n`);
  printTable(tally(results, rules), options.show);
  printGroups(
    'unsupported',
    groupBy(results, 'unsupported', (result) => result.reason),
  );
  printGroups(
    'unsupported by entry',
    groupBy(results, 'unsupported', (result) => result.entry),
  );
  printGroups(
    'failures by cause',
    groupBy(results, 'fail', (result) => result.kind),
  );
  printCoverage(coverage, options.show);
  if (options.json) fs.writeFileSync(options.json, JSON.stringify(results, null, 2));
  if (options.coverage) fs.writeFileSync(options.coverage, JSON.stringify(coverage, null, 2));
  if (replayFailed(results, coverage, options.strict)) process.exitCode = 1;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((error) => {
    console.error(error.message);
    process.exitCode = 2;
  });
}
