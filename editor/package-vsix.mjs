import { execFile } from 'node:child_process';
import syncFs from 'node:fs';
import fs from 'node:fs/promises';
import module, { createRequire } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import url, { pathToFileURL } from 'node:url';
import { promisify } from 'node:util';
import { createVSIX } from '@vscode/vsce';
import { build } from 'esbuild';
import { currentTarget, vsixFilename } from '../dist/lib/editor/release-vsix.js';

const editor = import.meta.dirname;
const root = path.dirname(editor);
const target = currentTarget();
const npmCli = process.env.npm_execpath;
const execute = promisify(execFile);

async function readManifest(directory) {
  return JSON.parse(await fs.readFile(path.join(directory, 'package.json'), 'utf8'));
}

async function npm(directory, args) {
  const { stdout, stderr } = await execute(process.execPath, [npmCli, ...args], {
    cwd: directory,
    windowsHide: true,
    maxBuffer: 16 * 1024 * 1024,
  });
  if (stderr) process.stderr.write(stderr);
  return stdout;
}

const bundleOptions = {
  bundle: true,
  platform: 'node',
  preserveSymlinks: true,
  target: 'node22',
  format: 'esm',
  splitting: true,
  // Bundled CommonJS libraries may still require built-ins or the editor-provided vscode module.
  banner: {
    js: "import { createRequire as __createRequire } from 'node:module'; const require = __createRequire(import.meta.url);",
  },
};

async function bundleClient(stage) {
  await build({
    ...bundleOptions,
    absWorkingDir: editor,
    entryPoints: ['extension.js', 'project-cli.js'],
    outdir: stage,
    external: ['vscode', './server/*'],
    chunkNames: 'client-[name]-[hash]',
  });
  // Bundling removes the npm package directories. Keep their license and notice files in the VSIX.
  const production = (await npm(editor, ['ls', '--omit=dev', '--all', '--parseable'])).trim().split(/\r?\n/).slice(1);
  for (const directory of production) {
    const { name } = await readManifest(directory);
    const destination = path.join(stage, 'licenses', name);
    const licenses = (await fs.readdir(directory)).filter((file) =>
      /^(?:licen[cs]e|notice|thirdpartynotices|copying)(?:\.|$)/i.test(file),
    );
    if (!licenses.length) throw new Error(`Missing license for bundled dependency ${name}`);
    await fs.mkdir(destination, { recursive: true });
    for (const license of licenses) await fs.copyFile(path.join(directory, license), path.join(destination, license));
  }
}

// Build from the same files and dependency locks that ship to CLI users. Each VSIX contains the native
// parsers for its target, so opening an editor never needs a package manager or a binary download.
async function installRuntime(source, destination) {
  await Promise.all(
    ['package.json', 'package-lock.json'].map((file) =>
      fs.copyFile(path.join(source, file), path.join(destination, file)),
    ),
  );
  await npm(destination, [
    'ci',
    '--omit=dev',
    '--include=optional',
    '--ignore-scripts',
    '--no-bin-links',
    '--no-audit',
    '--no-fund',
  ]);
  await fs.unlink(path.join(destination, 'package-lock.json'));
}

// Keep every shipped public binding entry and the internal protocol constants loaded by the native checker.
// Splitting shares class and enum instances across those entries. The binary resolver stays at its upstream path.
async function bundleNativeBindings(server, inventory) {
  const relative = 'lib/performance/vendor/typescript';
  const source = path.join(root, relative);
  const { exports } = await readManifest(source);
  const entryPoints = Object.values(exports).filter(
    (entry) => entry.endsWith('.js') && inventory.has(path.posix.join(relative, entry)),
  );
  entryPoints.push('dist/api/node/protocol.js');
  const { metafile } = await build({
    ...bundleOptions,
    absWorkingDir: source,
    entryPoints,
    outbase: '.',
    outdir: path.join(server, relative),
    // The resolver finds the platform binary from its own location, so it stays unbundled. A shared chunk can land in
    // another folder than the file that imported it, so every import of it uses the `#getExePath` alias that
    // stageServer adds to the staged manifest.
    plugins: [
      {
        name: 'external-exe-path',
        setup(builder) {
          builder.onResolve({ filter: /(?:^#|\/lib\/)getExePath(?:\.js)?$/ }, () => ({
            path: '#getExePath',
            external: true,
          }));
        },
      },
    ],
    metafile: true,
  });
  return new Set(Object.keys(metafile.inputs).map((input) => path.posix.join(relative, input)));
}

