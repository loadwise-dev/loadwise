// Records what the Node CLI does with each case of cases.json into expected.json:
//
//   node engine/internal/plan/lwconfig/testdata/gen_fixtures.mjs <dist folder> <scratch folder>
//
// Each case gets a fresh project folder under the scratch folder. A command line parseCheckArgs accepts is recorded
// from the built modules in this process (no scan runs); one it rejects runs through bin/loadwise.js, whose stderr and
// exit code are recorded. The case folder is written as <dir>.
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';

const dist = path.resolve(process.argv[2] ?? 'dist');
const scratch = path.resolve(process.argv[3] ?? 'fixtures');
const load = (relative) => import(pathToFileURL(path.join(dist, 'lib', relative)).href);
const here = path.dirname(new URL(import.meta.url).pathname.replace(/^\/(\w:)/, '$1'));

process.env.LOADWISE_NO_CACHE = '1';
process.env.LOADWISE_ENGINE = 'go';
const { parseCheckArgs } = await load('shared/check-args.js');
const { skipsHiddenRules } = await load('shared/check.js');
const { unrunnableHiddenRules } = await load('shared/review-first-rules.js');
const { rulesByPillar } = await load('shared/rule-registry.js');
const { loadConfig } = await load('shared/config.js');
const { loadPolicy } = await load('maintainability/project.js');
const { configuredLimits } = await load('maintainability/quality/limits.js');
const { validateQueryPolicy } = await load('performance/query-loops/query-policy.js');

const cases = JSON.parse(fs.readFileSync(path.join(here, 'cases.json'), 'utf8'));
const jsonKeys = { perf: 'performance', rel: 'reliability', maint: 'maintainability', sec: 'security', a11y: 'accessibility' };
const limitFiles = ['src/a.ts', 'src/legacy/b.ts', 'scripts/x.ts'];

function writeCase(directory, files) {
  fs.rmSync(directory, { recursive: true, force: true });
  fs.mkdirSync(directory, { recursive: true });
  for (const [name, contents] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), contents);
  }
}

function captured(run) {
  const notes = [];
  const print = console.error;
  console.error = (...parts) => notes.push(parts.map(String).join(' '));
  try {
    return { result: run(), notes };
  } finally {
    console.error = print;
  }
}

function attempt(run) {
  try {
    return { value: run() };
  } catch (error) {
    return { error: error instanceof Error ? error.message : String(error) };
  }
}

function sourcePolicy(options, directory) {
  const { settings, values, selected } = options;
  const sources = selected.map(({ name }) => name).filter((name) => name !== 'maint');
  if (!sources.length) return undefined;
  const primary = sources.find((name) => name !== 'sec') ?? sources[0];
  const ordered = [primary, ...sources.filter((name) => name !== primary)];
  const ignore = ordered.flatMap((name) =>
    values.ignore.filter((ruleId) => rulesByPillar[jsonKeys[name]].knownRules.has(ruleId)),
  );
  return attempt(() => {
    let read;
    if (settings.performance && settings.filename !== undefined) {
      try {
        read = validateQueryPolicy(loadConfig({ directory: process.cwd(), explicit: settings.filename })?.config.performance);
      } catch (error) {
        throw new Error('Cannot load the "performance" section of ' + settings.filename + ': ' + error.message);
      }
    }
    const data = {
      ...read,
      projectDirectory: settings.filename ? path.dirname(settings.filename) : directory,
      security: settings.security,
      accessibility: settings.accessibility,
      ignoredRules: ignore,
      completeScan: !values.staged && values['changed-since'] === undefined && !values.workspace.length,
    };
    return {
      data,
      functions: ['ruleOptions', 'isRuleEnabled', 'performanceRuleEnabled'],
      recipe: {
        settingsDirectory: directory,
        explicitConfig: settings.filename,
        performanceRules: { runsPerformance: sources.includes('perf'), ignore, directory },
      },
      ruleSettings: {
        ...(settings.directory !== undefined && { directory: path.resolve(settings.directory) }),
        layers: settings.ruleLayers.map((layer) => ({ ...layer, directory: path.resolve(layer.directory) })),
      },
    };
  });
}

function maintPolicy(settings, root) {
  return attempt(() => {
    const policy = loadPolicy(undefined, settings.maintainability);
    policy.declarativeRules = settings.declarativeRules;
    const limitsFor = settings.filename ? configuredLimits(settings, root, policy.limits) : undefined;
    const { dataAccess, ...rest } = policy;
    return {
      ...rest,
      dataAccess: dataAccess && { ...dataAccess, modules: [...dataAccess.modules] },
      limitsFor: limitsFor && Object.fromEntries(limitFiles.map((file) => [file, limitsFor(file)])),
      ignored: settings.isIgnored && {},
      ignoredSubtrees: settings.isIgnored && {},
    };
  });
}

