// Answers that need TypeScript's own reading of a tsconfig.json, kept apart from workspace discovery so that finding
// packages does not load the compiler.
import fs from 'node:fs';
import path from 'node:path';
import * as ts from 'typescript';
import { isPathInsideOrEqual } from './system/path-inside.js';
import { isFile, isGeneratedConfigPath, projectConfig, projectConfigs } from './workspaces.js';

const missingFileCode = 6053;
const unreadableFileCode = 5083;

function isPackageRoot(directory: string): boolean {
  return isFile(path.join(directory, 'package.json')) || fs.existsSync(path.join(directory, '.git'));
}

function includesSourceUnder(config: string, directory: string): boolean {
  // An uninstalled base config still leaves the include list readable.
  const parsed = ts.getParsedCommandLineOfConfigFile(
    config,
    {},
    { ...ts.sys, onUnRecoverableConfigFileDiagnostic() {} },
  );
  return (parsed?.fileNames ?? []).some(
    (file) => /\.[cm]?[jt]sx?$/i.test(file) && !/\.d\.[cm]?ts$/i.test(file) && isPathInsideOrEqual(directory, file),
  );
}

// A folder inside a package is checked with the nearest ancestor config whose program includes
// files under it, searching no higher than the package or repository root. A folder that is itself
// that root has no ancestor config.
function coveringConfig(directory: string): string | undefined {
  let current = path.resolve(directory);
  while (!isPackageRoot(current)) {
    const parent = path.dirname(current);
    if (parent === current) return undefined;
    current = parent;
    const config = projectConfigs
      .map((name) => path.join(current, name))
      .find((candidate) => isFile(candidate) && includesSourceUnder(candidate, directory));
    if (config) return config;
  }
  return undefined;
}

// Empty changed-line scans still need project rule packs, even without a compiler program.
function sourceSettingsDirectory(project: string | undefined): string {
  const input = path.resolve(project ?? '.');
  if (isFile(input)) return path.dirname(input);
  const config = projectConfig(input) ?? coveringConfig(input);
  return config ? path.dirname(config) : input;
}

// A missing non-relative tsconfig base (`"extends": "@org/tsconfig/base.json"`) is a package that
// is not installed, and an unreadable base inside a generated folder is a project that was never prepared.
function missingPackageBase(diagnostic: ts.Diagnostic): string | undefined {
  const missing = /'([^']+)'/.exec(ts.flattenDiagnosticMessageText(diagnostic.messageText, ' '))?.[1];
  if (missing === undefined) return undefined;
  if (diagnostic.code === unreadableFileCode) return isGeneratedConfigPath(missing) ? missing : undefined;
  if (diagnostic.code !== missingFileCode) return undefined;
  return !/^(?:\.|\/|[a-z]:)/i.test(missing) ? missing : undefined;
}

export { coveringConfig, missingPackageBase, sourceSettingsDirectory };
