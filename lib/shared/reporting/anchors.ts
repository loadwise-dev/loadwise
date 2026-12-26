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
const hasAnchor = (location: SourceLocation): location is SourceLocation & { line: number } =>
  anchoredFile.test(location.file) && isPosition(location.line);

/**
 * One anchor per location, from one engine request. A location with no line or in a file without scripts has none,
 * and a report made of only those needs no engine.
 */
function readAnchors(
  locations: readonly SourceLocation[],
  options: { texts?: Record<string, string>; independent?: boolean } = {},
): (Anchor | undefined)[] {
  const wanted = locations.filter(hasAnchor);
  const requests = wanted.map(({ file, line, column }) => ({
    file: path.resolve(file),
    line,
    ...(isPosition(column) && { column }),
  }));
  const answers = requests.length ? syntaxOperation('anchors', { locations: requests, ...options }).anchors : [];
  const anchorOf = new Map<SourceLocation, Anchor | undefined>(
    wanted.map((location, position) => [location, answers[position]]),
  );
  return locations.map((location) => anchorOf.get(location));
}

export { readAnchors };
export type { SourceLocation };
