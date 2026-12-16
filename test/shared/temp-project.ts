import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

/** The part of a test context the helpers need: a hook that runs once the test ends. */
export interface CleanupContext {
  after(cleanup: () => void): void;
}

export type ProjectFiles = Readonly<Record<string, string>>;

export interface TempProjectOptions {
  /** Writes a `package.json` boundary, unless `files` has one, so manifest lookups stop at the project. */
  isolate?: boolean;
  prefix?: string;
}

export const boundaryManifest = '{ "private": true }\n';

/**
 * The folder that holds every test project. It is resolved because macOS places os.tmpdir() under
 * the /var -> /private/var link, and Loadwise and Git report the resolved spelling.
 */
export function temporaryRoot(): string {
  // Project discovery stops at os.tmpdir(). Keep markerless fixtures below
  // that boundary even when a Windows test runner redirects TEMP and TMP.
  const base = process.env.LOCALAPPDATA ? path.join(os.tmpdir(), 'AI-Work') : os.tmpdir();
  fs.mkdirSync(base, { recursive: true });
  // Hosted Windows runners can expose a short account name in TEMP.
  // Git reports the long spelling, which only native realpath expands.
  return fs.realpathSync.native(base);
}

/** Allocate a folder for fixtures that manage their own teardown order. */
export function createTempDirectory(prefix: string, base = temporaryRoot()): string {
  return fs.mkdtempSync(path.join(base, prefix));
}

export function removeTempDirectory(directory: string): void {
  // Windows can hold a handle briefly after a child process exits, so removal retries before failing.
  fs.rmSync(directory, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
}

/** A fresh folder holding `files`, removed when the test ends. */
export function tempProject(
  context: CleanupContext,
  files: ProjectFiles = {},
  { isolate = true, prefix = 'loadwise-test-' }: TempProjectOptions = {},
): string {
  const directory = createTempDirectory(prefix);
  context.after(() => removeTempDirectory(directory));
  const contents = isolate && !('package.json' in files) ? { 'package.json': boundaryManifest, ...files } : files;
  for (const [name, text] of Object.entries(contents)) {
    const target = path.join(directory, name);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, text);
  }
  return directory;
}

/** A fresh empty folder, without a `package.json` boundary, removed when the test ends. */
export function tempDirectory(context: CleanupContext, prefix?: string): string {
  return tempProject(context, {}, { isolate: false, prefix });
}
