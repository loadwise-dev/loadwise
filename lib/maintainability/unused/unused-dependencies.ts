import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import ts from 'typescript';
import { readBoundedFixText } from '../../shared/fix/read-fix-text.js';
import { isRecord } from '../../shared/system/is-record.js';
import { isPathInside } from '../../shared/system/path-inside.js';
import { packageNameOf } from '../../shared/system/text-helpers.js';
import { maxConsumerBytes } from '../analysis/source-facts.js';
import type { Finding } from '../../shared/types.js';
import type { DeclarationUsage, ModuleUsage } from '../types/module-usage.js';

const manifestFile = 'package.json';
const packageName = /^(?:@[a-z0-9][a-z0-9._-]*\/)?[a-z0-9][a-z0-9._-]*$/;
const explicitDependencies = ['dependencies', 'devDependencies', 'optionalDependencies', 'peerDependencies'] as const;
const dependencyDeclarations = new Set<string>([...explicitDependencies, 'overrides', 'resolutions']);
const packageToken = /[@a-zA-Z0-9._-]+(?:\/[@a-zA-Z0-9._-]+)*/g;
const lockfiles = /(?:^|\/)(?:package-lock\.json|npm-shrinkwrap\.json|pnpm-lock\.ya?ml|yarn\.lock|bun\.lockb?)$/i;
const binaryAssets =
  /\.(?:png|jpe?g|gif|ico|webp|avif|woff2?|ttf|otf|pdf|zip|gz|tgz|7z|rar|mp3|mp4|m4a|wav|ogg|webm|mov|wasm|sqlite3?|db|xlsx|docx|pptx|jar|exe|dll|so|dylib)$/i;
