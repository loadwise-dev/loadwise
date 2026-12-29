// How an applied fix reads in the project: a one-line comment above the fixed statement says why it changed, and the
// project's own Prettier reformats only the changed lines. Prettier's API is asynchronous while the fix paths are
// not, so formatting runs once per fix run in a child process started from this file.
import { existsSync, lstatSync, readFileSync, realpathSync } from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import { packagePath } from '../package-root.js';
import { pillarOfRule, rulesByPillar } from '../rule-registry.js';
import { readFixText } from './read-fix-text.js';
import { withTargetClaim } from './project-file-access.js';
import { writeResolvedFileAtomic } from '../system/atomic-write.js';
import { isPathInside, isPathInsideOrEqual } from '../system/path-inside.js';
import { introducedSyntaxError } from './fix-safety.js';
import { createWhyCommentTools, formatComment, withoutComment } from './fix-presentation-comments.js';
import {
  formatInChild,
  formatRanges,
  missingPrettierNote,
  projectBoundary,
  scriptFile,
  withinProject,
} from './fix-presentation-prettier.js';
import {
  followSteps,
  ownedHunks,
  rangesOf,
  replaceRows,
  segmentsOf,
  splitRows,
  styleRegions,
} from './fix-presentation-rows.js';
import { matchFileStyles } from './fix-presentation-style.js';
import type { Finding, FindingFix, FixChange } from '../types.js';
import type {
  FormatFile,
  FormatRequest,
  Owner,
  PrettierApi,
  RowSegment,
  RuleDescriptions,
  WriteTracker,
  WrittenChange,
} from '../types/fix-presentation.js';
import type { FormattedHunk, FormattedUpdates, HunkedFileUpdate } from '../types/fix-run.js';

const presentationScript = packagePath('dist/lib/shared/fix/fix-presentation.js');

function checkerFor(ruleId: string): RuleDescriptions | undefined {
  const pillar = pillarOfRule(ruleId);
  return pillar && rulesByPillar[pillar];
}

const loadProjectModule = createRequire(import.meta.url);

// The project's own Prettier: the nearest `node_modules/prettier` at or above `folder`, up to the project
// boundary. A global install, such as one on NODE_PATH, or a copy in a parent of the project is not the
// project's formatter, and loading it would run code from outside the project.
function projectPrettier(folder: string, root: string): PrettierApi | undefined {
  // Staged edits use real paths, even when the project was reached through an alias like /var on macOS.
  const project = projectBoundary(root);
  const boundary = isPathInsideOrEqual(project, folder) ? project : realpathSync.native(project);
  if (!isPathInsideOrEqual(boundary, folder)) return undefined;
  for (let directory = folder; ; directory = path.dirname(directory)) {
    const candidate = path.join(directory, 'node_modules', 'prettier');
    if (existsSync(path.join(candidate, 'package.json'))) {
      try {
        if (!withinProject(boundary, path.join(candidate, 'package.json'))) return undefined;
        const entry = loadProjectModule.resolve(candidate);
        if (!withinProject(boundary, entry)) return undefined;
        const prettier: PrettierApi = loadProjectModule(entry);
        return prettier;
      } catch {
        return undefined;
      }
    }
    if (!path.relative(boundary, directory) || path.dirname(directory) === directory) return undefined;
  }
}

// `--no-comments` and `--no-format` as fix options. `--comments` is still accepted for scripts
// written while why-comments were opt-in.
const fixPresentation = (values: {
  'no-comments'?: boolean;
  'no-format'?: boolean;
}): { comments: boolean; format: boolean } => ({
  comments: !values['no-comments'],
  format: !values['no-format'],
});

const { ruleWhy, whyComment, rememberCommentRow, dropConflictingComments, withoutWhyComment } = createWhyCommentTools({
  checkerFor,
});

// `--no-comments`: drops the why-comment from each fix.
function withoutComments(findings: Finding[], comments = true): void {
  if (comments) return;
  for (const finding of findings) if (finding.fix) finding.fix = withoutWhyComment(finding.fix, finding.ruleId);
}

