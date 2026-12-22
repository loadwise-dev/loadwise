// What a saved decision is matched by, read from source by the Go engine: the names of the declarations around a
// line, a fingerprint of its statement and its normalized tokens.
import path from 'node:path';
import { syntaxOperation } from '../system/syntax-engine.js';
import type { Anchor } from '../system/syntax-engine.js';

interface SourceLocation {
  /** An absolute path, or the key of its text in `texts`. */
  file: string;
  line?: number;
  column?: number;
}

const anchoredFile = /\.(?:[cm]?[jt]sx?|vue|svelte)$/i;
const isPosition = (value: number | undefined): value is number => Number.isInteger(value) && Number(value) > 0;

/**
 * One anchor per location, from one engine request. A location with no line or in a file without scripts has none,
 * and a report made of only those needs no engine.
 */
function readAnchors(
  locations: readonly SourceLocation[],
  options: { texts?: Record<string, string>; independent?: boolean } = {},
): (Anchor | undefined)[] {
  const anchors: (Anchor | undefined)[] = locations.map(() => undefined);
  const wanted: { index: number; location: SourceLocation & { line: number } }[] = [];
  locations.forEach(({ file, line, column }, index) => {
    if (!anchoredFile.test(file) || !isPosition(line)) return;
    wanted.push({ index, location: { file: path.resolve(file), line, ...(isPosition(column) && { column }) } });
  });
  if (!wanted.length) return anchors;
  const answer = syntaxOperation('anchors', { locations: wanted.map(({ location }) => location), ...options });
  wanted.forEach(({ index }, position) => (anchors[index] = answer.anchors[position]));
  return anchors;
}

export { readAnchors };
export type { SourceLocation };
