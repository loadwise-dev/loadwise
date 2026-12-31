import { execFile } from 'node:child_process';
import { childEnvironment } from '../shared/system/child-environment.js';
import fs from 'node:fs';
import { copyFile, mkdir, mkdtemp, rm } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { isDeepStrictEqual, promisify } from 'node:util';
import semver from 'semver';
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import { packageManifest, packageRoot } from '../shared/package-root.js';
import { renameWithRetry } from '../shared/system/atomic-write.js';
import { resolveEngineBinary } from '../shared/system/engine-binary.js';
import { fileKey } from '../shared/system/file-key.js';
import { isRecord } from '../shared/system/is-record.js';
import { CliUsageError } from '../shared/system/sentry.js';

const execute = promisify(execFile);
const installTimeoutMs = 300_000;
const maxManifestBytes = 1024 * 1024;

export function editorDataDirectory(): string {
  const home = os.homedir();
  if (process.platform === 'win32')
    return path.join(
      absoluteSetting(process.env.LOCALAPPDATA) ?? path.join(home, 'AppData', 'Local'),
      'loadwise',
      'editor',
    );
  if (process.platform === 'darwin') return path.join(home, 'Library', 'Application Support', 'loadwise', 'editor');
  return path.join(
    absoluteSetting(process.env.XDG_DATA_HOME) ?? path.join(home, '.local', 'share'),
    'loadwise',
    'editor',
  );
}

export function absoluteSetting(value: string | undefined): string | undefined {
  return value && path.isAbsolute(value) ? value : undefined;
}

export function accessibleFile(file: string, executable = false): boolean {
  try {
    const stat = fs.statSync(file, { throwIfNoEntry: false });
    if (!stat?.isFile() || (!executable && stat.size === 0)) return false;
    fs.accessSync(file, executable && process.platform !== 'win32' ? fs.constants.X_OK : fs.constants.R_OK);
    return true;
  } catch {
    // A denied PATH entry must not hide a later working installation.
    return false;
  }
}

function npmCommand(): string[] {
  const currentNpm = absoluteSetting(process.env.npm_execpath);
  if (currentNpm && path.basename(currentNpm) === 'npm-cli.js' && accessibleFile(currentNpm))
    return [process.execPath, currentNpm];
  if (process.platform !== 'win32') return ['npm'];
  // Launch the npm JavaScript entry directly so paths never need cmd.exe quoting.
  const directories = [
    path.dirname(process.execPath),
    ...(process.env.PATH || '').split(path.delimiter).filter(path.isAbsolute),
  ];
  const candidates = directories.map((directory) => path.join(directory, 'node_modules', 'npm', 'bin', 'npm-cli.js'));
  for (const candidate of candidates) {
    if (accessibleFile(candidate)) return [process.execPath, candidate];
  }
  throw new Error(
    'Loadwise editor setup needs npm to prepare the language server. Install npm alongside Node.js and rerun setup.',
  );
}

export interface EditorServerCommand {
  command: string;
  args: [string, 'lsp', '--stdio'];
}

const serverPackage = path.join('node_modules', 'loadwise');
const serverCli = path.join(serverPackage, 'dist', 'bin', 'loadwise.js');

function editorServerDestination(): string {
  return path.join(
    editorDataDirectory(),
    'servers',
    [packageManifest.version, process.platform, process.arch].join('-'),
  );
}

/** The CLI of this version's per-user install, which `ensureEditorServer` prepares. */
export function editorServerCli(): string {
  return path.join(editorServerDestination(), serverCli);
}

/** A generated task can still use a previous install for this user and platform. */
export function editorServerVersion(cli: string): string | null {
  if (!path.isAbsolute(cli)) return null;
  const servers = path.dirname(editorServerDestination());
  const [install] = path.relative(servers, cli).split(path.sep);
  const suffix = `-${process.platform}-${process.arch}`;
  const platformFolder = process.platform === 'win32' ? install.toLowerCase() : install;
  if (!platformFolder.endsWith(suffix) || fileKey(cli) !== fileKey(path.join(servers, install, serverCli))) return null;
  return semver.valid(install.slice(0, -suffix.length));
}

function serverEngine(directory: string, environment = process.env): string | undefined {
  return resolveEngineBinary({ packageRoot: directory, environment, cwd: process.cwd(), readOnly: true }, false);
}