// Formats the changed rows of written fixes. `updates` are `{ file, before, after, hunks }`, where
// each hunk is `{ key, row, removed, added }` in rows of `before` (a created file has `before`
// undefined). Returns the formatted text by file and, by hunk key, each change as it reads in that
// text: `{ line, before, after }`.
function formatUpdates(root: string, updates: readonly HunkedFileUpdate[]): FormattedUpdates {
  const files: FormatFile[] = [];
  const segmentsByFile = new Map<string, RowSegment[]>();
  for (const update of updates) {
    if (!scriptFile.test(update.file)) continue;
    const originalRows = update.before === undefined ? 0 : splitRows(update.before).length;
    const segments = segmentsOf(originalRows, update.hunks);
    segmentsByFile.set(update.file, segments);
    files.push({
      file: update.file,
      text: update.after,
      ranges: rangesOf(segments).map(({ start, end }) => ({ start, end })),
    });
  }
  const resultsByFile = formatRanges(presentationScript, root, files);
  const formatted = updates
    .filter((update) => segmentsByFile.has(update.file))
    .map((update) => ({
      update,
      result: resultsByFile?.get(update.file),
      originalRows: update.before === undefined ? [] : splitRows(update.before),
      segments: segmentsByFile.get(update.file) ?? [],
    }));
  // A file the project's formatter did not format takes its own style, read for all of them at once.
  const unformatted = formatted.filter(({ result }) => !result?.steps.length);
  const styledTexts = matchFileStyles(
    unformatted.map(({ update, originalRows, segments }) => ({
      file: update.file,
      text: update.after,
      regions: styleRegions(segments, (segment: RowSegment, originalRow: number) =>
        originalRows.slice(originalRow, originalRow + segment.originalLength),
      ),
    })),
  );
  const styledByFile = new Map(unformatted.map(({ update }, index) => [update.file, styledTexts[index]]));
  const texts = new Map<string, string>();
  const hunks = new Map<string, FormattedHunk>();
  for (const { update, result, originalRows, segments } of formatted) {
    const formattedText = result?.steps.length
      ? (result.steps.at(-1) ?? update.after)
      : (styledByFile.get(update.file) ?? update.after);
    if (formattedText === update.after) continue;
    texts.set(update.file, formattedText);
    const formattedSegments = result?.steps.length ? followSteps(segments, update.after, result) : segments;
    for (const [key, hunk] of ownedHunks(formattedSegments, originalRows, splitRows(formattedText))) {
      if (typeof key === 'string') hunks.set(key, hunk);
    }
  }
  return { texts, hunks };
}

// A formatter can run project code. Only publish its result to the same authorized, unchanged file.
function trackedFormatFile(root: string, physicalRoot: string, file: string) {
  if (!isPathInside(root, file) && !isPathInside(physicalRoot, file)) return;
  function resolveTarget(): string | undefined {
    const info = lstatSync(file, { throwIfNoEntry: false });
    if (!info?.isFile() || info.nlink !== 1) return;
    const target = realpathSync.native(file);
    if (isPathInside(physicalRoot, target)) return target;
  }
  const target = resolveTarget();
  if (!target) return;
  const text = readFixText(target);
  const unchanged = () => resolveTarget() === target && readFixText(target) === text;
  return {
    file,
    text,
    writeFormatted(formatted: string): boolean {
      if (formatted === text || introducedSyntaxError(file, text, formatted) || !unchanged()) return false;
      const stale = new Error('File changed during formatting: ' + file);
      try {
        withTargetClaim(target, () => {
          writeResolvedFileAtomic(target, formatted, () => {
            if (!unchanged()) throw stale;
          });
        });
      } catch (error) {
        if (error === stale) return false;
        throw error;
      }
      return true;
    },
  };
}

