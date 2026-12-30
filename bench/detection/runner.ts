// Per-rule detection quality: scans the bench/recall/cases/detection-* projects and reports, for
// each rule, expected hits, missed positives and false positives. High-impact rules print in their
// own table so an aggregate total cannot hide a regression in one of them.
// Usage: node dist/bench/detection/runner.js [--rule <id> ...] [--json] [--expected bench/detection/known-failures.json]

import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFile } from 'node:child_process';
import ts from 'typescript';
import { defaultTestTimeoutMilliseconds } from '../../scripts/test-timeout.js';
import type { Finding, Pillar } from '../../lib/shared/types.js';
import { packagePath } from '../../lib/shared/package-root.js';
import type { ScanReport } from '../../types/scan.js';
import { TEMPLATE_MARKER_EXTENSION, templateCommentRanges } from './template-markers.js';
import {
  type InventoryChange,
  type RuleCases,
  type RuleEntry,
  inventoryFile,
  readBaseline,
  readManifest,
} from './sources.js';

interface Marker {
  kind: 'expect' | 'clean';
  ruleId: string;
  project: string;
  file: string;
  line: number;
}

interface Location {
  project: string;
  file: string;
  line: number;
  message?: string;
}

interface RuleResult {
  ruleId: string;
  pillar: Pillar;
  highImpact: boolean;
  expected: number;
  hits: number;
  missed: Location[];
  negatives: number;
  falsePositives: Location[];
  cases: RuleCases;
}

const CASES_DIR = packagePath('bench/recall/cases');
const MANIFEST_DIRECTORY = packagePath('bench/detection');
const CLI_PATH = packagePath('dist/bin/loadwise.js');
const PILLAR_KEYS = {
  perf: 'performance',
  rel: 'reliability',
  maint: 'maintainability',
  sec: 'security',
  a11y: 'accessibility',
} as const satisfies Record<Pillar, string>;
const SOURCE_EXTENSION = /\.[cm]?[jt]sx?$/;
const DECLARATION_EXTENSION = /\.d\.[cm]?ts$/i;
// Performance scans components. Accessibility also counts standalone HTML pages.
const PERF_SOURCE_EXTENSION = /\.(?:[cm]?[jt]sx?|vue|svelte)$/;
const A11Y_SOURCE_EXTENSION = /\.(?:[cm]?[jt]sx?|vue|svelte|html?)$/;
const MARKER = /\b(expect|clean)(-next)?: ([a-z0-9-]+)/g;
// Same tolerance as the recall runner: a finding may anchor on the statement or its first argument line.
const LINE_TOLERANCE = 1;
// Match the recall runner's bound on simultaneous compiler processes and buffered output.
const MAX_CONCURRENT_SCANS = 4;
const SCAN_CONCURRENCY = Math.min(MAX_CONCURRENT_SCANS, Math.max(1, Math.floor(os.availableParallelism() / 2)));

interface Options {
  ruleIds: string[];
  json: boolean;
  expectedPath?: string;
}

function parseArgs(argv: readonly string[]): Options {
  const options: Options = { ruleIds: [], json: false };
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === '--json') options.json = true;
    else if (argv[i] === '--rule') {
      const ruleId = argv[++i];
      if (!ruleId || ruleId.startsWith('-')) throw new Error('--rule requires a rule ID.');
      options.ruleIds.push(ruleId);
    } else if (argv[i] === '--expected') {
      options.expectedPath = argv[++i];
      if (!options.expectedPath || options.expectedPath.startsWith('-'))
        throw new Error('--expected requires a file path.');
    } else throw new Error(`Unknown argument: ${argv[i]}`);
  }
  return options;
}

function failureKey(ruleId: string, location: Location): string {
  return `${ruleId} ${location.project}/${location.file}:${location.line}`;
}

function compareFailures(failures: readonly string[], known: ReadonlySet<string> | undefined, evaluated: Set<string>) {
  // A baseline entry can explain one reported failure. Extra findings at that location remain unexpected.
  const remaining = new Set(known);
  const unexpected = failures.filter((failure) => !remaining.delete(failure));
  const fixed = [...remaining].filter((failure) => evaluated.has(failure.split(' ')[1]));
  return { unexpected, fixed };
}

