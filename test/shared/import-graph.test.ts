import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { packageRoot } from '../../lib/shared/package-root.js';

// The modules that stay in TypeScript after the scan engine and the bundled compiler are removed. Each path is
// followed through every static and dynamic import of the built JavaScript, where type-only imports are erased.
const keptEntries = [
  'bin/loadwise',
  ...modulesIn('lib/shared/agent'),
  ...modulesIn('lib/shared/reporting'),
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
const bannedPackages = /^(typescript|@astrojs\/compiler|@ast-grep)(\/|$)/;
const engineFolders = /^lib\/(accessibility|maintainability|performance|reliability|security|shared\/analysis)\//;
// Features inside those folders that stay: live databases, plans and traces, advisories and the polyglot scanners.
// sql/ parses the statements `perf db` explains; shared/analysis/polyglot-* belongs to the polyglot scanners.
const keptInEngineFolders =
  /^lib\/(performance\/(db|evidence|sql)\/|security\/deps\/|([a-z]+\/|shared\/analysis\/)polyglot)/;
// The one package of the list a kept feature needs: the polyglot scanners run on ast-grep.
const polyglotScanner = /^lib\/[a-z]+\/polyglot/;

// Imports that still reach the engine or the compiler, grouped by the work package that removes them. Remove a line
// when its import goes; never add one for new code.
const allowed: Record<string, true> = {
  // WP1 and WP4: the checker commands answered by the Go engine
  'lib/shared/cli-dispatch -> lib/accessibility/cli': true,
  'lib/shared/cli-dispatch -> lib/maintainability/cli': true,
  'lib/shared/cli-dispatch -> lib/performance/cli': true,
  'lib/shared/cli-dispatch -> lib/reliability/cli': true,
  'lib/shared/cli-dispatch -> lib/security/cli': true,
  // WP1: check.ts scanning, the pillar runners and the scan cache
  'lib/shared/covering-config -> typescript': true,
  'lib/shared/check-watch -> lib/shared/analysis/next-env-config': true,
  'lib/shared/reporting/pillar-runners -> lib/security/files/index': true,
  'lib/shared/reporting/pillar-runners -> lib/shared/analysis/scan-cache': true,
  'lib/shared/reporting/run-checker -> lib/shared/analysis/scan-cache': true,
  'lib/shared/reporting/spawn-checker -> lib/shared/analysis/scan-cache-sources': true,
  // The file name predicates still sit beside their checkers; none of them loads the compiler (second test).
  'lib/editor/workspace-files -> lib/security/files/config-file-names': true,
};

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

function isBanned(importer: string, imported: string): boolean {
  if (!imported.startsWith('lib/')) {
    return bannedPackages.test(imported) && !(imported.startsWith('@ast-grep/') && polyglotScanner.test(importer));
  }
  return engineFolders.test(imported) && !keptInEngineFolders.test(imported);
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
      } else if (/^(bin|lib)\//.test(imported) && !imported.endsWith('.json') && !trails.has(imported)) {
        trails.set(imported, `${trail} > ${imported}`);
        pending.push(imported);
      }
    }
  }
  return found;
}

test('modules that stay in TypeScript do not import the scan engine or the compiler', () => {
  const found = crossings();
  const unexpected = [...found].filter(([edge]) => !Object.hasOwn(allowed, edge)).map(([, trail]) => trail);
  assert.deepEqual(unexpected.sort(), [], 'move the needed constant, type or helper out of the engine');
  const removed = Object.keys(allowed).filter((edge) => !found.has(edge));
  assert.deepEqual(removed, [], 'these imports are gone: delete them from the allowed list');
});

test('no editor module loads the compiler, through the engine folders either', () => {
  const trails = new Map(modulesIn('lib/editor').map((entry) => [entry, entry]));
  const loaded: string[] = [];
  for (const [moduleName, trail] of trails) {
    for (const imported of importsOf(moduleName)) {
      if (bannedPackages.test(imported)) loaded.push(`${trail} > ${imported}`);
      else if (/^(bin|lib)\//.test(imported) && !imported.endsWith('.json') && !trails.has(imported)) {
        trails.set(imported, `${trail} > ${imported}`);
      }
    }
  }
  assert.deepEqual(loaded, []);
});
