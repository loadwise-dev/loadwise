// The source anchors of a report's findings for a baseline: the normalized tokens of each flagged line, which its
// fingerprint hashes, and the fingerprint of its statement, the fallback for a rewrapped line.
import { readAnchors } from './anchors.js';
import type { SourceLocation } from './anchors.js';

// Component files have declaration names but no baseline lines.
const scriptFile = /\.[cm]?[jt]sx?$/i;

function baselineAnchors(locations: readonly Partial<SourceLocation>[]) {
  const anchors = readAnchors(
    locations.map(({ file = '', line, column }) => (scriptFile.test(file) ? { file, line, column } : { file })),
  );
  const lines = new Map<string, string>();
  locations.forEach(({ file, line }, index) => {
    const normalized = anchors[index]?.statementLine;
    if (normalized !== undefined) lines.set(file + '\0' + line, normalized);
  });
  return {
    normalizedLine: (file: string, line: number | undefined): string | undefined => lines.get(file + '\0' + line),
    /** The context fingerprint of the location at this position of the list. */
    context: (index: number): string | undefined => anchors[index]?.contextFingerprint,
  };
}

export { baselineAnchors };
