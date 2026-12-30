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
  const requests = locations.filter(hasAnchor).map(({ file, line, column }) => ({
    file: path.resolve(file),
    line,
    ...(isPosition(column) && { column }),
  }));
  if (!requests.length) return locations.map(() => undefined);
  const texts =
    options.texts &&
    Object.fromEntries(Object.entries(options.texts).map(([file, text]) => [path.resolve(file), text]));
  const { anchors } = syntaxOperation('anchors', { locations: requests, texts, independent: options.independent });
  // Only the first answer for a line includes its tokens, even if the same location object occurs again.
  if (requests.length === locations.length) return anchors;
  let next = 0;
  return locations.map((location) => (hasAnchor(location) ? anchors[next++] : undefined));
}

export { readAnchors };
export type { SourceLocation };
