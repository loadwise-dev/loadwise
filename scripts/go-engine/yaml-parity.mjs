// Differential test of the Go yamlkit against the npm `yaml` 2.9.1 package of node_modules.
//
//   node scripts/go-engine/yaml-parity.mjs [--corpus <folder>] [--goldens <folder>] [--binary <yaml-dump>]
//                                          [--files <list file>] [--limit <n>] [--show <n>] [--no-hand] [--no-goldens]
//
// Inputs: every *.yml / *.yaml under the corpus (default ~/Desktop/Projects/loadwise-corpus, no node_modules or
// .git), every YAML file inside the `files` map of the goldens (default the fixture-export folder),
// a hand set of tricky documents, and the paths of --files. Each input goes through `engine/cmd/yaml-dump`
// (--binary, else built from this checkout into the temporary folder) and through the JavaScript
// Lexer, Parser and LineCounter; the two canonical dumps must be equal: every lexeme, the line starts and the full
// CST (types, offsets in UTF-16 units, indents, sources, the presence of every optional key). The count of
// inputs and of differences is printed; exit code 1 when any input differs.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline';
import { Lexer, LineCounter, Parser } from 'yaml';
import { goCommand, repositoryRoot } from './common.mjs';

const defaultCorpus = path.join(os.homedir(), 'Desktop', 'Projects', 'loadwise-corpus');
const defaultGoldens = path.join(
  os.homedir(),
  'Desktop',
  'AI Output',
  'loadwise-speed-experiments',
  'go-port-research',
  'fixture-export',
);
const defaultShown = 5;
const keyOrderDocumentless = new Set(['error', 'directive', 'document', 'doc-end']);
const collectionTypes = new Set(['document', 'block-map', 'block-seq', 'flow-collection']);

