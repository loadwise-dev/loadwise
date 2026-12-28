// Differential check of the engine's PostgreSQL parser against npm libpg-query on the corpus migration files.
//
//   node engine/internal/pgquery/parity/parity.mjs --go <parity.exe> --out <folder> [--corpus <folder>] [--invalid 200]
//
// Build the Go half first: go build -o <parity.exe> ./internal/pgquery/parity (from engine/, after build.mjs copied the
// WASM). Every statement of every `*.sql` file under a `migrations` path is parsed by both (tree, error text, cursor),
// then deterministic mutations of those statements that Node rejects, then whole files through parseStatements
// (kind, positions, error positions, node).
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import { compareCodeUnits } from '../../../../scripts/go-engine/common.mjs';

const repositoryRoot = path.resolve(import.meta.dirname, '..', '..', '..', '..');
const require = createRequire(path.join(repositoryRoot, 'package.json'));
const { loadModule, parseSync } = require('libpg-query');
const pgParser = await import(pathToFileURL(path.join(repositoryRoot, 'dist/lib/performance/sql/pg-parser.js')).href);

function option(name, fallback) {
  const index = process.argv.indexOf(name);
  return index === -1 ? fallback : process.argv[index + 1];
}

const goBinary = option('--go');
const outDirectory = path.resolve(option('--out', '.scratch/pgquery-parity'));
const corpus = path.resolve(option('--corpus', path.join(repositoryRoot, '..', 'loadwise-corpus')));
const invalidCount = Number(option('--invalid', '200'));
if (!goBinary) throw new Error('--go <parity binary> is required');
fs.mkdirSync(outDirectory, { recursive: true });

function migrationFiles(directory, found = []) {
  for (const entry of fs.readdirSync(directory, { withFileTypes: true }).sort((a, b) => (a.name < b.name ? -1 : 1))) {
    if (entry.name === 'node_modules' || entry.name === '.git') continue;
    const full = path.join(directory, entry.name);
    if (entry.isDirectory()) migrationFiles(full, found);
    else if (entry.isFile() && entry.name.endsWith('.sql') && /migrat/i.test(full)) found.push(full);
  }
  return found;
}

function stripBom(text) {
  return text.charCodeAt(0) === 0xfeff ? text.slice(1) : text;
}

function nodeOutcome(query) {
  try {
    return { tree: JSON.stringify(parseSync(query)) };
  } catch (error) {
    return { error: error.message, ...(error.sqlDetails ? { cursor: error.sqlDetails.cursorPosition } : {}) };
  }
}

function goOutcome(outcome) {
  return outcome.tree !== undefined ? { tree: JSON.stringify(JSON.parse(outcome.tree)) } : outcome;
}

function runGo(mode, input, name = mode) {
  const inFile = path.join(outDirectory, `${name}-in.json`);
  const outFile = path.join(outDirectory, `${name}-out.json`);
  fs.writeFileSync(inFile, JSON.stringify(input));
  const result = spawnSync(goBinary, [`-${mode}`, inFile, outFile], { encoding: 'utf8', windowsHide: true });
  if (result.status !== 0) throw new Error(`Go half failed: ${result.stderr}`);
  return { outcomes: JSON.parse(fs.readFileSync(outFile, 'utf8')), timing: result.stderr.trim() };
}

function compare(label, queries, expected, actual) {
  let equal = 0;
  const differences = [];
  for (let index = 0; index < queries.length; index++) {
    const node = JSON.stringify(expected[index]);
    const go = JSON.stringify(goOutcome(actual[index]));
    if (node === go) equal++;
    else differences.push({ query: queries[index].slice(0, 300), node: node.slice(0, 600), go: go.slice(0, 600) });
  }
  return { label, total: queries.length, equal, differ: differences.length, differences: differences.slice(0, 20) };
}

