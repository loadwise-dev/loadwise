import fs from 'node:fs';
import path from 'node:path';
import semver from 'semver';
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import { isRecord } from '../shared/system/is-record.js';
import { isPathInsideOrEqual } from '../shared/system/path-inside.js';
import { canonicalEditor, type EditorLauncher } from './editor-launcher.js';

// The npm package does not include the desktop extension manifest. A test checks this range against it.
const required = '^1.101.0';
const maxProductBytes = 1024 * 1024;

interface HostStatus {
  status: 'unsafe' | 'wrong-editor' | 'unknown' | 'compatible' | 'incompatible';
  required: string;
  version?: string;
  api?: string;
  reason?: string;
}

function applicationDirectory(launcher: EditorLauncher): string {
  // On Windows the script path includes any build-hash directory. Unix launchers live in bin/.
  if (launcher.args.length) return path.dirname(path.dirname(fs.realpathSync.native(launcher.args[0])));
  const root = path.dirname(path.dirname(fs.realpathSync.native(launcher.executable)));
  return path.basename(root) === 'app' ? root : path.join(root, 'resources', 'app');
}

function projectFile(file: string, roots: string[]): boolean {
  return [file, fs.realpathSync.native(file)].some(
    (candidate) =>
      candidate.toLowerCase().split(path.sep).includes('node_modules') ||
      roots.some((root) => isPathInsideOrEqual(root, candidate)),
  );
}

function version(value: unknown): string | undefined {
  return typeof value === 'string' ? (semver.valid(value) ?? undefined) : undefined;
}

// These forks identify the release separately from the VS Code base in product.version.
const releaseFields = new Map([
  ['qoder', 'productVersion'],
  ['antigravity-ide', 'ideVersion'],
  ['windsurf', 'windsurfVersion'],
  ['positron', 'positronVersion'],
  ['trae', 'appVersion'],
]);

function hostVersions(editor: string, product: Record<string, unknown>) {
  const field = releaseFields.get(editor);
  const release = field && version(product[field]);
  // Cursor and Kiro store a fork release in version and use different casing for the API.
  const base = release || ['code', 'code-insiders', 'codium'].includes(editor) ? product.version : undefined;
  return {
    version: release ?? version(product.version),
    api: version(product.vscodeVersion ?? product.vsCodeVersion ?? base),
  };
}

function productId(applicationName: string): string {
  const name = applicationName.toLowerCase();
  if (name === 'devin-desktop') return 'windsurf';
  if (name === 'qoder-ide') return 'qoder';
  return canonicalEditor(name);
}

/** Verify the selected local distribution before asking its launcher for the installed extensions. */
export function doctorHost(editor: string, launcher: EditorLauncher, directory: string): HostStatus {
  const unknown: HostStatus = {
    status: 'unknown',
    required,
    reason: 'Cannot verify the editor or its VS Code API. Check Help > About and put the official CLI first on PATH.',
  };
  try {
    const roots = [directory, process.cwd()].flatMap((root) => [root, fs.realpathSync.native(root)]);
    const filename = path.join(applicationDirectory(launcher), 'product.json');
    if ([launcher.executable, ...launcher.args, filename].some((file) => projectFile(file, roots))) {
      return {
        status: 'unsafe',
        required,
        reason:
          'Skipped a project or dependency launcher. Put an editor installed outside the workspace first on PATH.',
      };
    }
    const source = readBoundedFixText(filename, maxProductBytes);
    if (!source) return unknown;
    const product: unknown = JSON.parse(source);
    if (!isRecord(product) || typeof product.applicationName !== 'string') return unknown;
    if (productId(product.applicationName) !== editor) {
      return {
        status: 'wrong-editor',
        required,
        reason: 'Launcher metadata identifies another editor. Check --editor and the order of editors on PATH.',
      };
    }
    const versions = hostVersions(editor, product);
    if (!versions.api) return { ...unknown, ...versions };
    if (!semver.satisfies(versions.api, required, { includePrerelease: true })) {
      return {
        status: 'incompatible',
        required,
        ...versions,
        reason: `Loadwise requires VS Code API ${required}. Update the editor or run loadwise editor setup --no-extension --editor ${editor}.`,
      };
    }
    return { status: 'compatible', required, ...versions };
  } catch {
    // File errors and malformed JSON may contain machine paths or arbitrary metadata.
    return unknown;
  }
}
