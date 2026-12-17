// Adds a line-content `code` hash to every corpus label whose line exists in the pinned checkout.
// Usage: node dist/scripts/backfill-label-hashes.js [--corpus <dir>] [--holdout-corpus <dir>]
import fs from 'node:fs';
import path from 'node:path';
import { packageRoot } from '../lib/shared/package-root.js';
import { gitHead } from './score-corpus-collect.js';
import { codeAtLine, createLineReader } from './score-corpus-label-code.js';

// Labels are written as one key per line, with `line` always followed by more keys.
const LINE_KEY_PATTERN = /^([ \t]*)"line":[ \t]*(\d+),([ \t]*)(\r?\n)/gm;

interface LabelEntry {
  file: string;
  line: number;
  code?: string;
}

/**
 * Inserts `"code"` after each `"line"` key by text, so formatting, line endings and key order stay
 * exactly as found. Returns undefined when the text does not hold one `line` key per label.
 */
export function addCodesToLabelText(
  text: string,
  labels: readonly LabelEntry[],
  codeFor: (label: LabelEntry) => string | undefined,
): { text: string; added: number } | undefined {
  const matches = [...text.matchAll(LINE_KEY_PATTERN)];
  if (matches.length !== labels.length) return undefined;
  let added = 0;
  let result = '';
  let cursor = 0;
  matches.forEach((match, index) => {
    const label = labels[index];
    const code = label.code === undefined ? codeFor(label) : undefined;
    const end = match.index + match[0].length;
    result += text.slice(cursor, end);
    cursor = end;
    if (code === undefined) return;
    const [, indent, , trailing, eol] = match;
    result += `${indent}"code": "${code}",${trailing}${eol}`;
    added++;
  });
  return { text: result + text.slice(cursor), added };
}

function backfillRepo(labelsDir: string, name: string, commit: string, checkoutDir: string): string {
  const labelFile = path.join(labelsDir, `${name}.json`);
  if (!fs.existsSync(labelFile)) return `${name}: no label file`;
  if (!fs.existsSync(checkoutDir)) return `${name}: skipped, no checkout at ${checkoutDir}`;
  const head = gitHead(checkoutDir);
  if (head !== commit) return `${name}: skipped, HEAD ${head ?? 'unavailable'} differs from pin ${commit}`;
  const text = fs.readFileSync(labelFile, 'utf8');
  const labels: LabelEntry[] = JSON.parse(text);
  const readLines = createLineReader(checkoutDir);
  const updated = addCodesToLabelText(text, labels, ({ file, line }) => codeAtLine(readLines(file), line));
  if (!updated) return `${name}: skipped, label file layout is not one "line" key per label`;
  if (updated.added) fs.writeFileSync(labelFile, updated.text);
  return `${name}: added ${updated.added} of ${labels.length}`;
}

function backfillSet(corpusRoot: string, checkoutsDir: string): string[] {
  const manifest: { repos: { name: string; commit: string }[] } = JSON.parse(
    fs.readFileSync(path.join(corpusRoot, 'manifest.json'), 'utf8'),
  );
  return manifest.repos.map(({ name, commit }) =>
    backfillRepo(path.join(corpusRoot, 'labels'), name, commit, path.join(checkoutsDir, name)),
  );
}

function optionValue(args: readonly string[], flag: string, fallback: string): string {
  const index = args.indexOf(flag);
  return index === -1 || !args[index + 1] ? fallback : path.resolve(args[index + 1]);
}

function main(args: readonly string[]): void {
  const sibling = (folder: string) => path.join(packageRoot, '..', folder);
  const corpusRoot = path.join(packageRoot, 'bench', 'corpus');
  const report = [
    ...backfillSet(corpusRoot, optionValue(args, '--corpus', sibling('loadwise-corpus'))).map((line) => `dev ${line}`),
    ...backfillSet(
      path.join(corpusRoot, 'holdout'),
      optionValue(args, '--holdout-corpus', sibling('loadwise-holdout-blind')),
    ).map((line) => `holdout ${line}`),
  ];
  console.log(report.join('\n'));
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) main(process.argv.slice(2));
