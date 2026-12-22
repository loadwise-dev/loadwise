import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';
import { bannedPackages, isEngineModule } from './engine-folders.js';

// The modules that stay in TypeScript after the scan engine and the bundled compiler are removed. Each path is
// followed through every static and dynamic import of the built JavaScript, where type-only imports are erased.
const keptEntries = [
  'bin/loadwise',
  ...modulesIn('lib/shared/agent'),
  // pillar-runners is the Node `check`, which only the fallback reaches.
  ...modulesIn('lib/shared/reporting').filter((name) => name !== 'lib/shared/reporting/pillar-runners'),
  'lib/shared/baseline-command',
  'lib/shared/completion',
  'lib/shared/config',
  'lib/shared/explain',
  'lib/shared/fix/checker-fix',
  'lib/shared/fix/checker-fix-maint',
  'lib/shared/fix/checker-fix-source',
  'lib/shared/node-scan',
  'lib/shared/report-fp',
  'lib/shared/workspaces',
  ...modulesIn('lib/editor'),
  'lib/performance/db/cli',
  'lib/performance/evidence/commands',
  'lib/security/deps/cli',
];

// preProcessFile knows `require`, not the createRequire functions under other names that load a package lazily.
const lazyRequire = /\brequire[A-Z]\w*\(\s*['"]([^'"]+)['"]\s*\)/g;
// The one package of the list a kept feature needs: the polyglot scanners run on ast-grep.
const polyglotScanner = /^lib\/[a-z]+\/polyglot/;

// The one module that loads the TypeScript engine, for the runs that still select it. It is removed with that engine,
// so nothing is followed past it.
const engineFallback = 'lib/shared/js-engine-fallback';

function modulesIn(folder: string): string[] {
  return fs
    .readdirSync(path.join(packageRoot, folder))
    .filter((name) => name.endsWith('.ts') && !name.endsWith('.d.ts'))
    .map((name) => `${folder}/${name.slice(0, -'.ts'.length)}`);
}

function importsOf(moduleName: string): string[] {
  const builtFile = path.join(packageRoot, 'dist', `${moduleName}.js`);
  const source = fs.readFileSync(builtFile, 'utf8');
  const { importedFiles } = ts.preProcessFile(source, true, true);
  const lazy = [...source.matchAll(lazyRequire)].map((match) => match[1]);
  return [...importedFiles.map(({ fileName }) => fileName), ...lazy].map((fileName) => {
    if (!fileName.startsWith('.')) return fileName;
    return path.posix.join(path.posix.dirname(moduleName), fileName).replace(/\.c?js$/, '');
  });
}

function isUnvisited(moduleName: string, trails: ReadonlyMap<string, string>): boolean {
  return /^(bin|lib)\//.test(moduleName) && !moduleName.endsWith('.json') && !trails.has(moduleName);
}

function isBanned(importer: string, imported: string): boolean {
  if (!imported.startsWith('lib/')) {
    return bannedPackages.test(imported) && !(imported.startsWith('@ast-grep/') && polyglotScanner.test(importer));
  }
  return isEngineModule(imported);
}

// Every first step from a kept module into the engine or the compiler, with how an entry reaches it.
function crossings(): Map<string, string> {
  const found = new Map<string, string>();
  const trails = new Map(keptEntries.map((entry) => [entry, entry]));
  const pending = [...keptEntries];
  for (let moduleName = pending.pop(); moduleName; moduleName = pending.pop()) {
    const trail = trails.get(moduleName) ?? moduleName;
    for (const imported of importsOf(moduleName)) {
      if (isBanned(moduleName, imported)) {
        found.set(`${moduleName} -> ${imported}`, `${trail} > ${imported}`);
      } else if (imported !== engineFallback && isUnvisited(imported, trails)) {
        trails.set(imported, `${trail} > ${imported}`);
        pending.push(imported);
      }
    }
  }
  return found;
}

test('modules that stay in TypeScript do not import the scan engine or the compiler', () => {
  assert.deepEqual([...crossings().values()].sort(), [], 'move the needed constant, type or helper out of the engine');
});

test('no editor module loads the compiler, through the engine folders either', () => {
  const trails = new Map(modulesIn('lib/editor').map((entry) => [entry, entry]));
  const loaded: string[] = [];
  for (const [moduleName, trail] of trails) {
    for (const imported of importsOf(moduleName)) {
      if (bannedPackages.test(imported)) loaded.push(`${trail} > ${imported}`);
      else if (imported !== engineFallback && isUnvisited(imported, trails)) {
        trails.set(imported, `${trail} > ${imported}`);
      }
    }
  }
  assert.deepEqual(loaded, []);
});
