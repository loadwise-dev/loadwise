import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { packageManifest } from '../lib/shared/package-root.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { startLspClient } from '../test/editor/lsp-client.js';

export const editorCommands = ['editor setup', 'editor doctor', 'lsp'] as const;

export async function checkEditorCommands(
  project: string,
  run: (args: string[], expected?: number) => string,
): Promise<void> {
  // Verify the local server before setup can fall back to a per-user installation.
  const distribution = path.join(project, 'node_modules', 'loadwise', 'dist');
  const cli = path.join(distribution, 'bin', 'loadwise.js');
  assert.ok(fs.statSync(cli).isFile());
  assert.ok(fs.statSync(path.join(distribution, 'lib', 'shared', 'formats', 'editor.js')).isFile());
  run(['editor', 'setup', '--editor', 'code', '--no-extension']);
  const report = JSON.parse(run(['editor', 'doctor', '--json']));
  assert.equal(report.task?.status, 'configured', 'editor doctor must recognize the generated workspace task');
  assert.equal(report.loadwise, packageManifest.version, 'Unexpected editor doctor version');

  const client = startLspClient(project, cli);
  const deadline = setTimeout(() => client.child.kill('SIGKILL'), 30_000);
  try {
    const result = await client.request('initialize', { processId: null, rootUri: null, capabilities: {} });
    assert.ok(isRecord(result) && isRecord(result.serverInfo) && isRecord(result.capabilities));
    assert.equal(result.serverInfo.name, 'loadwise');
    assert.equal(result.serverInfo.version, report.loadwise);
    client.notify('initialized', {});
    await client.request('shutdown');
    client.notify('exit');
    assert.equal(await client.exited, 0, client.stderr());
  } finally {
    clearTimeout(deadline);
    if (client.child.exitCode === null && client.child.signalCode === null) client.child.kill('SIGKILL');
    await client.exited;
  }
}
