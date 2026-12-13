import fs from 'node:fs';
import path from 'node:path';
import semver from 'semver';
import { packageManifest } from '../shared/package-root.js';
import { isRecord } from '../shared/system/is-record.js';
import { absoluteSetting, editorServerCli } from './setup-server.js';

function accessibleFile(file: string, executable = false): boolean {
  try {
    if (!fs.statSync(file, { throwIfNoEntry: false })?.isFile()) return false;
    fs.accessSync(file, executable && process.platform !== 'win32' ? fs.constants.X_OK : fs.constants.R_OK);
    return true;
  } catch {
    // A denied PATH entry must not hide a later working installation.
    return false;
  }
}

function nodeStatus(directories: string[]) {
  const required = packageManifest.engines.node;
  if (!semver.satisfies(process.versions.node, required)) {
    return { status: 'incompatible', reason: `Install Node.js ${required} and restart the editor.` };
  }
  const binary = process.platform === 'win32' ? 'node.exe' : 'node';
  if (directories.some((directory) => accessibleFile(path.join(directory, binary), true))) {
    return { status: 'available' };
  }
  return {
    status: 'missing',
    reason: 'Workspace tasks need node on PATH. Add the Node.js bin directory to PATH and restart the editor.',
  };
}

// Match setup's npm search without running a command from the workspace.
function hasNpm(directories: string[]): boolean {
  const current = absoluteSetting(process.env.npm_execpath);
  if (current && path.basename(current) === 'npm-cli.js' && accessibleFile(current)) return true;
  if (process.platform !== 'win32')
    return directories.some((directory) => accessibleFile(path.join(directory, 'npm'), true));
  return [path.dirname(process.execPath), ...directories].some((directory) =>
    accessibleFile(path.join(directory, 'node_modules', 'npm', 'bin', 'npm-cli.js')),
  );
}

function serverVersion(manifest: string): string | null {
  try {
    if (!accessibleFile(manifest)) return null;
    const metadata: unknown = JSON.parse(fs.readFileSync(manifest, 'utf8'));
    if (!isRecord(metadata) || metadata.name !== packageManifest.name || typeof metadata.version !== 'string')
      return null;
    return semver.valid(metadata.version);
  } catch {
    // Do not include parser messages or machine paths in the diagnostic.
    return null;
  }
}

function serverStatus() {
  const cli = editorServerCli();
  const distribution = path.dirname(path.dirname(cli));
  const installation = path.resolve(distribution, '../../..');
  if (!fs.existsSync(installation)) {
    return {
      status: 'missing',
      reason:
        'For a separate language server, run loadwise editor setup --editor <name>. The VSIX bundles its own server.',
    };
  }
  const version = serverVersion(path.join(path.dirname(distribution), 'package.json'));
  const repair =
    'Move the affected per-user server installation aside, then rerun loadwise editor setup for your editor.';
  if (
    !version ||
    !accessibleFile(cli) ||
    !accessibleFile(path.join(distribution, 'lib', 'editor', 'language-server.js'))
  ) {
    return { status: 'incomplete', reason: `Server files are missing or unreadable. ${repair}` };
  }
  if (!semver.eq(version, packageManifest.version)) {
    return { status: 'mismatch', version, reason: `The per-user server version differs from the CLI. ${repair}` };
  }
  return { status: 'available', version };
}

export function doctorRuntime() {
  const directories = (process.env.PATH ?? '').split(path.delimiter).filter(path.isAbsolute);
  return {
    nodePath: nodeStatus(directories),
    npm: hasNpm(directories)
      ? { status: 'available' }
      : { status: 'missing', reason: 'Install npm alongside Node.js before provisioning a per-user language server.' },
    server: serverStatus(),
  };
}
