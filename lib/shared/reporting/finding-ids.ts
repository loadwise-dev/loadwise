// Stable finding ids let an agent or a script name one finding across runs. The id hashes the rule,
// the file and the flagged line's text, never the line number, so it survives edits above the
// finding.
import fs from 'node:fs';
import path from 'node:path';
import { hashParts } from './finding-id-hash.js';
import type { Finding } from '../types.js';
import { relativePosix } from '../system/posix-path.js';

type LineReader = (file: string, line: number | undefined) => string;
type FingerprintInput = Pick<Finding, 'file' | 'line' | 'ruleId'> & { target?: unknown };

/** Names the declarations around a line. declared-finding-ids.ts supplies the reader that parses source files. */
export type DeclarationPaths = (
  requestedLines: ReadonlyMap<string, ReadonlySet<number>>,
) => (absoluteFile: string, line: number | undefined) => readonly string[];

// SQL statements and database tables sit in no named declaration.
const noDeclarationPaths: DeclarationPaths = () => () => [];

function createLineReader(): LineReader {
  const files = new Map<string, string[]>();
  return function lineText(file, line) {
    if (line === undefined || line < 1) return '';
    const absolute = path.resolve(file);
    let lines = files.get(absolute);
    if (!lines) {
      try {
        lines = fs.readFileSync(absolute, 'utf8').split(/\r?\n/);
      } catch {
        // An unreadable file still gets an id from the rule and the path.
        lines = [];
      }
      files.set(absolute, lines);
    }
    return (lines[line - 1] ?? '').trim();
  };
}

function baseFindingId(finding: FingerprintInput, root: string, lineText: LineReader): string {
  // Live-database findings name a table instead of a source position.
  if (typeof finding.file !== 'string') return hashParts([finding.ruleId, String(finding.target ?? '')]);
  const relative = relativePosix(root, path.resolve(finding.file));
  return hashParts([finding.ruleId, relative, lineText(finding.file, finding.line)]);
}

// Identical findings on identical lines share a base hash. When the copies sit in differently named
// declarations, each id also hashes its declaration names, so it keeps naming the same copy when
// another copy is added above it. Copies the names cannot tell apart get -2, -3 and so on, in
// output order. A finding whose base is unique keeps the base as its id.
function disambiguateLineFindingIds(
  findings: Finding[],
  bases: readonly string[],
  absoluteFileOf: (finding: Finding) => string | undefined,
  declarationPaths: DeclarationPaths,
): Finding[] {
  const copies = new Map<string, number[]>();
  bases.forEach((base: string, index: number) => {
    const indexes = copies.get(base);
    if (indexes) indexes.push(index);
    else copies.set(base, [index]);
  });
  const requestedLines = new Map<string, Set<number>>();
  const filesByIndex = new Map<number, string>();
  for (const indexes of copies.values()) {
    if (indexes.length < 2) continue;
    for (const index of indexes) {
      const { line } = findings[index];
      const file = absoluteFileOf(findings[index]);
      if (file === undefined || line === undefined) continue;
      filesByIndex.set(index, file);
      const lines = requestedLines.get(file) ?? new Set<number>();
      lines.add(line);
      requestedLines.set(file, lines);
    }
  }
  const declarationPath = declarationPaths(requestedLines);
  const keys = [...bases];
  for (const [base, indexes] of copies) {
    if (indexes.length < 2) continue;
    const paths = indexes.map((index: number) => {
      const file = filesByIndex.get(index);
      return file === undefined ? [] : declarationPath(file, findings[index].line);
    });
    const pathTexts = paths.map((names: readonly string[]) => names.join('\0'));
    if (new Set(pathTexts).size < 2) continue;
    indexes.forEach((index: number, copy: number) => {
      keys[index] = hashParts([base, ...paths[copy]]);
    });
  }
  const seen = new Map<string, number>();
  findings.forEach((finding: Finding, index: number) => {
    const count = (seen.get(keys[index]) ?? 0) + 1;
    seen.set(keys[index], count);
    finding.id = count === 1 ? keys[index] : `${keys[index]}-${count}`;
  });
  return findings;
}

function assignLineFindingIds(
  findings: Finding[],
  root: string,
  declarationPaths: DeclarationPaths = noDeclarationPaths,
): Finding[] {
  const lineText = createLineReader();
  const bases = findings.map((finding: Finding) => {
    const base = baseFindingId(finding, root, lineText);
    return finding.fixSelectionKey === undefined ? base : hashParts([base, finding.fixSelectionKey]);
  });
  const absoluteFileOf = ({ file }: Finding) => (typeof file === 'string' ? path.resolve(file) : undefined);
  return disambiguateLineFindingIds(findings, bases, absoluteFileOf, declarationPaths);
}

// The ids without declaration names or collision suffixes, which baselines record.
function findingBaseIds(
  findings: readonly FingerprintInput[],
  root: string,
  normalizedLine?: (file: string, line: number | undefined) => string | undefined,
  rawLine: LineReader = createLineReader(),
): string[] {
  const lineText: LineReader = normalizedLine
    ? (file, line) => normalizedLine(file, line) ?? rawLine(file, line)
    : rawLine;
  return findings.map((finding) => baseFindingId(finding, root, lineText));
}

export { assignLineFindingIds, createLineReader, disambiguateLineFindingIds, findingBaseIds };