/** The tricky documents: CRLF, tabs, BOM, directives, explicit keys, block scalar headers, flow errors, astral text. */
const handInputs = {
  empty: '',
  'only-newline': '\n',
  bom: '\uFEFFkey: value\n',
  'bom-doc-start': '\uFEFF---\na: 1\n',
  crlf: 'a: 1\r\nb:\r\n  - x\r\n  - y\r\n',
  'lone-cr': 'a: 1\rb: 2\r',
  tabs: 'a:\t1\n\tb: 2\nc:\t\n',
  directives: '%YAML 1.2\n%TAG !e! tag:example.com,2000:\n--- !e!foo "bar"\n...\n%YAML 1.1 # c\n---\nx\n',
  'directive-comment': '%YAML 1.2 # comment\n---\na\n',
  'multi-document': 'a: 1\n---\nb: 2\n...\n---\nc: 3\n',
  'doc-end-comment': 'a: 1\n... # end\n# tail\n',
  'explicit-keys': '? a\n: b\n? - x\n  - y\n: z\n?\n: only value\n',
  'explicit-nested': '? ? a\n  : b\n: c\n',
  'block-scalars':
    'a: |\n  one\n  two\nb: >-\n  folded\n\n  text\nc: |+\n  keep\n\n\nd: |2\n    indented\n  x\ne: >1-\n   z\n',
  'block-scalar-top': '--- |\n  top level\n',
  'block-scalar-tab': 'a: |\n  x\n \t\nb: 1\n',
  'block-scalar-crlf': 'a: |\r\n  x\r\n  y\r\nb: 1\r\n',
  'block-scalar-header-comment': 'a: | # comment\n  x\n',
  'flow-collections': '{a: 1, b: [1, 2, {c: d}], ? e : f, g, : h}\n',
  'flow-seq-pairs': '[a: 1, b, ? c, : d, "e": f]\n',
  'flow-multiline': 'a: {\n  b: 1,\n  c: [\n    1,\n  ]\n}\nd: 2\n',
  'flow-error-unindent': 'a: [1,\n2]\nb: {x:\ny}\n',
  'flow-end-at-indent': 'key: [\n  1,\n]\nother: {\n}\n',
  'flow-doc-marker': '[a,\n---\nb]\n',
  'flow-key-quoted': '{"a":1, \'b\':2, "c": [1]:3}\n',
  'unmatched-close': 'a: ]\nb: }\n]\n',
  'anchors-aliases': 'a: &x 1\nb: *x\nc: &y\n  - 1\nd: !!str *x\n&z k: v\n',
  tags: 'a: !!str 1\nb: !<tag:yaml.org,2002:int> 2\nc: !e!x%20y 3\nd: ! 4\n!!map {a: 1}\n',
  'quoted-scalars': 'a: "x\\"y"\nb: \'it\'\'s\'\nc: "multi\n  line"\nd: "unterminated\n',
  'quoted-unindented': 'a: "x\ny"\nb: 1\nc:\n  d: "p\nq"\n',
  'single-unterminated': "a: 'oops\nb: 1\n",
  'plain-multiline': 'a: first\n  second\n  third # comment\nb: x:y\nc: a #not\n',
  'plain-flow-indicators': '[a:b, c:, d,e]\n',
  comments: '# lead\na: 1 # trail\n  # indented\nb:\n  # inside\n  c: 2\n# after\n',
  'comment-after-seq': '- a\n# c1\n  # c2\n- b\n',
  'seq-in-map': 'a:\n- 1\n- 2\nb:\n  - 3\n',
  'seq-same-line-key': 'a: - b\n',
  'nested-seq': '- - a\n  - b\n- - c\n',
  'seq-of-maps': '- a: 1\n  b: 2\n- c: 3\n',
  'empty-values': 'a:\nb:\n  \nc: ~\n- x\n',
  'seq-item-empty': '-\n- \n-\n  a: 1\n',
  'colon-start': ': a\n: b\n',
  'dash-start': '-a\n- -b\n--- a\n---a\n',
  'bad-indent': 'a:\n  b: 1\n c: 2\n',
  'doc-markers-in-scalar': 'a: |\n  x\n--- \nb: 1\n',
  'plain-doc-marker': 'a: b\n---\n...\nc\n',
  'deep-map': 'a:\n  b:\n    c:\n      d: 1\n    e: 2\n  f: 3\ng: 4\n',
  'map-after-comment': 'a: # comment\n  b: 1\n',
  'indented-comment-after-map': 'a:\n  b: 1\n    # deeper\n  # same\n# less\n',
  unicode:
    'k\u00e9y: v\u00e0lue\n\u{1F600}: \u{1F680} text # \u{1F4A9}\nb: "\u{1F600}\u{1F600}"\nc: [\u{1F600}, \u00e9]\nd: |\n  \u{1F600}\n  x\n',
  'unicode-bom-middle': 'a: \uFEFFb\n',
  'form-feed-nul': 'a: \u0000\nb: \f\n',
  'trailing-no-newline': 'a: 1',
  'trailing-spaces': 'a: 1   \n   \nb:   \n',
  'only-comment': '# just a comment',
  'only-doc-start': '---',
  'only-doc-end': '...',
  'seq-flow-in-block': '- [a, b]\n- {c: d}\n- "e": f\n',
  'flow-as-key': '[a, b]: c\n{a: b}: c\n',
  'alias-key': '*a : b\n',
  'long-key-explicit': '? |\n  block key\n: value\n',
  'incomplete-escape': 'a: "x\\\n',
  'tag-then-newline': 'a: !!str\n  b\nc: !tag\n',
  'directive-hash-no-space': '%YAML 1.2#x\n---\na\n',
  'directive-after-doc': 'a\n...\n%YAML 1.2\n---\nb\n',
  'bom-after-doc-end': 'a\n...\n\uFEFF---\nb\n',
  'crlf-quoted-unindent': 'a:\r\n  b: "x\r\ny"\r\nc: 1\r\n',
  'plain-lone-cr-inside': 'a: b\rc d\n',
  'astral-line-start': '\u{1F600}\n- \u{1F600}: x\n? \u{1F600}\n',
  'explicit-flow-key': '? [a]: b\n: c\n',
  'nested-flow-deep': '[[[[{a: [b, {c: d}]}]]]]\n',
  'tag-percent': 'a: !foo%2Gx 1\nb: !<unterminated 2\n',
  'block-scalar-keep-tabs': 'a: |+\n  x\n\t\n',
  'block-scalar-indent-zero': 'a: |0\n  x\n',
  'cr-end': 'a: 1\r',
  'map-value-chain': 'a: : b\n: : c\n',
  'anchor-own-line': '&a\nb: 1\n--- !t\n- x\n',
  'seq-props-own-line': '- &a\n  - b\n- !t\n  c\n',
  'comment-between-items': 'a:\n  - 1\n    # c\n  - 2\nb: 1\n  # x\n',
  'unicode-offsets-nested':
    '\u00e9:\n  \u00fc: [\u{1F600},\n    \u00e9]\n  "\u{1F600}": |\n    \u{1F600}\n    \u00e9\n',
};

