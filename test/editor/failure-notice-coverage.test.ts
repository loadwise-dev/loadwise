import assert from 'node:assert/strict';
import test from 'node:test';
import { createFailureNotice } from '../../lib/editor/failure-notice.js';

function noticeMessages() {
  const messages: string[] = [];
  const notify = createFailureNotice(
    {
      window: {
        async showWarningMessage<Action extends { title: string }>(message: string): Promise<Action | undefined> {
          messages.push(message);
          return undefined;
        },
      },
      async sendNotification() {},
    },
    () => true,
  );
  return { messages, notify };
}

test('review totals never explain an incomplete scan or hide the actual reason', () => {
  const folder = { root: process.cwd(), name: 'shop' };
  const mixed = noticeMessages();
  mixed.notify(
    folder,
    '1 finding hidden by earlier review verdicts (loadwise agent verdicts list)\r\nSkipped 2 files.',
  );
  assert.match(mixed.messages[0], /completely: Skipped 2 files\./);

  const totals = noticeMessages();
  totals.notify(folder, '2 findings hidden by earlier review verdicts (loadwise agent verdicts list)');
  assert.match(totals.messages[0], /checker reported incomplete coverage/);
});

test('long workspace notices still identify the skipped checker', () => {
  const { messages, notify } = noticeMessages();
  notify(
    { root: process.cwd(), name: 'shop' },
    'Note: no tsconfig.json or jsconfig.json in ' + 'workspace/'.repeat(20) + '; skipped the performance checker.',
  );
  assert.match(messages[0], /No tsconfig.json or jsconfig.json found; skipped the performance checker\./);
});

test('an incomplete scan names the first line of the checker note, once per folder', () => {
  const { messages, notify } = noticeMessages();
  const folder = { root: process.cwd(), name: 'shop' };
  notify(folder, 'Skipped 2 files.\nsrc/a.ts\nsrc/b.ts');
  notify(folder, 'Skipped 3 files.');
  assert.deepEqual(messages, [
    'Loadwise could not finish scanning shop completely: Skipped 2 files. The Loadwise output shows more.',
  ]);
});

test('a long coverage note is shortened and a failure without a note keeps its wording', () => {
  const long = noticeMessages();
  long.notify({ root: process.cwd(), name: 'shop' }, 'x'.repeat(400));
  assert.ok(long.messages[0].length < 260);
  const plain = noticeMessages();
  plain.notify({ root: process.cwd(), name: 'shop' });
  assert.deepEqual(plain.messages, ['Loadwise could not finish scanning shop. The Loadwise output shows why.']);
});

test('a coverage gap is announced even after a generic failure, and a generic one never repeats it', () => {
  const folder = { root: process.cwd(), name: 'shop' };
  const genericFirst = noticeMessages();
  genericFirst.notify(folder);
  genericFirst.notify(folder, 'Skipped 2 files.');
  genericFirst.notify(folder);
  assert.deepEqual(genericFirst.messages, [
    'Loadwise could not finish scanning shop. The Loadwise output shows why.',
    'Loadwise could not finish scanning shop completely: Skipped 2 files. The Loadwise output shows more.',
  ]);
  const gapFirst = noticeMessages();
  gapFirst.notify(folder, 'Skipped 2 files.');
  gapFirst.notify(folder);
  assert.equal(gapFirst.messages.length, 1);
});

test('informational Note lines are skipped in favor of the first actual failure line', () => {
  const folder = { root: process.cwd(), name: 'shop' };
  const mixed = noticeMessages();
  mixed.notify(
    folder,
    [
      'Note: Checking 3 additional source file(s) outside the initial projects.',
      'Note: dependency vulnerability checks need --online.',
      'Note: no frontend sources found.',
      'Note: the project config in tsconfig.json does not set "allowJs".',
      'Skipped 2 files due to parse errors.',
    ].join('\n'),
  );
  assert.deepEqual(mixed.messages, [
    'Loadwise could not finish scanning shop completely: Skipped 2 files due to parse errors. The Loadwise output shows more.',
  ]);

  const notesOnly = noticeMessages();
  notesOnly.notify(
    folder,
    ['Note: dependency vulnerability checks need --online.', 'Note: no frontend sources found.'].join('\n'),
  );
  assert.deepEqual(notesOnly.messages, [
    'Loadwise could not finish scanning shop completely: Note: dependency vulnerability checks need --online. The Loadwise output shows more.',
  ]);
});