async function stageServer(stage) {
  const server = path.join(stage, 'server');
  await fs.mkdir(server);
  await installRuntime(root, server);
  const compiled = path.join(root, 'dist');
  const outdir = path.join(server, 'dist');
  // Keep usage, editor startup and agent commands independent of the full set of checker implementations.
  const commands = [
    'lib/shared/cli-dispatch.js',
    'lib/shared/explain.js',
    'lib/shared/report-fp.js',
    'lib/shared/agent/agent-init.js',
    'lib/editor/setup.js',
    'lib/editor/language-server.js',
  ];
  await build({
    ...bundleOptions,
    absWorkingDir: compiled,
    // CI can supply dist without installing the root dependencies a second time.
    nodePaths: [path.join(server, 'node_modules')],
    entryPoints: [
      'bin/loadwise.js',
      ...commands,
      'lib/shared/workspaces.js',
      'lib/maintainability/scan-worker.js',
      'lib/shared/fix/fix-presentation.js',
      'polyglot/maintainability/rules.js',
    ],
    outbase: '.',
    outdir,
    splitting: false,
    // The compiler, native binaries, SQL parser and OS-dependent resources use their own loaders.
    external: [...commands.map((file) => '../' + file), 'typescript', 'libpg-query', '@ast-grep/*', '@typescript/*'],
  });
  const [inventory] = JSON.parse(await npm(root, ['pack', '--dry-run', '--ignore-scripts', '--json']));
  const bundledBindings = await bundleNativeBindings(server, new Set(inventory.files.map((file) => file.path)));
  for (const { path: relative } of inventory.files) {
    if (relative.startsWith('docs/') || relative.startsWith('dist/') || bundledBindings.has(relative)) continue;
    const destination = path.join(server, relative);
    await fs.mkdir(path.dirname(destination), { recursive: true });
    await fs.copyFile(path.join(root, relative), destination);
  }
  const vendorManifest = path.join(server, 'lib/performance/vendor/typescript/package.json');
  const manifest = JSON.parse(await fs.readFile(vendorManifest, 'utf8'));
  manifest.imports = { ...manifest.imports, '#getExePath': './lib/getExePath.js' };
  await fs.writeFile(vendorManifest, JSON.stringify(manifest, null, 2));
  const serverRequire = createRequire(path.join(server, 'package.json'));
  const astGrep = serverRequire('@ast-grep/cli/postinstall.js').resolveBinaryPath();
  if (!astGrep) throw new Error(`Missing ast-grep for ${target}`);
  const compiler = await import(
    pathToFileURL(path.join(server, 'lib/performance/vendor/typescript/lib/getExePath.js')).href
  );
  await Promise.all(
    [astGrep, compiler.default({ fs: syncFs, module, path, url })].map((executable) =>
      execute(executable, ['--version'], { windowsHide: true }),
    ),
  );
}

async function packageExtension(stage) {
  await stageServer(stage);
  await bundleClient(stage);
  await fs.copyFile(path.join(editor, 'README.md'), path.join(stage, 'README.md'));
  await fs.copyFile(path.join(root, 'LICENSE'), path.join(stage, 'LICENSE'));
  // The manifest's `icon` names this staged copy; the brand assets keep one source under docs/assets/brand.
  await fs.copyFile(path.join(root, 'docs/assets/brand/loadwise-app-icon-512.png'), path.join(stage, 'icon.png'));
  // The ast-grep npm packages declare MIT but omit its copyright notice.
  await fs.cp(path.join(editor, 'licenses'), path.join(stage, 'licenses'), { recursive: true });
  const { version } = await readManifest(root);
  const manifest = { ...(await readManifest(editor)), version };
  await fs.writeFile(path.join(stage, 'package.json'), JSON.stringify(manifest, null, 2));
  const filename = vsixFilename(version, target);
  const artifact = path.join(path.dirname(stage), filename);
  // vsce uses SOURCE_DATE_EPOCH to sort entries and normalize timestamps across builds.
  process.env.SOURCE_DATE_EPOCH ??= String(Date.UTC(2000, 0, 1) / 1000);
  process.env.TZ = 'UTC';
  await createVSIX({
    cwd: stage,
    target,
    packagePath: artifact,
    useYarn: false,
    dependencies: false,
    ignoreFile: path.join(editor, '.vscodeignore'),
  });
  const output = path.join(editor, 'dist', filename);
  await fs.mkdir(path.dirname(output), { recursive: true });
  await fs.copyFile(artifact, output);
  process.stdout.write(output + '\n');
}

if (!npmCli) throw new Error('Run npm run editor:package from the repository.');
// npm lists dependencies by real path. Give vsce the same root when TMPDIR uses a symlink (e.g. macOS /var).
const workspace = await fs.mkdtemp(path.join(await fs.realpath(os.tmpdir()), 'loadwise-vsix-'));
const stage = path.join(workspace, 'extension');
await fs.mkdir(stage);
try {
  await packageExtension(stage);
} finally {
  await fs.rm(workspace, { recursive: true, force: true });
}