export function parseArguments(argv) {
  const options = {
    show: defaultShown,
    corpus: defaultCorpus,
    goldens: defaultGoldens,
    hand: true,
    useGoldens: true,
    extra: [],
  };
  for (let index = 0; index < argv.length; index++) {
    const name = argv[index];
    const value = () => {
      if (!argv[index + 1] || argv[index + 1].startsWith('--')) throw new Error(`${name} needs a value`);
      return argv[++index];
    };
    const count = (minimum) => {
      const raw = value();
      const parsed = Number(raw);
      if (!/^\d+$/.test(raw) || !Number.isSafeInteger(parsed) || parsed < minimum)
        throw new Error(`${name} needs an integer of at least ${minimum}`);
      return parsed;
    };
    if (name === '--corpus') options.corpus = value();
    else if (name === '--goldens') options.goldens = value();
    else if (name === '--binary') options.binary = value();
    else if (name === '--files') options.files = value();
    else if (name === '--limit') options.limit = count(1);
    else if (name === '--show') options.show = count(0);
    else if (name === '--no-hand') options.hand = false;
    else if (name === '--no-goldens') options.useGoldens = false;
    else throw new Error(`unknown option ${name}`);
  }
  return options;
}

function collectYamlFiles(folder, found) {
  if (!fs.existsSync(folder)) return;
  for (const entry of fs.readdirSync(folder, { withFileTypes: true })) {
    if (entry.name === 'node_modules' || entry.name === '.git') continue;
    const full = path.join(folder, entry.name);
    if (entry.isDirectory()) collectYamlFiles(full, found);
    else if (entry.isFile() && /\.ya?ml$/i.test(entry.name)) found.push(full);
  }
}

/** Writes the YAML files of the goldens' `files` maps to `target` and returns their paths. */
function exportGoldenYaml(goldens, target) {
  const written = [];
  let counter = 0;
  const visit = (folder) => {
    if (!fs.existsSync(folder)) return;
    for (const entry of fs.readdirSync(folder, { withFileTypes: true })) {
      const full = path.join(folder, entry.name);
      if (entry.isDirectory()) visit(full);
      else if (entry.name.endsWith('.json')) {
        const golden = JSON.parse(fs.readFileSync(full, 'utf8'));
        if (!golden.files || typeof golden.files !== 'object') continue;
        for (const [name, content] of Object.entries(golden.files)) {
          if (!/\.ya?ml$/i.test(name) || typeof content !== 'string') continue;
          const file = path.join(target, `golden-${String(counter++).padStart(5, '0')}.yaml`);
          fs.writeFileSync(file, content);
          written.push(file);
        }
      }
    }
  };
  visit(path.join(goldens, 'goldens'));
  return written;
}

