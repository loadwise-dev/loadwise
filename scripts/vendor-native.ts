import fs from 'node:fs';
import path from 'node:path';
import { createRequire, isBuiltin } from 'node:module';
import ts from 'typescript';
import { isPathInside } from '../lib/shared/system/path-inside.js';
import { packagePath } from '../lib/shared/package-root.js';

function nativeCompilerVersion(): string {
  const { optionalDependencies }: { optionalDependencies?: Record<string, string> } = JSON.parse(
    fs.readFileSync(packagePath('package.json'), 'utf8'),
  );
  const platforms = Object.entries(optionalDependencies ?? {}).filter(([name]) =>
    name.startsWith('@typescript/typescript-'),
  );
  const version = platforms[0]?.[1];
  if (!version) throw new Error('No native compiler platform pins found in package.json.');
  if (platforms.some(([, pin]) => pin !== version)) {
    throw new Error(
      `Native compiler platform pins disagree: ${platforms.map(([name, pin]) => `${name}@${pin}`).join(', ')}.`,
    );
  }
  return version;
}

if (!process.argv[2]) {
  throw new Error('Usage: node dist/scripts/vendor-native.js <path-to-typescript-package>');
}
const source = fs.realpathSync(process.argv[2]);
const destination = packagePath('lib/performance/vendor/typescript');
const version = nativeCompilerVersion();
const manifest = JSON.parse(fs.readFileSync(path.join(source, 'package.json'), 'utf8'));
if (manifest.name !== 'typescript' || manifest.version !== version) {
  throw new Error(`Expected the published typescript@${version} package.`);
}
const entryPoints = ['./sync', './ast', './ast/is', './ast/utils', './fs'];
const entryFiles = entryPoints.map((entry) => manifest.exports?.[entry]);
if (!entryFiles.every((entryFile) => typeof entryFile === 'string')) {
  throw new Error(`Expected exports for ${entryPoints.join(', ')} in the typescript package.`);
}

// Prepare every file beside the destination. A missing transitive import, a bad export
// or an interrupted copy must leave the installed compiler untouched.
function stageBindings(stage: string, entries: string[]): number {
  const files = new Set(['package.json', 'LICENSE', 'NOTICE.txt', 'vendor/vscode-jsonrpc/License.txt']);
  for (const entry of entries) files.add(path.normalize(entry));

  // The binding ships ESM, with CommonJS used by its JSON-RPC dependency.
  for (const relative of files) {
    const original = path.resolve(source, relative);
    const target = path.resolve(stage, relative);
    if (!isPathInside(stage, target) || !isPathInside(source, fs.realpathSync(original))) {
      throw new Error('External compiler file: ' + relative);
    }
    if (relative.endsWith('.js')) {
      const resolver = createRequire(original);
      const imports = ts.preProcessFile(fs.readFileSync(original, 'utf8'), true, true).importedFiles;
      for (const { fileName } of imports) {
        if (isBuiltin(fileName)) continue;
        const dependency = resolver.resolve(fileName);
        if (!isPathInside(source, dependency)) throw new Error('External import: ' + fileName);
        files.add(path.relative(source, dependency));
      }
    }
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.copyFileSync(original, target);
  }
  return files.size;
}

function replaceBindings(entries: string[]): number {
  fs.mkdirSync(path.dirname(destination), { recursive: true });
  const staging = fs.mkdtempSync(destination + '-stage-');
  const backup = staging + '-previous';
  try {
    const count = stageBindings(staging, entries);
    const previous = fs.existsSync(destination);
    if (previous) fs.renameSync(destination, backup);
    try {
      fs.renameSync(staging, destination);
    } catch (error) {
      // The backup is intentionally outside the staging tree in case recovery also fails.
      if (previous) {
        try {
          fs.renameSync(backup, destination);
        } catch (restoreError) {
          throw new AggregateError(
            [error, restoreError],
            'Could not restore existing bindings. Backup saved at ' + backup,
          );
        }
      }
      throw error;
    }
    if (previous) fs.rmSync(backup, { recursive: true });
    return count;
  } finally {
    fs.rmSync(staging, { recursive: true, force: true });
  }
}

const count = replaceBindings(entryFiles);
console.log(`Copied ${count} upstream TypeScript files.`);
