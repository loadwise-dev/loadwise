// One-line notes around a fix run: what the type gate could not check, what a preview leaves out, what an
// applied run leaves for the user to do, and what an interrupted earlier run left behind.
import fs from 'node:fs';
import path from 'node:path';

// The names `writeFixUpdates` gives its staged copies, `.loadwise-<uuid>.tmp`, and its per-target claims,
// `.loadwise-<sha256>.reversal-active.lock` or the earlier PID-based names.
const stagedTemporaryName =
  /^\.loadwise-(?:[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}\.tmp|[\da-f]{64}\.reversal-(?:active|\d+-[\da-f-]{36})\.lock)$/;
const MAX_LISTED_REASONS = 3;

function typeCheckSkippedNote(reasons: ReadonlySet<string>): string | undefined {
  if (!reasons.size) return undefined;
  const listed = [...reasons].slice(0, MAX_LISTED_REASONS);
  const more = reasons.size - listed.length;
  const detail = listed.join('; ') + (more > 0 ? `; and ${more} more` : '');
  return `Type check skipped, so these edits were not checked for new type errors: ${detail}.`;
}

function leftoverTemporaryFiles(files: readonly string[]): string[] {
  const found: string[] = [];
  for (const directory of new Set(files.map((file) => path.dirname(file)))) {
    let names: string[];
    try {
      names = fs.readdirSync(directory);
    } catch {
      continue;
    }
    for (const name of names) if (stagedTemporaryName.test(name)) found.push(path.join(directory, name));
  }
  return found;
}

function leftoverTemporaryNote(leftovers: readonly string[]): string | undefined {
  if (!leftovers.length) return undefined;
  return (
    'Found temporary files from an interrupted Loadwise run. They may hold original file content and were left in place:\n' +
    leftovers.map((file) => '  ' + file).join('\n')
  );
}

const previewFormatNote =
  "Applying will also format the edited lines with the project's formatter when one is installed. Use --no-format to turn that off.";

const reversalHint =
  'This run cannot be undone with --reverse. Add --record-reversal to a later fix run to make it undoable.';

const stagedWorkingTreeNote =
  'These fixes are in the working tree only. Run git add on the changed files so they are part of the commit.';

function printRunNotes({
  dryRun,
  changedFiles,
  format,
  staged,
  reversalId,
}: {
  dryRun: boolean;
  changedFiles: number;
  format: boolean;
  staged: boolean | undefined;
  reversalId: string | undefined;
}): void {
  if (dryRun) {
    if (changedFiles && format) console.log('\n' + previewFormatNote);
    return;
  }
  if (!changedFiles) return;
  if (staged) console.log('\n' + stagedWorkingTreeNote);
  if (!reversalId) console.log('\n' + reversalHint);
}

export { leftoverTemporaryFiles, leftoverTemporaryNote, printRunNotes, typeCheckSkippedNote };