function ensureBinary(explicit, scratch) {
  if (explicit) return explicit;
  const go = goCommand();
  if (!go) throw new Error('Set LOADWISE_GO, install Go, or pass --binary <yaml-dump>.');
  const binary = path.join(scratch, process.platform === 'win32' ? 'yaml-dump.exe' : 'yaml-dump');
  const build = spawnSync(go, ['build', '-trimpath', '-o', binary, './cmd/yaml-dump'], {
    cwd: path.join(repositoryRoot, 'engine'),
    encoding: 'utf8',
    timeout: 1_500_000,
  });
  if (build.error) throw build.error;
  if (build.status !== 0) throw new Error(`building yaml-dump failed:\n${build.stdout}${build.stderr}`);
  return binary;
}

function canonicalToken(token) {
  const result = { type: token.type, offset: token.offset };
  if (!keyOrderDocumentless.has(token.type)) result.indent = token.indent;
  if (!collectionTypes.has(token.type)) result.source = token.source;
  if (token.type === 'error') result.message = token.message;
  if (token.type === 'document') result.start = token.start.map(canonicalToken);
  if (token.type === 'flow-collection') result.start = canonicalToken(token.start);
  if (token.value !== undefined) result.value = canonicalToken(token.value);
  if (token.end !== undefined) result.end = token.end.map(canonicalToken);
  if (token.type === 'block-scalar') result.props = token.props.map(canonicalToken);
  if (token.items !== undefined) result.items = token.items.map(canonicalItem);
  return result;
}

function canonicalItem(item) {
  const result = { start: item.start.map(canonicalToken) };
  if (item.explicitKey) result.explicitKey = true;
  if (item.key !== undefined) result.key = item.key === null ? null : canonicalToken(item.key);
  if (item.sep !== undefined) result.sep = item.sep.map(canonicalToken);
  if (item.value !== undefined) result.value = canonicalToken(item.value);
  return result;
}

function dumpWithNpm(source) {
  const lexemes = [...new Lexer().lex(source)];
  const counter = new LineCounter();
  const tokens = [...new Parser(counter.addNewLine).parse(source)].map(canonicalToken);
  return { lexemes, lineStarts: counter.lineStarts, tokens };
}

/** Path of the first difference between two JSON values, with both sides shortened. */
function firstDifference(left, right, where = '$') {
  if (left === right) return undefined;
  const bothObjects = left && right && typeof left === 'object' && typeof right === 'object';
  if (!bothObjects || Array.isArray(left) !== Array.isArray(right)) return { where, npm: left, go: right };
  if (Array.isArray(left)) {
    for (let index = 0; index < Math.max(left.length, right.length); index++) {
      const found = firstDifference(left[index], right[index], `${where}[${index}]`);
      if (found) return found;
    }
    return undefined;
  }
  const keys = Object.keys(left);
  const rightKeys = Object.keys(right);
  if (keys.length !== rightKeys.length || keys.some((key, index) => key !== rightKeys[index]))
    return { where: `${where} (keys)`, npm: keys.join(), go: rightKeys.join() };
  for (const key of keys) {
    const found = firstDifference(left[key], right[key], `${where}.${key}`);
    if (found) return found;
  }
  return undefined;
}

function shorten(value) {
  const text = typeof value === 'string' ? JSON.stringify(value) : (JSON.stringify(value) ?? 'undefined');
  return text.length > 160 ? `${text.slice(0, 160)}...` : text;
}

async function main() {
  const options = parseArguments(process.argv.slice(2));
  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), 'yaml-parity-'));
  try {
    return await runParity(options, scratch);
  } finally {
    fs.rmSync(scratch, { recursive: true, force: true });
  }
}

