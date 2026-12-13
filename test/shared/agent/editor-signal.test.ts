import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { listenForEditorRefresh } from '../../../lib/shared/agent/editor-signal.js';
import { signalDirectory } from '../../../lib/shared/agent/notify-editor.js';
import { eventDeadlineMilliseconds } from '../event-deadline.js';
import { tempDirectory } from '../temp-project.js';

test('the signal folder stays while another listener is registered and goes with the last one', (context) => {
  const root = tempDirectory(context, 'loadwise-editor-signal-');
  const directory = signalDirectory(root);
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const first = listenForEditorRefresh(root, () => {});
  const second = listenForEditorRefresh(root, () => {});
  assert.equal(fs.readdirSync(directory).length, 2);

  first.close();
  assert.equal(fs.readdirSync(directory).length, 1, 'ENOTEMPTY keeps the folder for the other listener');
  second.close();
  assert.equal(fs.existsSync(directory), false);
  second.close();
});

test(
  'surviving listeners keep receiving requests after a closing listener removes their folder',
  { timeout: eventDeadlineMilliseconds() },
  async (context) => {
    const root = tempDirectory(context, 'loadwise-editor-signal-');
    const directory = signalDirectory(root);
    context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
    function listener() {
      let resolveRequest = () => {};
      const remaining = listenForEditorRefresh(root, () => resolveRequest());
      context.after(() => remaining.close());
      return () =>
        new Promise<void>((resolve) => {
          resolveRequest = resolve;
        });
    }
    const listeners = [listener(), listener()];
    const nextRequest = () => Promise.all(listeners.map((listen) => listen()));
    const closing = listenForEditorRefresh(root, () => {});
    const notify = () => {
      for (const entry of fs.readdirSync(directory)) fs.unlinkSync(path.join(directory, entry));
    };
    // Only the first survivor sees a missing folder. The second sees a replacement at the original path.
    const first = nextRequest();
    notify();
    closing.close();
    assert.equal(fs.existsSync(directory), false);
    await first;
    assert.equal(fs.readdirSync(directory).length, listeners.length);
    const second = nextRequest();
    notify();
    await second;
  },
);
