// Stable finding ids let an agent or a script name one finding across runs. The id hashes the rule,
// the file and the flagged line's text, never the line number, so it survives edits above the
// finding.
import fs from 'node:fs';
import path from 'node:path';
import { disambiguateFindingIds } from '../../shared/reporting/declared-finding-ids.js';
import { hashParts } from '../../shared/reporting/finding-id-hash.js';
import { relativePosix } from '../../shared/system/posix-path.js';
import type { Finding } from '../../shared/types.js';

// Finding files are relative to the scanned root.
type LineReader = (file: string, line: number) => string;

function createLineReader(root: string, files: Map<string, string[]>): LineReader {
  return function lineText(file, line) {
    const absolute = path.resolve(root, file);
    if (!files.has(absolute)) {
      let lines: string[] = [];
      try {
        lines = fs.readFileSync(absolute, 'utf8').split(/\r?\n/);
      } catch {
        // An unreadable file still gets an id from the rule and the path.
      }
      files.set(absolute, lines);
    }
    return (files.get(absolute)?.[line - 1] ?? '').trim();
  };
}

function baseFindingId(finding: Finding, root: string, lineText: LineReader): string {
  const file = finding.file ?? '';
  const relative = relativePosix(root, path.resolve(root, file));
  return hashParts([finding.ruleId, relative, lineText(file, finding.line ?? 0)]);
}

function assignFindingIds(findings: Finding[], root: string, sourceLines = new Map<string, string[]>()): Finding[] {
  const lineText = createLineReader(root, sourceLines);
  const bases = findings.map((finding: Finding) => baseFindingId(finding, root, lineText));
  return disambiguateFindingIds(findings, bases, ({ file }: Finding) =>
    file === undefined ? undefined : path.resolve(root, file),
  );
}

export { assignFindingIds };
