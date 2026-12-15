// `--staged` and `--changed-since <ref>`: report only findings on lines a commit or branch changed.
// This module reads git output only; it never loads TypeScript, so an empty change set exits before
// the compiler loads.
import fs from 'node:fs';
import path from 'node:path';
import { isSourceInput } from '../analysis/source-inputs.js';
import { overlapsChangedRange, readChangedRanges, runGit } from '../../shared/changed-lines.js';
import { fileKey } from '../../shared/system/file-key.js';
import type { Finding } from '../../shared/types.js';
import type { LineRange } from '../../shared/types/changed-lines.js';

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
// line. Performance and security keep only findings on changed lines, so a file moved without edits
// is left out and an otherwise empty change set still exits before the compiler loads.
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

function collectProjectChangedLines(options: ChangeOptions, project: string | undefined): ChangedLines {
  if (project === undefined) return collectChangedLines(options);
  const target = path.resolve(project);
  const directory = fs.statSync(target, { throwIfNoEntry: false })?.isDirectory() ? target : path.dirname(target);
  // Workspace scans can include shared root files and referenced sibling packages.
  let repository: string | undefined;
  try {
    repository = path.resolve(directory, runGit(directory, ['rev-parse', '--show-cdup'], '--project').trim());
  } catch {
    // The diff reader supplies the CLI's contextual Git error.
  }
  return collectChangedLines(options, repository || directory);
}

// A finding is changed when its line range, or just its line, overlaps a changed range of its file.
function keepChangedFindings(findings: Finding[], changedLines: ChangedLines, directory = process.cwd()): Finding[] {
  return findings.filter((finding: Finding) => {
    if (finding.file === undefined || finding.line === undefined) return false;
    const ranges = changedLines.get(fileKey(path.resolve(directory, finding.file)));
    const lastLine = typeof finding.endLine === 'number' ? finding.endLine : finding.line;
    return ranges !== undefined && overlapsChangedRange(ranges, finding.line, lastLine);
  });
}

export type { ChangedLines };
export { collectChangedLines, collectProjectChangedLines, fileKey, keepChangedFindings };