function probe(settings, directory, probes = {}) {
  return {
    mayShow: (probes.mayShow ?? []).map((ruleId) => settings.mayShowHiddenRule(ruleId)),
    options: (probes.options ?? []).map(([ruleId, file]) => settings.ruleOptions(ruleId, file) ?? null),
    enabled: (probes.enabled ?? []).map(([ruleId, file]) => settings.isRuleEnabled(ruleId, directory, file)),
    ignored: (probes.ignored ?? []).map(([file, subtree]) => settings.isIgnored?.(directory, file, subtree) ?? false),
  };
}

function inProcess(entry, directory) {
  const argv = entry.argv ?? ['check', ...entry.args];
  if (argv[0] !== 'check' || argv.includes('--concurrency')) return undefined;
  const args = argv.slice(1).map((option) => (option === '--all-findings' ? '--include-contextual' : option));
  process.chdir(directory);
  const { result, notes } = captured(() => attempt(() => parseCheckArgs(args)));
  if (result.error !== undefined) return undefined;
  const options = result.value;
  const { settings } = options;
  return {
    format: options.format,
    directory: options.directory,
    selected: options.selected.map(({ name }) => name),
    baseline: options.baselineOptions,
    notes,
    settings: { filename: settings.filename ?? null, checkers: settings.checkers ?? null },
    probes: probe(settings, options.directory, entry.probes),
    skipRules: skipsHiddenRules(options) ? [...unrunnableHiddenRules(settings)].sort() : [],
    policy: sourcePolicy(options, options.directory),
    maint: maintPolicy(settings, options.directory),
  };
}

function cli(entry, directory) {
  const argv = entry.argv ?? ['check', ...entry.args];
  const env = { ...process.env };
  delete env.LOADWISE_ENGINE;
  const run = spawnSync(process.execPath, [path.join(dist, 'bin', 'loadwise.js'), ...argv], {
    cwd: directory,
    env,
    encoding: 'utf8',
  });
  return { exitCode: run.status, stdout: run.stdout, stderr: run.stderr };
}

const results = {};
for (const entry of cases) {
  const directory = path.join(scratch, entry.name);
  writeCase(directory, entry.files);
  const accepted = inProcess(entry, directory);
  const result = accepted ? { accepted } : { rejected: cli(entry, directory) };
  const text = JSON.stringify(result)
    .replaceAll(JSON.stringify(directory).slice(1, -1), '<dir>')
    .replaceAll(JSON.stringify(directory.replaceAll('\\', '/')).slice(1, -1), '<dir>');
  results[entry.name] = JSON.parse(text);
  console.log(entry.name, accepted ? 'accepted' : 'rejected');
}
fs.writeFileSync(path.join(here, 'expected.json'), JSON.stringify(results, null, 1) + '\n');

// V8's JSON.parse messages, whose positions the "Invalid JSON in <file>:<line>:<column>" errors are built from.
const jsonInputs = [
  '', ' ', '{', '[', '{"a"', '{"a":', '{"a":1', '[1', '[1,', '{"a":1,}', '[1,]', '{a:1}', "{'a':1}", '{"a" 1}',
  '{"a":1 "b":2}', '[1 2]', '-', '-a', '01', '1.', '1.e5', '1e', '1e+', '"\\x"', '"\\u12G4"', '"a\nb"', '"abc',
  '1 2', 'tru', 'nul', 'falsy', 'undefined', 'NaN', '{"é":"ü", x}', '["😀", x]', '{"a":[1,{"b":}]}', '\u00a0{}',
  '{"a":1}\n// c', '"\\', '[-]', '{"a":-}', '{"a":.5}', '0x10', '{"\\ud800":1,}',
  'Infinity', '"\\u12', '[x, 1, 2, 3, 4, 5, 6, 7, 8, 9]', '[1, 2, 3, 4, 5, 6, x, 8, 9, 10, 11, 12]',
  '[1, 2, 3, 4, 5, 6, 7, 8, 9, x]', '{"aaaaaaaaaa": "😀😀😀😀😀😀", x}',
];
const jsonErrors = jsonInputs.map((text) => {
  try {
    JSON.parse(text);
    return { text, message: null };
  } catch (error) {
    return { text, message: error.message };
  }
});
fs.writeFileSync(path.join(here, 'json-errors.json'), JSON.stringify(jsonErrors, null, 1) + '\n');