const CASE_KINDS: Marker['kind'][] = ['expect', 'clean'];

// A known failure that now passes must leave the baseline after a full run, the same ratchet as the
// inventory: a stale entry would excuse that case as "(known)" when it regresses later.
function detectionExitCode(
  unexpected: readonly string[],
  inventory: readonly unknown[],
  fixed: readonly string[],
  options: Options,
): number {
  const fullRun = options.ruleIds.length === 0;
  return unexpected.length || inventory.length || (fullRun && fixed.length) ? 1 : 0;
}

function inventoryChanges(
  results: RuleResult[],
  inventory: Record<string, RuleCases>,
  fullRun: boolean,
): InventoryChange[] {
  const changes: InventoryChange[] = [];
  const change = (ruleId: string, text: string, location?: string) =>
    changes.push({ ruleId, location, message: `INVENTORY ${ruleId}: ${text}` });
  for (const result of results) {
    const listed = inventory[result.ruleId];
    if (!listed) {
      change(result.ruleId, 'not in the baseline inventory.');
      continue;
    }
    for (const kind of CASE_KINDS) {
      const baselineCases = new Set(listed[kind]);
      const currentCases = new Set(result.cases[kind]);
      for (const added of currentCases)
        if (!baselineCases.has(added)) change(result.ruleId, `${kind} case ${added} is not in the baseline.`, added);
      for (const removed of baselineCases)
        if (!currentCases.has(removed)) change(result.ruleId, `baseline ${kind} case ${removed} is gone.`, removed);
    }
  }
  if (fullRun) {
    const evaluated = new Set(results.map((result) => result.ruleId));
    for (const ruleId of Object.keys(inventory))
      if (!evaluated.has(ruleId)) change(ruleId, 'in the baseline inventory but in no manifest.');
  }
  return changes;
}

function sourceFiles(projectDir: string, ...extensions: RegExp[]): string[] {
  return fs
    .readdirSync(projectDir, { recursive: true, withFileTypes: true })
    .filter(
      (entry) =>
        entry.isFile() &&
        !DECLARATION_EXTENSION.test(entry.name) &&
        extensions.some((extension) => extension.test(entry.name)),
    )
    .map((entry) => path.relative(projectDir, path.join(entry.parentPath, entry.name)).split(path.sep).join('/'))
    .filter((file) => !file.split('/').includes('node_modules'))
    .sort();
}

interface TextRange {
  pos: number;
  end: number;
}

// Every comment in a script, read from the trivia around each token, so marker-shaped text in a string,
// template or JSX text is fixture code rather than a case.
function scriptCommentRanges(file: string, text: string, offset = 0): TextRange[] {
  const sourceFile = ts.createSourceFile(file, text, ts.ScriptTarget.Latest);
  const ranges = new Map<number, TextRange>();
  const visit = (node: ts.Node): void => {
    const children = node.getChildren(sourceFile);
    if (!children.length && node.kind !== ts.SyntaxKind.JsxText) {
      // Trailing ranges hold the comments on the previous token's line; leading ranges hold the rest.
      for (const { pos, end } of [
        ...(ts.getTrailingCommentRanges(text, node.pos) ?? []),
        ...(ts.getLeadingCommentRanges(text, node.pos) ?? []),
      ])
        ranges.set(pos, { pos: pos + offset, end: end + offset });
    }
    children.forEach(visit);
  };
  visit(sourceFile);
  return [...ranges.values()];
}

