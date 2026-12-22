import assert from 'node:assert/strict';
import fs from 'node:fs';
import { isBuiltin } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

// Everything the installed package runs: its command, its API, the GitHub Action and the script the engine starts.
const entryPoints = ['bin/loadwise', 'bin/github-action', 'lib/shared/node-scan', 'lib/security/deps/report-helper'];

const manifest: { dependencies: Record<string, string>; optionalDependencies: Record<string, string> } = JSON.parse(
  fs.readFileSync(path.join(packageRoot, 'package.json'), 'utf8'),
);
const installedPackages = new Set([
  ...Object.keys(manifest.dependencies),
  ...Object.keys(manifest.optionalDependencies),
]);

// Every static and dynamic import of the built JavaScript, where type-only imports are erased.
function importsOf(moduleName: string): string[] {
  const source = fs.readFileSync(path.join(packageRoot, 'dist', `${moduleName}.js`), 'utf8');
  return ts.preProcessFile(source, true, true).importedFiles.map(({ fileName }) => fileName);
}

function packageNameOf(specifier: string): string {
  return specifier
    .split('/')
    .slice(0, specifier.startsWith('@') ? 2 : 1)
    .join('/');
}

// How an entry point reaches each package, by package name.
function reachedPackages(): Map<string, string> {
  const packages = new Map<string, string>();
  const trails = new Map(entryPoints.map((entry) => [entry, entry]));
  for (const [moduleName, trail] of trails) {
    for (const imported of importsOf(moduleName)) {
      if (isBuiltin(imported)) continue;
      if (!imported.startsWith('.')) {
        packages.set(packageNameOf(imported), `${trail} > ${imported}`);
        continue;
      }
      const target = path.posix.join(path.posix.dirname(moduleName), imported).replace(/\.js$/, '');
      if (!target.endsWith('.json') && !trails.has(target)) trails.set(target, `${trail} > ${target}`);
    }
  }
  return packages;
}

test('the package runs without TypeScript and imports only what its installation brings', () => {
  const packages = reachedPackages();
  assert.ok(packages.has('yaml'), 'the entry points reach the modules that import packages');
  assert.equal(packages.get('typescript'), undefined);
  const missing = [...packages].filter(([name]) => !installedPackages.has(name)).map(([, trail]) => trail);
  assert.deepEqual(missing, []);
});
