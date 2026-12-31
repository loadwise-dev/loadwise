import assert from 'node:assert/strict';
import fs from 'node:fs';
import { isBuiltin } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

// Everything the installed package runs: its command, its API and the GitHub Action.
const entryPoints = ['bin/loadwise', 'bin/github-action', 'lib/shared/node-scan'];

const manifest: { optionalDependencies: Record<string, string> } = JSON.parse(
  fs.readFileSync(path.join(packageRoot, 'package.json'), 'utf8'),
);
const installedPackages = new Set(Object.keys(manifest.optionalDependencies));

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

// How an entry point reaches each package, by package name, and each module.
function reachedImports() {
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
  return { packages, modules: trails };
}

test('the package runs without TypeScript and imports only what its installation brings', () => {
  const { packages, modules } = reachedImports();
  assert.ok(modules.has('lib/performance/db/cli'), 'dynamic imports are followed');
  assert.equal(packages.get('typescript'), undefined);
  const missing = [...packages].filter(([name]) => !installedPackages.has(name)).map(([, trail]) => trail);
  assert.deepEqual(missing, []);
});
