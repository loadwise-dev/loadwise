// Scan failures otherwise reach only the output log, so a first-time user would see no diagnostics
// and no reason. Notify once per folder until it recovers, plus a separate notice for incomplete coverage.
import type { Connection } from 'vscode-languageserver/node';
import { fileKey } from './workspace-paths.js';

/** Sent when the user picks "Show Output"; the Loadwise extension reveals its output channel. */
const showOutputNotification = 'loadwise/showOutput';
const showOutput = { title: 'Show Output' };

type NoticeConnection = Pick<Connection, 'sendNotification'> & {
  window: Pick<Connection['window'], 'showWarningMessage'>;
};

const maxReasonLength = 160;

function isInformationalNote(line: string): boolean {
  if (line.startsWith('Note: Checking ') && line.includes('additional source file(s) outside the initial projects')) {
    return true;
  }
  if (line.startsWith('Note: dependency vulnerability checks need --online')) {
    return true;
  }
  if (line.startsWith('Note: no frontend sources')) {
    return true;
  }
  if (line.startsWith('Note: the project config in ') && line.includes('does not set "allowJs"')) {
    return true;
  }
  return false;
}

function firstLine(note: string): string {
  const lines = note
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(
      (line) =>
        line && !/^\d+ findings? hidden by earlier review verdicts \(loadwise agent verdicts list\)$/.test(line),
    );
  const line =
    lines.find((candidate) => !isInformationalNote(candidate)) ??
    lines[0] ??
    'The checker reported incomplete coverage.';
  if (line.startsWith('Note: no tsconfig.json or jsconfig.json in ') && line.length > maxReasonLength) {
    const skipped = line.lastIndexOf('; skipped ');
    if (skipped !== -1) {
      const summary = 'No tsconfig.json or jsconfig.json found' + line.slice(skipped);
      if (summary.length <= maxReasonLength) return summary;
    }
  }
  const shortened = line.length > maxReasonLength ? line.slice(0, maxReasonLength - 1) + '…' : line;
  return /[.!?…]$/.test(shortened) ? shortened : shortened + '.';
}

/** `canShowOutput` is true for a client that handles the show-output notification. */
export function createFailureNotice(connection: NoticeConnection, canShowOutput: () => boolean) {
  const notified = new Set<string>();
  // A coverage gap says what was missed, so it still gets its own notice after a generic one.
  const gapNotified = new Set<string>();
  /** `coverageGap` is a checker's note about files it could not read; the notice then says what was missed. */
  const notify = (folder: { root: string; name: string }, coverageGap?: string): void => {
    const key = fileKey(folder.root);
    const alreadyNotified = coverageGap ? gapNotified : notified;
    if (alreadyNotified.has(key)) return;
    alreadyNotified.add(key);
    notified.add(key);
    const withAction = canShowOutput();
    const where = withAction ? 'The Loadwise output shows' : "The language server's log shows";
    const message = coverageGap
      ? 'Loadwise could not finish scanning ' +
        folder.name +
        ' completely: ' +
        firstLine(coverageGap) +
        ' ' +
        where +
        ' more.'
      : 'Loadwise could not finish scanning ' + folder.name + '. ' + where + ' why.';
    const actions = withAction ? [showOutput] : [];
    void connection.window
      .showWarningMessage(message, ...actions)
      .then(
        (picked) => {
          if (withAction && picked?.title === showOutput.title)
            return connection.sendNotification(showOutputNotification);
        },
        () => {
          // Retry on the next scan failure only if the warning itself was not delivered.
          alreadyNotified.delete(key);
          notified.delete(key);
        },
      )
      .catch(() => {
        // The warning already reached the user. Failure to reveal the log should not repeat it.
      });
  };
  notify.reset = (root: string) => {
    const key = fileKey(root);
    notified.delete(key);
    gapNotified.delete(key);
  };
  return notify;
}