// For the per-checker `--fix`, which writes each fix as it is accepted. Records the rows each write
// changed, so a later fix from the same scan is moved to where its lines are now, and the changed
// rows are formatted once the run ends. Each recorded change's `owner`, such as its fix-history
// entry, then gets the `after` text that was written.
function createWriteTracker(): WriteTracker {
  const segmentsByFile = new Map<string, RowSegment[]>();
  const writesByFile = new Map<string, { row: number; removed: number; delta: number }[]>();
  const beforeRowsByOwner = new Map<Owner, string[]>();
  function record(file: string, { line, before, after, create, owner }: WrittenChange): void {
    const added = splitRows(after).length;
    beforeRowsByOwner.set(owner, [...(beforeRowsByOwner.get(owner) ?? []), ...(create ? [] : splitRows(before))]);
    if (create) {
      segmentsByFile.set(file, [{ length: added, originalLength: 0, owners: new Set([owner]) }]);
      return;
    }
    const row = line - 1;
    const removed = splitRows(before).length;
    const writes = writesByFile.get(file) ?? [];
    writesByFile.set(file, writes);
    writes.push({ row, removed, delta: added - removed });
    const region = { first: row, beforeEnd: row + removed, afterEnd: row + added };
    // The rows after the last write are never counted, so the file starts as one open-ended
    // unchanged run.
    const segments: readonly RowSegment[] = segmentsByFile.get(file) ?? [
      { length: Infinity, originalLength: Infinity },
    ];
    segmentsByFile.set(file, replaceRows(segments, region, [owner]));
  }
  return {
    // The changes of one write, `{ file, line, before, after, create, owner }` in the rows each
    // file had before it, after that write. They are recorded bottom first so the rows of the rest
    // still hold.
    recordWrites(changes: readonly WrittenChange[]): void {
      for (const change of [...changes].sort((left, right) => right.line - left.line)) record(change.file, change);
    },
    // The fix with each change's line moved past the rows earlier writes added or removed above it.
    // `absolute` maps a change's file to the path its writes were recorded under.
    rebase(fix: FindingFix, absolute: (file: string) => string): FindingFix {
      const changes = fix.changes.map((change: FixChange) => {
        if (change.create) return change;
        let row = change.line - 1;
        for (const write of writesByFile.get(absolute(change.file)) ?? []) {
          if (write.row + write.removed <= row) row += write.delta;
        }
        return row === change.line - 1 ? change : { ...change, line: row + 1 };
      });
      return { ...fix, changes };
    },
    format(root: string): void {
      const physicalRoot = realpathSync.native(root);
      const files = [...segmentsByFile].flatMap(([file, segments]) => {
        const tracked = trackedFormatFile(root, physicalRoot, file);
        if (!tracked) return [];
        const ranges = rangesOf(segments).map(({ start, end }) => ({ start, end }));
        return [{ ...tracked, segments, ranges }];
      });
      const resultsByFile = formatRanges(
        presentationScript,
        root,
        files.map(({ file, text, ranges }) => ({ file, text, ranges })),
      );
      const beforeRowsOf = (segment: RowSegment): string[] =>
        [...(segment.owners ?? [])].flatMap((owner: Owner) => beforeRowsByOwner.get(owner) ?? []);
      // A file the project's formatter did not format takes its own style, read for all of them at once.
      const unformatted = files.filter(({ file }) => !resultsByFile?.get(file)?.steps.length);
      const styledTexts = matchFileStyles(
        unformatted.map(({ file, text, segments }) => ({ file, text, regions: styleRegions(segments, beforeRowsOf) })),
      );
      const styledByFile = new Map(unformatted.map(({ file }, index) => [file, styledTexts[index]]));
      for (const { file, segments, text, writeFormatted } of files) {
        const result = resultsByFile?.get(file);
        const formattedText = result?.steps.length ? (result.steps.at(-1) ?? text) : (styledByFile.get(file) ?? text);
        if (!writeFormatted(formattedText)) continue;
        const formatted = ownedHunks(
          result?.steps.length ? followSteps(segments, text, result) : segments,
          [],
          splitRows(formattedText),
        );
        for (const [owner, hunk] of formatted) if (typeof owner === 'object') owner.after = hunk.after;
      }
    },
  };
}

if (process.argv[1] && path.resolve(process.argv[1]) === presentationScript) {
  const input: FormatRequest = JSON.parse(readFileSync(0, 'utf8'));
  formatInChild(input, { projectPrettier })
    .then((output) => process.stdout.write(JSON.stringify(output)))
    .catch((error: unknown) => {
      console.error(error);
      process.exitCode = 1;
    });
}

export {
  createWriteTracker,
  dropConflictingComments,
  fixPresentation,
  formatComment,
  formatUpdates,
  missingPrettierNote,
  projectPrettier,
  rememberCommentRow,
  ruleWhy,
  whyComment,
  withoutComment,
  withoutComments,
  withoutWhyComment,
};
