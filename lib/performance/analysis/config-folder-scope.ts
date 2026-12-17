// What visiting one project config decides about its folder, shared by the TypeScript and native scans.
import path from 'node:path';
import { isInScope } from './source-inputs.js';
import { fileKey } from '../../shared/system/file-key.js';
import { unconfiguredFolderSources } from '../../shared/workspaces.js';
import type { LeftOutScope } from './unscanned-javascript.js';

interface ConfigFolder {
  config: string;
  scope?: string;
  explicit?: boolean;
  excludedRoots?: ReadonlySet<string>;
}

// Sources of an unprepared folder that the scan may check with standalone defaults.
function unpreparedFolderSources(
  { config, scope, excludedRoots }: ConfigFolder,
  isComponentFile: (file: string) => boolean,
): string[] {
  return unconfiguredFolderSources(path.dirname(config), isComponentFile).filter(
    (source) => isInScope(scope, source) && !excludedRoots?.has(fileKey(source)),
  );
}

// The companion jsconfig names the JavaScript the project checks, so its folder needs no fallback.
// The standalone defaults of an unprepared folder already allow JavaScript.
function recordJavaScriptBoundary(
  scopesWithoutJs: Map<string, LeftOutScope>,
  { config, scope, explicit }: ConfigFolder,
  { companion, allowsJs, checksFolder }: { companion?: boolean; allowsJs?: boolean; checksFolder: boolean },
): void {
  const jsScope = scope ?? path.dirname(config);
  if (companion) {
    scopesWithoutJs.delete(jsScope);
    return;
  }
  if (allowsJs || checksFolder) return;
  const leftOut = scopesWithoutJs.get(jsScope) ?? { configs: [], checksLeftOut: !explicit };
  leftOut.configs.push(config);
  scopesWithoutJs.set(jsScope, leftOut);
}

export { recordJavaScriptBoundary, unpreparedFolderSources };
