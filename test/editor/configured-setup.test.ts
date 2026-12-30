import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packageManifest, packagePath } from '../../lib/shared/package-root.js';
import { tempDirectory } from '../shared/temp-project.js';
import { installEditorServerFixture } from './setup-server-fixture.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function setupFixture(context: { after(cleanup: () => void): void }) {
  const root = tempDirectory(context, 'loadwise-configured-editor-');
  const home = path.join(root, 'editor $home');
  const local = path.join(home, 'local');
  const roaming = path.join(home, 'roaming');
  const data = path.join(
    process.platform === 'darwin' ? path.join(home, 'Library', 'Application Support') : local,
    'loadwise',
    'editor',
  );
  const packages =
    process.platform === 'darwin'
      ? path.join(home, 'Library', 'Application Support', 'Sublime Text', 'Packages')
      : path.join(roaming, process.platform === 'win32' ? 'Sublime Text' : 'sublime-text', 'Packages');
  const binary = path.join(
    data,
    'servers',
    [packageManifest.version, process.platform, process.arch].join('-'),
    'node_modules',
    'loadwise',
    'dist',
    'bin',
    'loadwise.js',
  );
  const npmCli = path.join(root, 'npm-cli.js');
  fs.writeFileSync(npmCli, installEditorServerFixture);
  function run(editor: string) {
    return spawnSync(process.execPath, [cli, 'editor', 'setup', '--editor', editor], {
      cwd: root,
      env: {
        ...process.env,
        npm_execpath: npmCli,
        USERPROFILE: home,
        HOME: home,
        XDG_CONFIG_HOME: roaming,
        XDG_DATA_HOME: local,
        LOCALAPPDATA: local,
        APPDATA: roaming,
      },
      encoding: 'utf8',
    });
  }
  return { binary, data, home, packages, run };
}

test('Zed setup records the user-level server and installs or prepares the extension', (context) => {
  const { run, binary, data, home } = setupFixture(context);
  const result = run('zed');
  assert.equal(result.status, 0, result.stderr);
  const zed =
    process.platform === 'win32'
      ? path.join(home, 'local', 'Zed')
      : process.platform === 'darwin'
        ? path.join(home, 'Library', 'Application Support', 'Zed')
        : path.join(home, 'local', 'zed');
  assert.deepEqual(
    JSON.parse(fs.readFileSync(path.join(zed, 'extensions', 'work', 'loadwise', 'server.json'), 'utf8')),
    {
      command: process.execPath,
      args: [binary, 'lsp', '--stdio'],
    },
  );
  // Source checkouts only have the prebuilt module after `npm run build:zed`.
  const extension = fs.existsSync(packagePath('integrations', 'zed', 'extension.wasm'))
    ? path.join(zed, 'extensions', 'installed', 'loadwise')
    : path.join(data, 'zed');
  assert.ok(result.stdout.includes(extension));
  const manifest = fs.readFileSync(path.join(extension, 'extension.toml'), 'utf8');
  assert.match(manifest, /\[language_servers\.loadwise\]/);
  const languages = JSON.parse(/^languages = (\[.*\])$/m.exec(manifest)?.[1] ?? '[]');
  for (const language of [
    'TypeScript',
    'Ruby',
    'PHP',
    'Kotlin',
    'C',
    'C++',
    'SQL',
    'Prisma',
    'Astro',
    'YAML',
    'Dockerfile',
  ])
    assert.ok(languages.includes(language));
  assert.equal(run('zed').status, 0);
});

test('Sublime setup links a separate package and preserves existing registrations', (context) => {
  const { run, binary, data, packages } = setupFixture(context);
  assert.match(run('sublime').stdout, /Preferences > Browse Packages/);
  fs.mkdirSync(packages, { recursive: true });
  const result = run('sublime');
  assert.equal(result.status, 0, result.stderr);
  const installed = path.join(packages, 'LSP-loadwise');
  assert.equal(fs.realpathSync(installed), fs.realpathSync(path.join(data, 'sublime', 'LSP-loadwise')));
  assert.deepEqual(JSON.parse(fs.readFileSync(path.join(installed, 'runtime.json'), 'utf8')), {
    loadwise_node: process.execPath,
    loadwise_cli: binary,
  });
  assert.equal(fs.readFileSync(path.join(installed, '.python-version'), 'utf8').trim(), '3.8');
  const settings = JSON.parse(fs.readFileSync(path.join(installed, 'LSP-loadwise.sublime-settings'), 'utf8'));
  assert.deepEqual(settings.command, ['${loadwise_node}', '${loadwise_cli}', 'lsp', '--stdio']);
  const selectors = settings.selector.split(', ');
  for (const selector of [
    'source.ts',
    'source.sql',
    'source.prisma',
    'source.astro',
    'source.yaml',
    'source.dockerfile',
    'source.ruby',
    'embedding.php',
    'source.kotlin',
    'source.Kotlin',
    'source.c',
    'source.c++',
  ])
    assert.ok(selectors.includes(selector));
  assert.equal(run('sublime').status, 0);
  fs.unlinkSync(installed);
  fs.symlinkSync(path.join(data, 'missing-package'), installed, process.platform === 'win32' ? 'junction' : 'dir');
  const dangling = run('sublime');
  assert.equal(dangling.status, 2);
  assert.ok(dangling.stderr.includes(installed));
  assert.match(dangling.stderr, /missing target.*Remove the stale link and rerun setup/);
  assert.ok(dangling.stderr.includes(path.join(data, 'sublime', 'LSP-loadwise')));
  assert.equal(fs.lstatSync(installed).isSymbolicLink(), true);
  fs.unlinkSync(installed);
  fs.mkdirSync(installed);
  fs.writeFileSync(path.join(installed, 'plugin.py'), '# user package');
  assert.equal(run('sublime').status, 2);
  assert.equal(fs.readFileSync(path.join(installed, 'plugin.py'), 'utf8'), '# user package');
});
