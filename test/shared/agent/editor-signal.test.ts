import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { listenForEditorRefresh } from '../../../lib/shared/agent/editor-signal.js';
import { signalDirectory } from '../../../lib/shared/agent/notify-editor.js';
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

test('a listener whose folder a closing listener removed creates it again and keeps receiving requests', async (context) => {
  const root = tempDirectory(context, 'loadwise-editor-signal-');
  const directory = signalDirectory(root);
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  let resolveRequest = () => {};
  const nextRequest = () =>
    new Promise<void>((resolve) => {
      resolveRequest = resolve;
    });
  const remaining = listenForEditorRefresh(root, () => resolveRequest());
  context.after(() => remaining.close());
  const closing = listenForEditorRefresh(root, () => {});
  const notify = () => {
    for (const entry of fs.readdirSync(directory)) fs.unlinkSync(path.join(directory, entry));
  };
  // A CLI run removes every registration, and the other listener closes before this one re-arms.
  const first = nextRequest();
  notify();
  closing.close();
  assert.equal(fs.existsSync(directory), false);
  await first;
  assert.equal(fs.readdirSync(directory).length, 1);
  const second = nextRequest();
  notify();
  await second;
});
