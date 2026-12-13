// Scan failures otherwise reach only the output log, so a first-time user would see no diagnostics
// and no reason. Each folder gets one notice per server session; later failures stay in the log.
import type { Connection } from 'vscode-languageserver/node';
import { fileKey } from './workspace-paths.js';

/** Sent when the user picks "Show Output"; the Loadwise extension reveals its output channel. */
export const showOutputNotification = 'loadwise/showOutput';
const showOutput = { title: 'Show Output' };

type NoticeConnection = Pick<Connection, 'sendNotification'> & {
  window: Pick<Connection['window'], 'showWarningMessage'>;
};

/** `canShowOutput` is true for a client that handles the show-output notification. */
export function createFailureNotice(connection: NoticeConnection, canShowOutput: () => boolean) {
  const notified = new Set<string>();
  return (folder: { root: string; name: string }): void => {
    const key = fileKey(folder.root);
    if (notified.has(key)) return;
    notified.add(key);
    const withAction = canShowOutput();
    const message =
      'Loadwise could not finish scanning ' +
      folder.name +
      (withAction ? '. The Loadwise output shows why.' : ". The language server's log shows why.");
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
          notified.delete(key);
        },
      )
      .catch(() => {
        // The warning already reached the user. Failure to reveal the log should not repeat it.
      });
  };
}