// Mutations that usually make a valid statement invalid; the first one Node rejects is kept.
const mutations = [
  (text) => text.slice(0, Math.max(1, Math.floor(text.length * 0.6))),
  (text) => text.slice(0, Math.floor(text.length / 2)) + ' ) ' + text.slice(Math.floor(text.length / 2)),
  (text) => 'SELEC ' + text,
  (text) => text + ' ,',
  (text) => text.slice(0, Math.floor(text.length / 3)) + " 'é€ " + text.slice(Math.floor(text.length / 3)),
  (text) => text.replace(/\s+/, ' ( '),
];

function invalidInputs(statements) {
  const invalid = [];
  for (let step = 0; invalid.length < invalidCount && step < statements.length * mutations.length; step++) {
    const statement = statements[(step * 7919) % statements.length];
    const mutated = mutations[step % mutations.length](statement);
    if (mutated.trim() === '' || mutated.includes('\0')) continue;
    if (nodeOutcome(mutated).error !== undefined) invalid.push(mutated);
  }
  return invalid;
}

function sortKeys(value) {
  if (Array.isArray(value)) return value.map(sortKeys);
  if (value && typeof value === 'object')
    return Object.fromEntries(
      Object.keys(value)
        .sort(compareCodeUnits)
        .map((key) => [key, sortKeys(value[key])]),
    );
  return value;
}

function fileStatements(file) {
  return pgParser.parseStatements(fs.readFileSync(file, 'utf8')).map((statement) => ({
    kind: statement.kind,
    line: statement.line,
    column: statement.column,
    text: statement.text,
    node: statement.node,
    ...(statement.error ? { error: statement.error } : {}),
  }));
}

await loadModule();
await pgParser.ensureLoaded();
const files = migrationFiles(corpus);
const statements = [];
for (const file of files)
  for (const range of pgParser.splitStatements(stripBom(fs.readFileSync(file, 'utf8'))))
    statements.push(stripBom(fs.readFileSync(file, 'utf8')).slice(range.start, range.end));

const results = [];
let started = performance.now();
const nodeStatements = statements.map(nodeOutcome);
const nodeStatementsMs = Math.round(performance.now() - started);
const goStatements = runGo('statements', statements);
results.push({
  ...compare('statements', statements, nodeStatements, goStatements.outcomes),
  nodeStatementsMs,
  go: goStatements.timing,
});

const invalid = invalidInputs(statements.filter((statement, index) => nodeStatements[index].tree !== undefined));
const goInvalid = runGo('statements', invalid, 'invalid');
results.push({ ...compare('invalid', invalid, invalid.map(nodeOutcome), goInvalid.outcomes), go: goInvalid.timing });

started = performance.now();
const nodeFiles = files.map(fileStatements);
const nodeFilesMs = Math.round(performance.now() - started);
const goFiles = runGo('files', files);
let equalFiles = 0;
const fileDifferences = [];
for (let index = 0; index < files.length; index++) {
  const node = JSON.stringify(sortKeys(nodeFiles[index]));
  const go = JSON.stringify(sortKeys(goFiles.outcomes[index]));
  if (node === go) equalFiles++;
  else
    fileDifferences.push({ file: path.relative(corpus, files[index]), node: node.slice(0, 600), go: go.slice(0, 600) });
}
results.push({
  label: 'files',
  total: files.length,
  equal: equalFiles,
  differ: fileDifferences.length,
  differences: fileDifferences.slice(0, 20),
  nodeFilesMs,
  go: goFiles.timing,
});

fs.writeFileSync(path.join(outDirectory, 'report.json'), JSON.stringify(results, null, 1));
for (const { label, total, equal, differ, differences, ...timing } of results) {
  console.log(`${label}: ${total} total, ${equal} equal, ${differ} differ ${JSON.stringify(timing)}`);
  for (const difference of differences.slice(0, 5)) console.log('  ' + JSON.stringify(difference));
}
process.exitCode = results.some((result) => result.differ > 0) ? 1 : 0;
