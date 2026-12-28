// `--staged` and `--changed-since <ref>`: report only findings on lines a commit or branch changed.
// This module reads git output only.
import path from 'node:path';
import { isSourceInput } from '../system/source-input.js';
import { readChangedRanges } from '../changed-lines.js';
import { fileKey } from '../system/file-key.js';
import type { LineRange } from '../types/changed-lines.js';

const sourceSuffixes = ['ts', 'tsx', 'mts', 'cts', 'js', 'jsx', 'mjs', 'cjs', 'prisma', 'vue', 'svelte'];
const sourcePathspecs = sourceSuffixes.map((suffix) => `:(icase)*.${suffix}`);
/** Resolved file key to its changed new-side line ranges. */
type ChangedLines = Map<string, LineRange[]>;

interface ChangeOptions {
  staged?: boolean;
  ref?: string;
  allFiles?: boolean;
}

// Returns Map<fileKey, [start, end][]> for source files only, or for every file with allFiles (the
// security checker also reads env, Dockerfile and compose files); an untracked file maps to every
// line. A file moved without edits has no changed line, so it is left out.
function collectChangedLines(
  { staged = false, ref, allFiles = false }: ChangeOptions = {},
  directory = process.cwd(),
): ChangedLines {
  const pathspecs = allFiles ? ['.'] : sourcePathspecs;
  const changes = readChangedRanges(directory, { staged, since: ref }, { pathspecs, keepUnchangedRenames: false });
  const changed: ChangedLines = new Map();
  for (const [file, ranges] of changes) {
    const key = fileKey(path.join(directory, file));
    if (allFiles || isSourceInput(key) || /\.(?:prisma|vue|svelte)$/i.test(key)) changed.set(key, ranges);
  }
  return changed;
}

export type { ChangedLines };
export { collectChangedLines, fileKey };