// `svelte:head` and `svelte:window` are one tag name, closed by `</svelte:head>`.
const TAG_NAME = /^<([A-Za-z][\w:.-]*)/;
// One attribute of an opening tag, with its quoted or bare value, so text inside another value is never read as `lang`.
const ATTRIBUTE = /([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
const SCRIPT_LANGUAGES = new Set(['ts', 'tsx', 'js', 'jsx']);
const TEMPLATE_LANGUAGES = new Set(['html']);
// The end of an HTML comment; HTML also closes a comment at `--!>`.
const COMMENT_CLOSE = /--!?>/g;
const TAG_BOUNDARY = /[\s/>]/;
// Template elements whose content is raw text, where comment-shaped text is not a comment.
const RAW_TEXT_ELEMENTS = new Set(['script', 'style', 'textarea', 'title']);
const HTML_RAW_TEXT_ELEMENTS = new Set([...RAW_TEXT_ELEMENTS, 'iframe', 'xmp', 'noembed', 'noframes', 'noscript']);

// Skip JavaScript strings, comments, object literals and template substitutions inside a Svelte expression.
function svelteExpressionEnd(scanner: ts.Scanner, start: number): number {
  scanner.resetTokenState(start + 1);
  const nested: ts.SyntaxKind[] = [];
  for (let token = scanner.scan(); token !== ts.SyntaxKind.EndOfFileToken; token = scanner.scan()) {
    if (token === ts.SyntaxKind.OpenBraceToken || token === ts.SyntaxKind.TemplateHead) nested.push(token);
    else if (token === ts.SyntaxKind.CloseBraceToken) {
      const opening = nested.pop();
      if (opening === undefined) return scanner.getTextPos();
      if (opening === ts.SyntaxKind.TemplateHead && scanner.reScanTemplateToken(false) === ts.SyntaxKind.TemplateMiddle)
        nested.push(opening);
    }
  }
  return -1;
}

// The index past the tag's closing `>`, or -1 when it never closes.
function openingTagEnd(text: string, tagStart: number, svelte?: ts.Scanner): number {
  let quote = '';
  let index = tagStart;
  while (index < text.length) {
    const character = text[index];
    if (quote) {
      if (character === quote) quote = '';
    } else if (character === '"' || character === "'") quote = character;
    else if (character === '{' && svelte) {
      const end = svelteExpressionEnd(svelte, index);
      if (end < 0) return -1;
      index = end;
      continue;
    } else if (character === '>') return index + 1;
    index++;
  }
  return -1;
}

// One forward pass over a page or component, so malformed input cannot make it quadratic. Markers come from HTML
// comments at the top level and in the template's markup (not inside a tag, an interpolation or a raw-text
// element) and from the comments of each script block, parsed in its declared language. Style and custom
// blocks hold no markers. Unterminated syntax fails the run rather than silently dropping markers.
function markupCommentRanges(file: string, text: string): TextRange[] {
  const standalone = /\.html?$/.test(file);
  const svelte = file.endsWith('.svelte')
    ? ts.createScanner(ts.ScriptTarget.Latest, true, ts.LanguageVariant.Standard, text)
    : undefined;
  const vue = file.endsWith('.vue');
  const rawTextElements = standalone ? HTML_RAW_TEXT_ELEMENTS : RAW_TEXT_ELEMENTS;
  // Unicode case folding can change string length and invalidate source offsets.
  const lowerText = text.replaceAll(/[A-Z]/g, (letter) => letter.toLowerCase());
  const fail = (reason: string) => new Error(`Cannot read markers from ${file}: ${reason}.`);
  const commentEnd = (start: number) => {
    COMMENT_CLOSE.lastIndex = start + 4;
    const close = COMMENT_CLOSE.exec(text);
    if (!close) throw fail('unterminated HTML comment');
    return close.index + close[0].length;
  };
  const isTagBoundary = (position: number) => TAG_BOUNDARY.test(text[position] ?? '');
  // The block's declared `lang`, or the default when absent; a language the reader cannot parse fails the run.
  const blockLanguage = (openingTag: string, supported: ReadonlySet<string>, fallback: string) => {
    for (const [, name, ...values] of openingTag.slice(1).matchAll(ATTRIBUTE)) {
      if (name.toLowerCase() !== 'lang') continue;
      const language = (values.find((value) => value !== undefined) ?? '').toLowerCase();
      if (!supported.has(language)) throw fail(`unsupported lang="${language}"`);
      return language;
    }
    return fallback;
  };
  const openingEnd = (start: number) => {
    const end = openingTagEnd(text, start, svelte);
    if (end === -1) throw fail('unterminated tag');
    return end;
  };
  const closingTag = (name: string, from: number) => {
    for (let start = lowerText.indexOf(`</${name}`, from); start !== -1;) {
      if (isTagBoundary(start + name.length + 2)) {
        const close = text.indexOf('>', start);
        if (close === -1) break;
        return { start, end: close + 1 };
      }
      start = lowerText.indexOf(`</${name}`, start + 1);
    }
    throw fail(`unterminated <${name}>`);
  };
  const ranges: TextRange[] = [];
  const readScript = (start: number, end: number, close: number) => {
    const language = blockLanguage(text.slice(start, end), SCRIPT_LANGUAGES, 'ts');
    ranges.push(...scriptCommentRanges(`script.${language}`, text.slice(end, close), end));
  };
  const readMarkup = (from: number): number => {
    const markup = standalone ? /</g : svelte ? /<|\{/g : /<|\{\{/g;
    let depth = vue ? 1 : 0;
    for (markup.lastIndex = from; ;) {
      const match = markup.exec(text);
      if (!match) {
        if (depth) throw fail('unterminated <template>');
        return text.length;
      }
      const start = match.index;
      if (match[0] === '{' && svelte) {
        const end = svelteExpressionEnd(svelte, start);
        if (end === -1) throw fail('unterminated interpolation');
        markup.lastIndex = end;
      } else if (match[0] === '{{') {
        const close = text.indexOf('}}', start + 2);
        if (close === -1) throw fail('unterminated interpolation');
        markup.lastIndex = close + 2;
      } else if (text.startsWith('<!--', start)) {
        markup.lastIndex = commentEnd(start);
        ranges.push({ pos: start, end: markup.lastIndex });
      } else if (lowerText.startsWith('</template', start) && isTagBoundary(start + 10)) {
        markup.lastIndex = closingTag('template', start).end;
        if (depth === 0) throw fail('unexpected </template>');
        if (--depth === 0 && vue) return markup.lastIndex;
      } else {
        const name = TAG_NAME.exec(text.slice(start, start + 64))?.[1].toLowerCase();
        if (!name) continue;
        const end = openingEnd(start);
        const selfClosing = !standalone && text[end - 2] === '/';
        if (name === 'template' && !selfClosing) depth++;
        markup.lastIndex = end;
        if (rawTextElements.has(name) && !selfClosing) {
          const block = closingTag(name, end);
          if (svelte && name === 'script') readScript(start, end, block.start);
          markup.lastIndex = block.end;
        }
      }
    }
  };
  if (!vue) {
    readMarkup(0);
    return ranges;
  }
  for (let start = text.indexOf('<'); start !== -1;) {
    let next = start + 1;
    const name = TAG_NAME.exec(text.slice(start, start + 64))?.[1].toLowerCase();
    if (text.startsWith('<!--', start)) {
      next = commentEnd(start);
      ranges.push({ pos: start, end: next });
    } else if (name) {
      const end = openingEnd(start);
      if (text[end - 2] === '/') next = end;
      else if (name === 'template') {
        blockLanguage(text.slice(start, end), TEMPLATE_LANGUAGES, 'html');
        next = readMarkup(end);
      } else {
        const block = closingTag(name, end);
        if (name === 'script') readScript(start, end, block.start);
        next = block.end;
      }
    }
    start = text.indexOf('<', next);
  }
  return ranges;
}

function markersInSource(project: string, file: string, text: string): Marker[] {
  const ranges = /\.(?:vue|svelte|html?)$/.test(file)
    ? markupCommentRanges(file, text)
    : (templateCommentRanges(path.posix.join(project, file), text) ?? scriptCommentRanges(file, text));
  const markers: Marker[] = [];
  // Comment ranges and their matches are in source order. Count each intervening newline once.
  let line = 1;
  let cursor = 0;
  for (const range of ranges) {
    for (const match of text.slice(range.pos, range.end).matchAll(MARKER)) {
      const [, kind, next, ruleId] = match;
      for (; cursor < range.pos + match.index; cursor++) {
        if (text[cursor] === '\n') line++;
      }
      markers.push({
        kind: kind === 'expect' ? 'expect' : 'clean',
        ruleId,
        project,
        file,
        line: next ? line + 1 : line,
      });
    }
  }
  return markers;
}

function readMarkers(project: string): Marker[] {
  const projectDir = path.join(CASES_DIR, project);
  const markerFiles = sourceFiles(projectDir, A11Y_SOURCE_EXTENSION, TEMPLATE_MARKER_EXTENSION);
  return markerFiles.flatMap((file) =>
    markersInSource(project, file, fs.readFileSync(path.join(projectDir, file), 'utf8')),
  );
}

// Inventory and failure keys are locations, so a second marker of one rule at the same location would change
// the scored case count without any inventory or failure change. Reject it instead.
function assertUniqueMarkers(markers: Marker[]): void {
  const seen = new Set<string>();
  for (const { ruleId, project, file, line } of markers) {
    const location = `${ruleId} ${project}/${file}:${line}`;
    if (seen.has(location)) throw new Error(`Duplicate marker for ${location}.`);
    seen.add(location);
  }
}

interface CheckerReport {
  findings?: Finding[];
  scannedFiles?: number;
  sourceScannedFiles?: number;
  skippedFiles?: number | unknown[];
  skippedRules?: readonly string[];
  partialRules?: readonly string[];
}

type CombinedReport = Partial<Record<(typeof PILLAR_KEYS)[Pillar], CheckerReport | null>> &
  Pick<ScanReport, '_coverage'>;

function sourceFileCount(projectDir: string, pillar: Pillar): number {
  const extension =
    pillar === 'a11y' ? A11Y_SOURCE_EXTENSION : pillar === 'perf' ? PERF_SOURCE_EXTENSION : SOURCE_EXTENSION;
  return sourceFiles(projectDir, extension).length;
}

function pillarFindings(
  project: string,
  pillar: Pillar,
  output: CombinedReport,
  ruleIds: ReadonlySet<string> = new Set(),
): Finding[] {
  const projectDir = path.join(CASES_DIR, project);
  const incomplete = `Incomplete scan for ${project} (${pillar})`;
  const key = PILLAR_KEYS[pillar];
  if (output._coverage?.[key]?.status === 'incomplete')
    throw new Error(`${incomplete}: checker reported incomplete coverage.`);
  const report = output[key];
  if (!report || !Array.isArray(report.findings)) throw new Error(`${incomplete}: missing checker findings.`);
  for (const ruleId of ruleIds) {
    if (report.skippedRules?.includes(ruleId) || report.partialRules?.includes(ruleId))
      throw new Error(`${incomplete}: incomplete coverage for ${ruleId}.`);
  }
  for (const { ruleId, line } of report.findings) {
    if (ruleIds.has(ruleId) && line !== undefined && (!Number.isSafeInteger(line) || line < 1))
      throw new Error(`${incomplete}: invalid finding line for ${ruleId}.`);
  }
  const expectedFiles = sourceFileCount(projectDir, pillar);
  // The security total also counts auxiliary files (CI, IaC, configs); compare its source-only count.
  const scannedFiles = pillar === 'sec' ? (report.sourceScannedFiles ?? report.scannedFiles) : report.scannedFiles;
  if (scannedFiles !== expectedFiles)
    throw new Error(`${incomplete}: expected ${expectedFiles} source files; scanned ${scannedFiles}.`);
  const skipped = Array.isArray(report.skippedFiles) ? report.skippedFiles.length : report.skippedFiles;
  if (skipped) throw new Error(`${incomplete}: checker reported skipped files.`);
  return report.findings;
}

// One CLI run per project covers every pillar its rules need, so no project starts the CLI twice.
function scanProject(project: string, rulesByPillar: Map<Pillar, Set<string>>): Promise<[Pillar, Finding[]][]> {
  const projectDir = path.join(CASES_DIR, project);
  const pillars = [...rulesByPillar.keys()];
  const args = [CLI_PATH, 'check', projectDir, '--only', pillars.join(','), '--json', '--include-contextual'];
  return new Promise((resolve, reject) => {
    execFile(
      process.execPath,
      args,
      {
        cwd: projectDir,
        encoding: 'utf8',
        maxBuffer: 64 * 1024 * 1024,
        timeout: defaultTestTimeoutMilliseconds,
        windowsHide: true,
      },
      (error, stdout, stderr) => {
        // Exit code 1 only means the scan reported findings.
        if (error && (error.killed || error.code !== 1)) {
          reject(new Error(`Incomplete scan for ${project}: ${stderr.trim() || error.message}`));
          return;
        }
        try {
          const output = JSON.parse(stdout);
          resolve(
            pillars.map((pillar) => [pillar, pillarFindings(project, pillar, output, rulesByPillar.get(pillar))]),
          );
        } catch (parseError) {
          reject(parseError);
        }
      },
    );
  });
}

async function scanProjects(rulesByProject: Map<string, Map<Pillar, Set<string>>>): Promise<Map<string, Finding[]>> {
  const findings = new Map<string, Finding[]>();
  const queue = [...rulesByProject];
  const scanNext = async (): Promise<void> => {
    for (let entry = queue.shift(); entry; entry = queue.shift()) {
      const [project, rulesByPillar] = entry;
      for (const [pillar, found] of await scanProject(project, rulesByPillar))
        findings.set(`${project}\0${pillar}`, found);
    }
  };
  await Promise.all(Array.from({ length: Math.min(SCAN_CONCURRENCY, queue.length) }, scanNext));
  return findings;
}

function evaluateRule(rule: RuleEntry, markers: Marker[], findings: Map<string, Finding[]>): RuleResult {
  const ruleMarkers = markers.filter((marker) => marker.ruleId === rule.ruleId);
  const expects = ruleMarkers.filter((marker) => marker.kind === 'expect');
  if (!expects.length) throw new Error(`Rule ${rule.ruleId} has no expect markers.`);
  const ruleFindings: Location[] = rule.projects.flatMap((project) =>
    (findings.get(`${project}\0${rule.pillar}`) ?? []).flatMap(({ ruleId, file, line, message }) =>
      ruleId === rule.ruleId && file && line ? [{ project, file: file.replaceAll('\\', '/'), line, message }] : [],
    ),
  );
  const distance = (location: Location, marker: Marker) =>
    location.project === marker.project && location.file === marker.file
      ? Math.abs(location.line - marker.line)
      : Infinity;
  const closest = (location: Location, kind: Marker['kind']) =>
    Math.min(...ruleMarkers.filter((marker) => marker.kind === kind).map((marker) => distance(location, marker)));
  // A finding at least as close to a clean look-alike as to every expect marker is a false positive, so a
  // neighbouring positive cannot absorb it.
  const candidates = ruleFindings.filter((location) => closest(location, 'expect') < closest(location, 'clean'));
  const reachable = new Map(
    candidates.map((location) => [
      location,
      expects
        .filter((marker) => distance(location, marker) <= LINE_TOLERANCE)
        .sort((left, right) => distance(location, left) - distance(location, right)),
    ]),
  );
  // Maximum one-to-one matching by augmenting paths, closest marker first: one finding never counts as two
  // hits, and an early pairing never blocks a complete match that reassigning it would find.
  const findingByMarker = new Map<Marker, Location>();
  const assign = (location: Location, visited: Set<Marker>): boolean => {
    for (const marker of reachable.get(location) ?? []) {
      if (visited.has(marker)) continue;
      visited.add(marker);
      const holder = findingByMarker.get(marker);
      if (!holder || assign(holder, visited)) {
        findingByMarker.set(marker, location);
        return true;
      }
    }
    return false;
  };
  for (const location of candidates) assign(location, new Set());
  const matchedFindings = new Set(findingByMarker.values());
  const missed = expects.filter((marker) => !findingByMarker.has(marker));
  const falsePositives = ruleFindings.filter((location) => !matchedFindings.has(location));
  const caseList = (kind: Marker['kind']) =>
    ruleMarkers
      .filter((marker) => marker.kind === kind)
      .map(({ project, file, line }) => `${project}/${file}:${line}`)
      .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return {
    ruleId: rule.ruleId,
    pillar: rule.pillar,
    highImpact: rule.highImpact === true,
    expected: expects.length,
    hits: expects.length - missed.length,
    missed: missed.map(({ project, file, line }) => ({ project, file, line })),
    negatives: ruleMarkers.length - expects.length,
    falsePositives,
    cases: { expect: caseList('expect'), clean: caseList('clean') },
  };
}

function printTable(title: string, results: RuleResult[]): void {
  if (!results.length) return;
  console.log(`\n${title}`);
  const ruleWidth = Math.max(...results.map((result) => result.ruleId.length)) + 2;
  console.log(
    'rule'.padEnd(ruleWidth) + 'TP'.padStart(5) + 'missed'.padStart(8) + 'FP'.padStart(5) + 'negatives'.padStart(11),
  );
  for (const result of results) {
    console.log(
      result.ruleId.padEnd(ruleWidth) +
        `${result.hits}/${result.expected}`.padStart(5) +
        String(result.missed.length).padStart(8) +
        String(result.falsePositives.length).padStart(5) +
        String(result.negatives).padStart(11),
    );
  }
}

interface CheckerSummary {
  checker: string;
  truePositives: number;
  missed: number;
  falsePositives: number;
  recall: number | null;
  precision: number | null;
}

// AGENTS.md asks for every rule under this labelled precision to be inspected; the report names them.
const PRECISION_FLOOR = 0.8;
const ratio = (part: number, whole: number) => (whole ? Math.round((part / whole) * 1000) / 1000 : null);

function summarizeCheckers(results: RuleResult[]): CheckerSummary[] {
  return [...new Set(results.map((result) => result.pillar))].map((pillar) => {
    const checkerResults = results.filter((result) => result.pillar === pillar);
    const truePositives = checkerResults.reduce((sum, result) => sum + result.hits, 0);
    const missed = checkerResults.reduce((sum, result) => sum + result.missed.length, 0);
    const falsePositives = checkerResults.reduce((sum, result) => sum + result.falsePositives.length, 0);
    return {
      checker: PILLAR_KEYS[pillar],
      truePositives,
      missed,
      falsePositives,
      recall: ratio(truePositives, truePositives + missed),
      precision: ratio(truePositives, truePositives + falsePositives),
    };
  });
}

function printCheckers(summaries: CheckerSummary[]): void {
  console.log('\nCheckers');
  const width = Math.max(...summaries.map((summary) => summary.checker.length)) + 2;
  console.log(
    'checker'.padEnd(width) +
      'TP'.padStart(5) +
      'missed'.padStart(8) +
      'FP'.padStart(5) +
      'recall'.padStart(8) +
      'precision'.padStart(11),
  );
  for (const summary of summaries) {
    console.log(
      summary.checker.padEnd(width) +
        String(summary.truePositives).padStart(5) +
        String(summary.missed).padStart(8) +
        String(summary.falsePositives).padStart(5) +
        (summary.recall?.toFixed(3) ?? '-').padStart(8) +
        (summary.precision?.toFixed(3) ?? '-').padStart(11),
    );
  }
}

function selectDetectionCases(manifest: RuleEntry[], ruleIds: readonly string[]) {
  const owners = new Map(manifest.map((rule) => [rule.ruleId, rule]));
  const requested = new Set(ruleIds);
  for (const ruleId of requested) {
    if (!owners.has(ruleId)) throw new Error(`Unknown detection rule: ${ruleId}.`);
  }
  const rules = requested.size ? manifest.filter((rule) => requested.has(rule.ruleId)) : manifest;
  const projects = [...new Set(rules.flatMap((rule) => rule.projects))];
  const markers = projects.flatMap(readMarkers);
  assertUniqueMarkers(markers);
  // A selected project can also hold markers owned by another rule in the manifest.
  for (const marker of markers) {
    const owner = owners.get(marker.ruleId);
    if (!owner?.projects.includes(marker.project))
      throw new Error(`Marker for unlisted rule ${marker.ruleId} in ${marker.project}/${marker.file}:${marker.line}.`);
  }
  return { rules, markers };
}

async function main(argv: readonly string[]): Promise<number> {
  const options = parseArgs(argv);
  const { rules, markers } = selectDetectionCases(readManifest(MANIFEST_DIRECTORY), options.ruleIds);
  const rulesByProject = new Map<string, Map<Pillar, Set<string>>>();
  for (const rule of rules) {
    for (const project of rule.projects) {
      const byPillar = rulesByProject.get(project) ?? new Map<Pillar, Set<string>>();
      byPillar.set(rule.pillar, (byPillar.get(rule.pillar) ?? new Set<string>()).add(rule.ruleId));
      rulesByProject.set(project, byPillar);
    }
  }
  const baseline = options.expectedPath ? readBaseline(options.expectedPath) : undefined;
  const known = baseline?.failures;
  const findings = await scanProjects(rulesByProject);
  const results = rules.map((rule) => evaluateRule(rule, markers, findings));
  const failing = results.filter((result) => result.missed.length || result.falsePositives.length);
  const failures = results.flatMap((result) => [
    ...result.missed.map((miss) => `MISS ${failureKey(result.ruleId, miss)}`),
    ...result.falsePositives.map((falsePositive) => `FP ${failureKey(result.ruleId, falsePositive)}`),
  ]);
  const evaluated = new Set(rules.map((rule) => rule.ruleId));
  const { unexpected, fixed } = compareFailures(failures, known, evaluated);
  const inventory = baseline ? inventoryChanges(results, baseline.inventory, !options.ruleIds.length) : [];
  const checkers = summarizeCheckers(results);
  const belowFloor = results
    .map((result) => ({
      ruleId: result.ruleId,
      precision: ratio(result.hits, result.hits + result.falsePositives.length),
    }))
    .filter(
      (rule): rule is { ruleId: string; precision: number } =>
        rule.precision !== null && rule.precision < PRECISION_FLOOR,
    );
  const caseCount = results.reduce((sum, result) => sum + result.expected + result.negatives, 0);
  const comparisonSet = `${rules.length} rules, ${rulesByProject.size} projects, ${caseCount} cases`;

  if (options.json) {
    console.log(
      JSON.stringify(
        {
          comparisonSet,
          checkers,
          belowFloor,
          results,
          failingRules: failing.map((result) => result.ruleId),
          unexpected,
          fixed,
          inventory: inventory.map((change) => change.message),
        },
        null,
        2,
      ),
    );
  } else {
    console.log(`Comparison set: ${comparisonSet}.`);
    printCheckers(checkers);
    printTable(
      'High-impact rules',
      results.filter((result) => result.highImpact),
    );
    printTable(
      'Other rules',
      results.filter((result) => !result.highImpact),
    );
    const remaining = new Set(known);
    const mark = (failure: string) => (remaining.delete(failure) ? ' (known)' : '');
    for (const result of failing) {
      for (const miss of result.missed) {
        const failure = `MISS ${failureKey(result.ruleId, miss)}`;
        console.log(`${failure}${mark(failure)}`);
      }
      for (const falsePositive of result.falsePositives) {
        const failure = `FP ${failureKey(result.ruleId, falsePositive)}`;
        console.log(`${failure}${mark(failure)} ${falsePositive.message ?? ''}`.trimEnd());
      }
    }
    if (baseline) {
      for (const failure of fixed)
        console.log(`FIXED ${failure}: remove it from ${baseline.failureSources.get(failure)}.`);
      for (const change of inventory)
        console.log(`${change.message} Update the inventory in ${inventoryFile(baseline, change)}.`);
    }
    for (const rule of belowFloor)
      console.log(`BELOW FLOOR ${rule.ruleId}: precision ${rule.precision.toFixed(3)} < ${PRECISION_FLOOR}.`);
    const totals = results.reduce(
      (sum, result) => ({
        hits: sum.hits + result.hits,
        expected: sum.expected + result.expected,
        falsePositives: sum.falsePositives + result.falsePositives.length,
      }),
      { hits: 0, expected: 0, falsePositives: 0 },
    );
    console.log(`\nTotal: ${totals.hits}/${totals.expected} expected hits, ${totals.falsePositives} false positives.`);
    if (known)
      console.log(
        `${unexpected.length} unexpected, ${failures.length - unexpected.length} known, ${fixed.length} fixed.`,
      );
  }
  return detectionExitCode(unexpected, inventory, fixed, options);
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  main(process.argv.slice(2)).then(
    (exitCode) => {
      process.exitCode = exitCode;
    },
    (error: unknown) => {
      console.error(error instanceof Error ? error.message : String(error));
      process.exitCode = 2;
    },
  );
}
export {
  assertUniqueMarkers,
  compareFailures,
  detectionExitCode,
  inventoryChanges,
  main,
  markersInSource,
  parseArgs,
  pillarFindings,
  ratio,
  selectDetectionCases,
  sourceFileCount,
};