async function runParity(options, scratch) {
  const inputs = [];
  const corpusFiles = [];
  collectYamlFiles(options.corpus, corpusFiles);
  for (const file of corpusFiles) inputs.push({ group: 'corpus', label: file, file });
  if (options.useGoldens) {
    for (const file of exportGoldenYaml(options.goldens, scratch)) inputs.push({ group: 'golden', label: file, file });
  }
  if (options.hand) {
    for (const [name, text] of Object.entries(handInputs)) {
      const file = path.join(scratch, `hand-${name}.yaml`);
      fs.writeFileSync(file, text);
      inputs.push({ group: 'hand', label: name, file });
    }
  }
  if (options.files) {
    for (const line of fs.readFileSync(options.files, 'utf8').split(/\r?\n/)) {
      if (line) inputs.push({ group: 'files', label: line, file: line });
    }
  }
  if (options.limit) inputs.length = Math.min(inputs.length, options.limit);
  if (!inputs.length) throw new Error('No YAML inputs to compare');

  const binary = ensureBinary(options.binary, scratch);
  const listFile = path.join(scratch, 'list.txt');
  fs.writeFileSync(listFile, inputs.map((input) => input.file).join('\n'));
  const dumpFile = path.join(scratch, 'go-dump.jsonl');
  const run = spawnSync(binary, ['--list', listFile, '--out', dumpFile], { encoding: 'utf8', timeout: 3_000_000 });
  if (run.error) throw run.error;
  if (run.status !== 0) throw new Error(`yaml-dump failed (${run.status}): ${run.stderr}`);
  const reader = readline.createInterface({
    input: fs.createReadStream(dumpFile, { encoding: 'utf8' }),
    crlfDelay: Infinity,
  });
  const { totals, compared, differenceCount, differences } = await compareDumps(inputs, reader, options.show);
  for (const [group, counts] of Object.entries(totals)) {
    console.log(`${group}: compared ${counts.compared}, skipped ${counts.skipped}, different ${counts.different}`);
  }
  console.log(
    `token streams equal: ${compared - differenceCount} of ${compared} inputs (${differenceCount} differences)`,
  );
  for (const difference of differences) {
    console.log(`DIFF ${difference.input.group} ${difference.input.label} at ${difference.where}`);
    console.log(`  npm ${difference.npm}`);
    console.log(`  go  ${difference.go}`);
  }
  return differenceCount > 0 ? 1 : 0;
}

export async function compareDumps(inputs, reader, show) {
  const totals = {};
  const differences = [];
  let position = 0;
  for await (const line of reader) {
    const tab = line.indexOf('\t');
    const input = inputs[position++];
    if (!input || line.slice(0, tab) !== input.file)
      throw new Error(`yaml-dump answered out of order at ${position}: ${line.slice(0, 80)}`);
    const group = (totals[input.group] ??= { compared: 0, skipped: 0, different: 0 });
    const goDump = JSON.parse(line.slice(tab + 1));
    if (goDump.skipped) {
      if (goDump.skipped !== 'invalid utf-8') throw new Error(`yaml-dump skipped ${input.file}: ${goDump.skipped}`);
      group.skipped++;
      continue;
    }
    group.compared++;
    const npmDump = dumpWithNpm(fs.readFileSync(input.file, 'utf8'));
    if (JSON.stringify(npmDump) !== JSON.stringify(goDump)) {
      group.different++;
      if (differences.length < show) {
        const { where, npm, go } = firstDifference(npmDump, goDump);
        differences.push({ input, where, npm: shorten(npm), go: shorten(go) });
      }
    }
  }
  if (position !== inputs.length) throw new Error(`yaml-dump answered ${position} of ${inputs.length} inputs`);
  const compared = Object.values(totals).reduce((sum, counts) => sum + counts.compared, 0);
  if (!compared) throw new Error('No YAML inputs could be compared');
  const differenceCount = Object.values(totals).reduce((sum, counts) => sum + counts.different, 0);
  return { totals, compared, differenceCount, differences };
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) process.exitCode = await main();
