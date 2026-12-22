// Which modules belong to the TypeScript scan engine and the compiler, which commands that stay in TypeScript must
// neither import (import-graph.test.ts) nor load (kept-commands-load.test.ts).
const bannedPackages = /^(typescript|@astrojs\/compiler|@ast-grep)(\/|$)/;
const engineFolders = /^lib\/(accessibility|maintainability|performance|reliability|security|shared\/analysis)\//;
// Features inside those folders that stay: live databases, plans and traces, advisories and the polyglot scanners.
// sql/ parses the statements `perf db` explains; shared/analysis/polyglot-* belongs to the polyglot scanners.
const keptInEngineFolders =
  /^lib\/(performance\/(db|evidence|sql)\/|security\/deps\/|([a-z]+\/|shared\/analysis\/)polyglot)/;

/** Whether a module, named from the package root without its extension, is removed with the engine. */
function isEngineModule(moduleName: string): boolean {
  return engineFolders.test(moduleName) && !keptInEngineFolders.test(moduleName);
}

export { bannedPackages, isEngineModule };
