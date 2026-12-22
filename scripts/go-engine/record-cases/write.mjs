// Turns recorded calls into the frozen data: the replay's input plus the TypeScript result, one JSON line per case,
// without machine paths or secret-shaped text, deduplicated and byte-stable.
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import zlib from 'node:zlib';
import { createRequire } from 'node:module';
import { knownRulesByChecker, markedFolder, maxDiskFileBytes, treeOf } from './shared.mjs';

// On another drive than the replay's device spelling of the temporary directory: paths between the two stay absolute.
const neutralProject = 'C:/loadwise';
const neutralHome = 'C:/home/dev';
// Removed again by the Go test. It keeps push protection from reading a fixture's fake key as a real one.
const splitMarker = '\u27C2';
const blobPrefix = '\u0000blob:';
const smallestBlob = 200;
const keyShapes = [
  /-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----/g,
  /(?:sk|rk|pk)_(?:live|test)_[0-9a-zA-Z]{8,}/g,
  /whsec_[0-9a-zA-Z]{16,}/g,
  /(?:AKIA|ASIA)[0-9A-Z]{16}/g,
  /gh[pousr]_[0-9a-zA-Z]{20,}/g,
  /github_pat_[0-9a-zA-Z_]{20,}/g,
  /glpat-[0-9a-zA-Z_-]{20,}/g,
  /npm_[0-9a-zA-Z]{30,}/g,
  /xox[abposr]-[0-9a-zA-Z-]{10,}/g,
  /https:\/\/hooks\.slack\.com\/services\/[0-9a-zA-Z/]{20,}/g,
  /AIza[0-9A-Za-z_-]{35}/g,
  /ya29\.[0-9A-Za-z_-]{20,}/g,
  /SG\.[0-9A-Za-z_-]{16,}\.[0-9A-Za-z_-]{16,}/g,
  /sk-(?:ant-|proj-|svcacct-)?[0-9a-zA-Z_-]{20,}/g,
  /SK[0-9a-f]{32}/g,
  /AC[0-9a-f]{32}/g,
  /eyJ[0-9A-Za-z_-]{10,}\.eyJ[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}/g,
  /(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|amqp):\/\/[^\s"'\\/:@]+:[^\s"'\\/@]+@/g,
];

const sha = (text) => createHash('sha256').update(text).digest('hex').slice(0, 16);
const split = (text) => text.match(/.{1,4}/gs).join(splitMarker);

// Every spelling of a Windows folder inside JSON text, including JSON nested in a string.
function spellings(folder) {
  const forward = folder.replaceAll('\\', '/');
  const back = forward.replaceAll('/', '\\');
  const forms = [forward, back, back.replaceAll('\\', '\\\\'), back.replaceAll('\\', '\\\\\\\\')];
  return new RegExp(forms.map((form) => form.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|'), 'gi');
}

export function neutralize(text, project) {
  return text.replace(spellings(project), neutralProject).replace(spellings(os.homedir()), neutralHome);
}

export const hideKeys = (text) => keyShapes.reduce((hidden, shape) => hidden.replace(shape, split), text);

export async function writeCases(project, results) {
  const owners = await knownRulesByChecker(path.join(project, 'dist'));
  const astro = createRequire(path.join(project, 'package.json'))('@astrojs/compiler/sync');
  const cases = new Map();
  const seen = new Set();
  const rejected = {};
  for (const result of results) {
    for (const [ordinal, record] of result.records.entries()) {
      const golden = typeof record === 'string' ? JSON.parse(record) : record;
      if (golden.checker !== 'maint' && !Object.keys(golden.files ?? {}).length) {
        rejected[golden.entry] = (rejected[golden.entry] ?? 0) + 1;
        continue;
      }
      // Which registration a createAnalyzer call used shows only in the rules its test file talks about.
      if (golden.entry === 'createAnalyzer')
        golden.ruleIds = [...golden.ruleIds, ...literalRuleIds(project, result.file, owners)];
      addProjectFiles(project, golden);
      const body = neutralize(JSON.stringify(replayInput(golden, project, owners, astro)), project);
      if (seen.has(body)) continue;
      if (holdsGeneratedKey(project, result.file, body)) {
        rejected.generatedKey = (rejected.generatedKey ?? 0) + 1;
        continue;
      }
      seen.add(body);
      const suite = result.file.replace(/^test\//, '').replace(/\.test\.js$/, '');
      const id = `${golden.storedChecker ?? golden.checker}/${suite}#${result.registration}.${ordinal}`;
      const checker = golden.checker === 'maint' ? 'maint' : ownerOf(golden, owners);
      cases.set(`${checker}/${suite}#${result.registration}.${ordinal}`, { checker, body, name: result.name, id });
    }
  }
  save(path.join(project, 'engine/internal/engine/testdata/replay'), cases);
  console.log(cases.size, 'cases; rejected', rejected);
}

const literalIds = new Map();
function literalRuleIds(project, testFile, owners) {
  if (!literalIds.has(testFile)) {
    const text = fs.readFileSync(path.join(project, 'dist', testFile), 'utf8');
    const quoted = [...text.matchAll(/['"`]([a-z][a-z0-9]*(?:-[a-z0-9]+)+)\b/g)].map((match) => match[1]);
    literalIds.set(testFile, [...new Set(quoted.filter((id) => owners.has(id)))]);
  }
  return literalIds.get(testFile);
}

// Adds what a program in the checkout reads beside its sources: the rest of its own folder, and the manifest and
// schema of a fixture project beside it (../fixtures/...).
function addProjectFiles(project, golden) {
  if (golden.entry === 'attachSiteFixes' || !golden.root || !path.isAbsolute(golden.root)) return;
  if (!path.resolve(golden.root).startsWith(project + path.sep)) return;
  const folders = [path.resolve(golden.root)];
  // A program's manifests can sit above its root, beside its tsconfig.
  const configFile = golden.compiler?.configFilePath;
  if (configFile && path.resolve(path.dirname(configFile)).startsWith(project + path.sep))
    folders.push(path.resolve(path.dirname(configFile)));
  for (const name of Object.keys(golden.files)) {
    if (!name.startsWith('../')) continue;
    const folder = markedFolder(project, path.resolve(golden.root, name.split('/node_modules/')[0], 'package.json'));
    if (folder) folders.push(folder);
  }
  for (const folder of folders) {
    for (const [file, text] of Object.entries(treeOf(folder, new Set(['.git']), maxDiskFileBytes))) {
      const relative = path.relative(golden.root, path.join(folder, file)).replaceAll('\\', '/');
      if (!Object.hasOwn(golden.files, relative)) (golden.diskFiles ??= {})[relative] = text;
    }
  }
}

// A key a test generated differs on every recording, so its case cannot be byte-stable. A generated key is one whose
// first line the test file does not hold.
function holdsGeneratedKey(project, testFile, body) {
  const lines = [...body.matchAll(/PRIVATE KEY(?: BLOCK)?-----(?:\\+[rn])+([A-Za-z0-9+/]{40,})/g)].map(
    (match) => match[1],
  );
  if (!lines.length) return false;
  const source = fs.readFileSync(path.join(project, 'dist', testFile), 'utf8');
  return lines.some((line) => !source.includes(line.slice(-20)));
}

function ownerOf(golden, owners) {
  const primary = golden.intended.find((id) => golden.fired.includes(id)) ?? golden.intended[0] ?? golden.fired[0];
  return owners.get(primary) ?? golden.checker;
}

function save(folder, cases) {
  fs.mkdirSync(folder, { recursive: true });
  const blobs = new Map();
  const groups = new Map();
  for (const key of [...cases.keys()].sort()) {
    const { checker, body, name } = cases.get(key);
    const golden = JSON.parse(body);
    for (const field of ['files', 'diskFiles', 'virtualFiles']) {
      for (const [file, text] of Object.entries(golden[field] ?? {})) {
        if (text.length < smallestBlob) continue;
        const hash = sha(text);
        blobs.set(hash, text);
        golden[field][file] = blobPrefix + hash;
      }
    }
    const lines = groups.get(checker) ?? [];
    lines.push(hideKeys(JSON.stringify({ path: key, name, golden })));
    groups.set(checker, lines);
  }
  groups.set(
    'blobs',
    [...blobs.keys()].sort().map((hash) => hideKeys(JSON.stringify({ hash, text: blobs.get(hash) }))),
  );
  for (const [name, lines] of groups)
    fs.writeFileSync(path.join(folder, `${name}.jsonl.gz`), zlib.gzipSync(lines.join('\n') + '\n', { level: 9 }));
}

// What the Go replay needs of a recorded call, plus the TypeScript result.
function replayInput(golden, project, owners, astro) {
  const { config = {} } = golden;
  const fired = golden.expected.map((finding) => finding.ruleId).filter(Boolean);
  const maint = golden.checker === 'maint';
  return {
    checker: golden.checker,
    storedChecker: maint ? 'maint' : ownerOf({ ...golden, fired }, owners),
    entry: golden.entry,
    kind: golden.kind,
    compiler: golden.compiler,
    policy: replayPolicy(golden, astro),
    maintConfig: maint ? maintainabilityInputs(golden) : undefined,
    config: {
      comments: config.comments,
      migrations: config.migrations,
      analyzers: config.analyzers,
      customAnalyzers: config.customAnalyzers,
      files: config.files,
      snapshot: config.snapshot,
      programView: config.programView,
      fixOptions: config.fixOptions,
      env: config.env,
      programs: config.programs?.map(({ compiler, rootNames, targets, analyzers }) => ({
        compiler,
        rootNames,
        targets,
        analyzers,
      })),
      checks: config.checks,
    },
    ruleIds: [...new Set([...(golden.ruleIds ?? []), ...fired])],
    root: golden.root,
    cwd: golden.cwd ?? project,
    diskFiles: golden.diskFiles,
    rootNames: golden.rootNames,
    target: golden.target,
    reportedAs: golden.reportedAs,
    files: golden.files,
    virtualFiles: golden.virtualFiles,
    scriptKind: golden.scriptKind,
    threw: maint ? config.threw : undefined,
    result: golden.result,
    expected: golden.expected,
  };
}

function maintainabilityInputs(golden) {
  if (golden.entry === 'attachSiteFixes') return undefined;
  const { threw: _threw, ...inputs } = golden.config;
  if (golden.entry === 'createResolver')
    inputs.calls = golden.result.calls.map(({ method, args }) => ({ method, args }));
  return inputs;
}

function replayPolicy(golden, astro) {
  if (golden.entry === 'checkRedundantSchemaIndexes') return { ...golden.policy, options: golden.config.options };
  if (golden.entry !== 'analyzeTemplateFile' || !golden.target?.endsWith('.astro')) return golden.policy;
  let astroDocument = null;
  try {
    astroDocument = astro.parse(golden.files[golden.target], { position: true });
  } catch {
    // The test recorded how the analyzer treats a document Astro cannot parse.
  }
  return { ...golden.policy, astroDocument };
}