// npm packs the checkout without engine/bin. A release instead installs its pinned platform package.
export async function stageCheckoutEngine(checkout: string, installed: string): Promise<void> {
  if ('loadwiseEngine' in packageManifest || !fs.existsSync(path.join(checkout, 'engine/go.mod'))) return;
  // The editor may start outside this shell. Prefer a durable build over its temporary override.
  if (serverEngine(installed, {})) return;
  const engine = serverEngine(checkout, {});
  if (!engine) {
    if (serverEngine(installed)) return;
    throw new CliUsageError('Build the checkout engine with npm run build:engine before editor setup.');
  }
  const target = path.join(installed, 'engine', 'bin');
  await mkdir(target, { recursive: true });
  const flags = fs.constants.COPYFILE_EXCL | fs.constants.COPYFILE_FICLONE;
  await copyFile(engine, path.join(target, path.basename(engine)), flags);
}

function serverVersion(manifest: string): string | null {
  try {
    if (!accessibleFile(manifest)) return null;
    const source = readBoundedFixText(manifest, maxManifestBytes);
    if (!source) return null;
    const metadata: unknown = JSON.parse(source);
    if (!isRecord(metadata) || metadata.name !== packageManifest.name || typeof metadata.version !== 'string')
      return null;
    const version = semver.valid(metadata.version);
    if (!version || !semver.eq(version, packageManifest.version)) return version;
    // A checkout and a later release can share a version. A release must retain its own engine pins.
    if (
      'loadwiseEngine' in packageManifest &&
      !isDeepStrictEqual(metadata.loadwiseEngine, packageManifest.loadwiseEngine)
    )
      return null;
    if (!serverEngine(path.dirname(manifest))) return null;
    return version;
  } catch {
    // Do not include parser messages or machine paths in the diagnostic.
    return null;
  }
}

type ServerStatus =
  | { status: 'available'; version: string; reason?: undefined }
  | { status: 'missing' | 'incomplete' | 'mismatch'; version?: string; reason: string };

/** Setup and doctor must agree on whether a versioned installation can be used. */
export function editorServerStatus(installation = editorServerDestination()): ServerStatus {
  if (!fs.existsSync(installation)) {
    return {
      status: 'missing',
      reason:
        'For a separate language server, run loadwise editor setup --editor <name>. The VSIX bundles its own server.',
    };
  }
  const cli = path.join(installation, serverCli);
  const distribution = path.dirname(path.dirname(cli));
  const version = serverVersion(path.join(path.dirname(distribution), 'package.json'));
  const repair =
    'Move the affected per-user server installation aside, then rerun loadwise editor setup for your editor.';
  if (
    !version ||
    !accessibleFile(cli) ||
    !accessibleFile(path.join(distribution, 'lib', 'editor', 'language-server.js'))
  ) {
    return {
      status: 'incomplete',
      reason: `Server files are missing or unreadable, or the package is inconsistent. ${repair}`,
    };
  }
  if (!semver.eq(version, packageManifest.version)) {
    return { status: 'mismatch', version, reason: `The per-user server version differs from the CLI. ${repair}` };
  }
  return { status: 'available', version };
}

export async function ensureEditorServer(): Promise<EditorServerCommand> {
  const destination = editorServerDestination();
  const versions = path.dirname(destination);
  const command: EditorServerCommand = {
    command: process.execPath,
    args: [editorServerCli(), 'lsp', '--stdio'],
  };
  const existing = editorServerStatus(destination);
  if (existing.status === 'available') return command;
  if (existing.status !== 'missing') throw new CliUsageError(existing.reason);
  await mkdir(versions, { recursive: true });
  const stage = await mkdtemp(path.join(versions, '.install-'));
  try {
    const [executable, ...prefix] = npmCommand();
    // install-links packs the running distribution, including an unreleased checkout or npx install,
    // into the destination instead of linking back to an evictable package cache.
    await execute(
      executable,
      [
        ...prefix,
        'install',
        '--prefix',
        stage,
        '--install-links',
        '--global=false',
        '--prefer-offline',
        '--omit=dev',
        '--include=optional',
        '--ignore-scripts',
        '--no-bin-links',
        '--no-audit',
        '--no-fund',
        '--no-save',
        packageRoot,
      ],
      // A stalled npm can trap SIGTERM and leave setup waiting instead of falling back to the running CLI.
      { cwd: stage, windowsHide: true, timeout: installTimeoutMs, killSignal: 'SIGKILL', env: childEnvironment() },
    );
    await stageCheckoutEngine(packageRoot, path.join(stage, serverPackage));
    if (editorServerStatus(stage).status !== 'available')
      throw new CliUsageError('npm prepared an incomplete or mismatched Loadwise server. Rerun editor setup.');
    try {
      renameWithRetry(stage, destination);
    } catch (error) {
      // Concurrent setups may finish the same immutable version while this one is preparing it.
      if (editorServerStatus(destination).status !== 'available') throw error;
    }
    return command;
  } finally {
    await rm(stage, { recursive: true, force: true });
  }
}