const nulByte = 0;
const utf16LittleEndianBom = 0xfffe;
const utf16BigEndianBom = 0xfeff;
// These packages can be injected into emitted output without a source-level import.
const compilerRuntimes = new Set([
  'tslib',
  '@babel/runtime',
  '@babel/runtime-corejs2',
  '@babel/runtime-corejs3',
  'core-js',
  'core-js-pure',
  'regenerator-runtime',
  '@swc/helpers',
]);
const untrackedLoader =
  /\bcreateRequire\b|\b(?:import|require(?:\s*\.\s*resolve)?)\s*\(\s*(?:`(?!\.)[^`\\\r\n]*\$\{|(['"])(?!\.)[^'"\r\n]*\1\s*\+)/u;
const manualReview = 'Check deployment, plug-in and integration usage before removing the dependency.';
const installedSections = ['dependencies', 'optionalDependencies', 'peerDependencies', 'peerDependenciesMeta'];
const variablePreload = /(?:--(?:require|import|loader)|(?:^|\s)-r)(?:[=\s]+)["']?(?:\$|%)/;

interface PackageInventory {
  inventory: readonly string[];
  usages: readonly ModuleUsage[];
  declarations: readonly DeclarationUsage[];
}

function readEvidence(filename: string): string | undefined {
  try {
    return readBoundedFixText(filename, maxConsumerBytes);
  } catch {
    return;
  }
}

// A UTF-16 script can contain NUL bytes and still name packages. Keep its usage evidence incomplete.
function isBinaryData(filename: string): boolean {
  try {
    if (fs.statSync(filename).size > maxConsumerBytes) return false;
    const bytes = fs.readFileSync(filename);
    const bom = bytes.length >= 2 ? bytes.readUInt16BE() : undefined;
    return bom !== utf16LittleEndianBom && bom !== utf16BigEndianBom && bytes.includes(nulByte);
  } catch {
    return false;
  }
}

function manifestObject(text: string | undefined): Record<string, unknown> | undefined {
  if (text === undefined) return;
  try {
    const value: unknown = JSON.parse(text.replace(/^\uFEFF/u, ''));
    if (isRecord(value)) return value;
  } catch {
    return;
  }
}

function declaredNames(manifest: Record<string, unknown>, section: string): string[] {
  const names = manifest[section];
  return isRecord(names) ? Object.keys(names).filter((name) => packageName.test(name)) : [];
}

function installedFile(root: string, directory: string, name: string): string | undefined {
  try {
    const manifest = path.join(directory, name, manifestFile);
    if (!fs.existsSync(manifest)) return;
    const filename = fs.realpathSync(manifest);
    if (isPathInside(root, filename)) return filename;
  } catch {
    return;
  }
}

function candidatesFor(root: string, manifest: Record<string, unknown>, pending: Set<string>): Set<string> {
  const dependencies = new Set(explicitDependencies.flatMap((section) => declaredNames(manifest, section)));
  const installed = new Map<string, Record<string, unknown>>();
  for (const name of dependencies) {
    const filename = installedFile(root, path.join(root, 'node_modules'), name);
    if (!filename) continue;
    const metadata = manifestObject(readEvidence(filename));
    if (!metadata) return new Set();
    installed.set(name, metadata);
    pending.add(filename);
  }
  const implied = new Set([
    ...declaredNames(manifest, 'optionalDependencies'),
    ...declaredNames(manifest, 'peerDependencies'),
  ]);
  const runtime = isRecord(manifest.dependencies) ? manifest.dependencies : {};
  return new Set(
    declaredNames(manifest, 'dependencies').filter((name) => {
      const metadata = installed.get(name);
      const target = metadata?.name;
      const range = runtime[name];
      if (typeof target !== 'string' || !metadata) return false;
      const alias = typeof range === 'string' && (range === 'npm:' + target || range.startsWith('npm:' + target + '@'));
      // A package providing a CLI can be invoked under a separate executable name or by a deployment script.
      return (
        (target === name || alias) &&
        !metadata.bin &&
        !compilerRuntimes.has(target) &&
        !implied.has(name) &&
        !target.startsWith('@types/')
      );
    }),
  );
}

function omitInstalledRequirements(root: string, pending: Set<string>, candidates: Set<string>): void {
  for (const filename of pending) {
    if (!candidates.size) return;
    const metadata = manifestObject(readEvidence(filename));
    if (!metadata) return candidates.clear();
    const directories = (createRequire(filename).resolve.paths('package') ?? []).filter((directory) =>
      isPathInside(root, directory),
    );
    const names = new Set(installedSections.flatMap((section) => declaredNames(metadata, section)));
    for (const name of names) {
      candidates.delete(name);
      const target = firstInstalledFile(root, directories, name);
      if (target) pending.add(target);
    }
  }
}

function firstInstalledFile(root: string, directories: readonly string[], name: string) {
  for (const directory of directories) {
    const target = installedFile(root, directory, name);
    if (target) return target;
  }
}

function omitTextReferences(candidates: Set<string>, text: string): void {
  for (const [token] of text.matchAll(packageToken)) {
    candidates.delete(packageNameOf(token));
    if (token.includes('node_modules/')) {
      for (const installed of token.split(/(?:^|\/)node_modules\//).slice(1))
        candidates.delete(packageNameOf(installed));
    }
  }
}

function hasCompleteEvidence(
  root: string,
  candidates: Set<string>,
  { inventory, usages, declarations }: PackageInventory,
): boolean {
  if (
    usages.some(({ dynamicUnresolved }) =>
      dynamicUnresolved.some(({ directory, absolute }) => directory === undefined && !absolute),
    )
  )
    return false;
  // Type-only, static, and literal runtime imports count, including escaped string literals the text
  // pass would otherwise miss.
  for (const source of [...usages, ...declarations]) {
    for (const { specifier } of [...source.unresolved, ...(source.uncertainTypeImports ?? [])])
      candidates.delete(packageNameOf(specifier));
  }
  for (const file of inventory) {
    if (!candidates.size) return false;
    if (file === manifestFile || lockfiles.test(file) || binaryAssets.test(file)) continue;
    const filename = path.join(root, file);
    const text = readEvidence(filename);
    if (text === undefined && isBinaryData(filename)) continue;
    if (
      text === undefined ||
      untrackedLoader.test(text) ||
      variablePreload.test(text) ||
      /\bmodule\s*\.\s*require\b/.test(text)
    )
      return false;
    if (file.endsWith('/package.json')) {
      const nested = manifestObject(text);
      if (!nested || nested.workspaces !== undefined) return false;
    }
    omitTextReferences(candidates, text);
  }
  return true;
}

function manifestFindings(text: string, names: ReadonlySet<string>): Finding[] {
  const source = ts.parseJsonText(manifestFile, text);
  const statement = source.statements[0];
  if (!statement || !ts.isExpressionStatement(statement) || !ts.isObjectLiteralExpression(statement.expression))
    return [];
  const dependencies = statement.expression.properties.find(
    (property) =>
      ts.isPropertyAssignment(property) && ts.isStringLiteral(property.name) && property.name.text === 'dependencies',
  );
  if (
    !dependencies ||
    !ts.isPropertyAssignment(dependencies) ||
    !ts.isObjectLiteralExpression(dependencies.initializer)
  )
    return [];
  return dependencies.initializer.properties.flatMap((property) => {
    if (!ts.isPropertyAssignment(property) || !ts.isStringLiteral(property.name) || !names.has(property.name.text))
      return [];
    const { line, character } = source.getLineAndCharacterOfPosition(property.name.getStart(source));
    return [
      {
        ruleId: 'unused-dependency',
        file: manifestFile,
        line: line + 1,
        column: character + 1,
        message:
          'No references to the installed runtime dependency "' + property.name.text + '" were found in this project.',
        suggestion: manualReview,
      },
    ];
  });
}

function checkUnusedDependencies(root: string, inputs: PackageInventory): Finding[] {
  const { inventory } = inputs;
  if (!inventory.includes(manifestFile)) return [];
  if (inventory.some((file) => /(?:^|\/)(?:pnpm-workspace\.yaml|lerna\.json)$/iu.test(file))) return [];
  const manifestText = readEvidence(path.join(root, manifestFile));
  const manifest = manifestObject(manifestText);
  if (manifestText === undefined || manifest?.private !== true || manifest.workspaces !== undefined) return [];

  const scripts = isRecord(manifest.scripts) ? Object.values(manifest.scripts) : [];
  if (
    scripts.some(
      (script) =>
        typeof script === 'string' && (variablePreload.test(script) || /\b(?:require|import)\s*\(/.test(script)),
    )
  )
    return [];
  const directory = fs.realpathSync(root);
  const pending = new Set<string>();
  const candidates = candidatesFor(directory, manifest, pending);
  if (inventory.some((file) => /\.[jt]sx$/i.test(file))) {
    // JSX can load the configured JSX runtime even without a literal React or Preact import.
    for (const name of ['react', 'react-dom', 'preact']) candidates.delete(name);
  }
  const usage = Object.entries(manifest).filter(([name]) => !dependencyDeclarations.has(name));
  omitTextReferences(candidates, JSON.stringify(usage));
  if (!candidates.size || !hasCompleteEvidence(root, candidates, inputs)) return [];
  omitInstalledRequirements(directory, pending, candidates);
  return manifestFindings(manifestText, candidates);
}

export { checkUnusedDependencies };
