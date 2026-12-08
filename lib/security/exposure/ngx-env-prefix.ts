// Whether @ngx-env/builder still embeds an `NG_APP_` variable. A custom `ngxEnv.prefix` in angular.json
// is a regular expression that replaces the default, so `NG_APP_` reads count only when it matches them.
import path from 'node:path';
import { parseJsonFile } from '../../shared/system/read-json.js';

const maximumDepth = 12;

function readAngularWorkspace(fileName: string): unknown {
  let directory = path.dirname(path.resolve(fileName));
  for (;;) {
    try {
      return parseJsonFile(path.join(directory, 'angular.json'));
    } catch {
      // No readable angular.json here; the workspace may sit higher up.
    }
    const parent = path.dirname(directory);
    if (parent === directory) return undefined;
    directory = parent;
  }
}

// Every `ngxEnv.prefix` value in the workspace, or undefined when one is not a string or string list.
function configuredPrefixes(value: unknown, depth = 0): string[] | undefined {
  if (value === null || typeof value !== 'object' || depth > maximumDepth) return [];
  const found: string[] = [];
  for (const [key, child] of Object.entries(value)) {
    if (key === 'ngxEnv' && child !== null && typeof child === 'object' && 'prefix' in child) {
      const prefix: unknown = child.prefix;
      const list: unknown[] = Array.isArray(prefix) ? prefix : [prefix];
      if (!list.every((item) => typeof item === 'string')) return undefined;
      found.push(...list);
      continue;
    }
    const nested = configuredPrefixes(child, depth + 1);
    if (!nested) return undefined;
    found.push(...nested);
  }
  return found;
}

function matchesPrefix(name: string, prefix: string): boolean {
  try {
    return new RegExp(`^(?:${prefix})`).test(name);
  } catch {
    // An invalid pattern names nothing the rule can confirm.
    return false;
  }
}

function ngxEnvEmbeds(fileName: string, name: string): boolean {
  const prefixes = configuredPrefixes(readAngularWorkspace(fileName));
  if (!prefixes) return false;
  return prefixes.every((prefix) => matchesPrefix(name, prefix));
}

export { ngxEnvEmbeds };
