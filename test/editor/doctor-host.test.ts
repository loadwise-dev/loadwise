import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { doctorHost } from '../../lib/editor/doctor-host.js';
import type { EditorLauncher } from '../../lib/editor/editor-launcher.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject, type CleanupContext } from '../shared/temp-project.js';

function installation(context: CleanupContext, application: string) {
  const root = tempProject(context, {
    'workspace/package.json': '{}',
    'editor/bin/code': '',
    'editor/Code.exe': '',
    [`${application}/out/cli.js`]: '',
    [`${application}/product.json`]: '{}',
  });
  const directory = path.join(root, 'workspace');
  const manifest = path.join(root, application, 'product.json');
  const launcher: EditorLauncher = {
    product: 'code',
    executable: path.join(root, 'editor/Code.exe'),
    args: [path.join(root, application, 'out/cli.js')],
  };
  return { directory, launcher, manifest, root };
}

test('doctor distinguishes the editor release from the VS Code API for desktop distributions', (context) => {
  const { directory, launcher, manifest } = installation(context, 'editor/abc123/resources/app');
  const extension = JSON.parse(fs.readFileSync(packagePath('editor/package.json'), 'utf8'));
  for (const [editor, applicationName, metadata, version, api] of [
    ['code', 'code', { version: '1.101.0' }, '1.101.0', '1.101.0'],
    ['code', 'Code', { version: '1.149.0' }, '1.149.0', '1.149.0'],
    ['code-insiders', 'code-insiders', { version: '1.151.0-insider' }, '1.151.0-insider', '1.151.0-insider'],
    ['qoder', 'qoder', { version: '1.106.3', productVersion: '1.44.1' }, '1.44.1', '1.106.3'],
    ['cursor', 'cursor', { version: '3.34.14', vscodeVersion: '1.147.0' }, '3.34.14', '1.147.0'],
    ['kiro', 'kiro', { version: '1.4.154', vsCodeVersion: '1.131.0' }, '1.4.154', '1.131.0'],
    ['windsurf', 'devin-desktop', { version: '1.141.2', windsurfVersion: '3.17.16' }, '3.17.16', '1.141.2'],
  ] as const) {
    fs.writeFileSync(manifest, JSON.stringify({ applicationName, ...metadata }));
    assert.deepEqual(doctorHost(editor, { ...launcher, product: editor }, directory), {
      status: 'compatible',
      required: extension.engines.vscode,
      version,
      api,
    });
  }
});

test('doctor diagnoses an outdated API and does not guess from an unrelated fork release', (context) => {
  const { directory, launcher, manifest } = installation(context, 'editor/resources/app');
  const qoder = { ...launcher, product: 'qoder' as const };
  fs.writeFileSync(
    manifest,
    JSON.stringify({ applicationName: 'qoder', productVersion: '0.2.19', version: '1.100.0' }),
  );
  const outdated = doctorHost('qoder', qoder, directory);
  assert.equal(outdated.status, 'incompatible');
  assert.match(outdated.reason ?? '', /Update the editor/);
  fs.writeFileSync(manifest, JSON.stringify({ applicationName: 'qoder', version: '1.44.1' }));
  assert.equal(doctorHost('qoder', qoder, directory).status, 'unknown');
});

test('doctor resolves Unix launchers and refuses project-based or mismatched installations', (context) => {
  const { directory, root, manifest } = installation(context, 'editor/resources/app');
  const launcher: EditorLauncher = { product: 'code', executable: path.join(root, 'editor/bin/code'), args: [] };
  fs.writeFileSync(manifest, '{"applicationName":"code","version":"1.149.0"}');
  assert.equal(doctorHost('code', launcher, directory).status, 'compatible');
  assert.equal(doctorHost('code', launcher, root).status, 'unsafe');
  fs.writeFileSync(manifest, '{"applicationName":"cursor","version":"3.34.14"}');
  assert.equal(doctorHost('code', launcher, directory).status, 'wrong-editor');
  fs.writeFileSync(manifest, 'private invalid metadata');
  const unknown = doctorHost('code', launcher, directory);
  assert.equal(unknown.status, 'unknown');
  assert.doesNotMatch(JSON.stringify(unknown), /private invalid|loadwise-test-/);
});
