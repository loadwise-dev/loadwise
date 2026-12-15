import type { LockfilePackage } from '../types/lockfile.js';

type Manifest = Partial<
  Record<'dependencies' | 'devDependencies' | 'optionalDependencies' | 'peerDependencies', Record<string, unknown>>
>;
type YarnManifest = Manifest & { workspaces?: unknown };
interface YarnEntry {
  selectors: string[];
  dependencies: string[];
  installDependencies: string[];
  version: string;
  line: number;
  unknownEdges: boolean;
}

function descriptor(name: string, range: string): string {
  return name + '@' + range.replace(/^npm:/, '');
}

function packageSelector(value: string): { name: string; range: string } | undefined {
  const boundary = value.indexOf('@', 1);
  if (boundary < 1) return undefined;
  return { name: value.slice(0, boundary), range: value.slice(boundary + 1) };
}

function addYarnEdge(entry: YarnEntry, line: string, isPeerEdge: boolean): void {
  const edge = /^    "?([^"\s:]+)"?:?\s+(?:"([^"]+)"|(\S+))$/.exec(line);
  if (!edge) {
    entry.unknownEdges = true;
    return;
  }
  const edgeDescriptor = descriptor(edge[1], edge[2] ?? edge[3]);
  entry.dependencies.push(edgeDescriptor);
  if (!isPeerEdge) entry.installDependencies.push(edgeDescriptor);
}

function yarnEntries(text: string): YarnEntry[] {
  const entries: YarnEntry[] = [];
  let entry: YarnEntry | undefined;
  let readingEdges = false;
  let readingPeers = false;
  for (const [index, line] of text.split(/\r?\n/).entries()) {
    if (/^\S.*:$/.test(line) && !line.startsWith('#')) {
      const selectors = line
        .slice(0, -1)
        // Berry quotes a whole group, while Classic quotes individual selectors.
        // A comma in a range or locator is not followed by a package descriptor.
        .split(/,(?=\s*"?@?[^@",\s]+@)/)
        .map((part) => part.trim().replaceAll(/^"|"$/g, ''));
      entry = {
        selectors,
        dependencies: [],
        installDependencies: [],
        version: '',
        line: index + 1,
        unknownEdges: false,
      };
      entries.push(entry);
      readingEdges = false;
      readingPeers = false;
    } else if (entry && /^  \S/.test(line)) {
      const version = /^  version:? "?([^"\s]+)"?$/.exec(line);
      if (version) entry.version = version[1];
      readingEdges = /^  (?:dependencies|optionalDependencies|peerDependencies):$/.test(line);
      readingPeers = line === '  peerDependencies:';
    } else if (entry && readingEdges && line.trim() && !line.trimStart().startsWith('#')) {
      addYarnEdge(entry, line, readingPeers);
    }
  }
  return entries;
}

function reachable(selectors: string[], entries: ReadonlyMap<string, YarnEntry>) {
  const reached = new Set<YarnEntry>();
  const pending = [...selectors];
  let complete = true;
  for (let key = pending.pop(); key !== undefined; key = pending.pop()) {
    const entry = entries.get(key);
    if (!entry) {
      complete = false;
      continue;
    }
    if (reached.has(entry)) continue;
    reached.add(entry);
    if (entry.unknownEdges) complete = false;
    pending.push(...entry.dependencies);
  }
  return { reached, complete };
}

function manifestSelectors(fields: Manifest | undefined, keys: readonly (keyof Manifest)[]): string[] {
  return keys.flatMap((key) =>
    Object.entries(fields?.[key] ?? {}).flatMap(([name, range]) =>
      typeof range === 'string' ? [descriptor(name, range)] : [],
    ),
  );
}

const nonRegistryRange = /^(?:link|file|workspace|portal|git|github|https?):/;

function resolveYarnTarget(parsed: {
  name: string;
  range: string;
}): { name: string; patched: boolean; source?: string } | undefined {
  if (parsed.range.startsWith('patch:')) {
    const locator = parsed.range.slice('patch:'.length).split('#')[0];
    let decoded = locator;
    try {
      decoded = decodeURIComponent(locator);
    } catch {
      // Keep raw locator when percent-encoding is malformed.
    }
    const inner = packageSelector(decoded);
    if (!inner) return undefined;
    const innerRange = inner.range.replace(/^npm:/, '');
    if (nonRegistryRange.test(innerRange) || innerRange.startsWith('patch:')) return undefined;
    return { name: inner.name, patched: true, source: descriptor(inner.name, innerRange) };
  }
  if (nonRegistryRange.test(parsed.range)) return undefined;
  const aliasTarget = parsed.range.startsWith('npm:') ? packageSelector(parsed.range.slice(4)) : undefined;
  return { name: aliasTarget?.name ?? parsed.name, patched: false };
}

function registryTarget(entry: YarnEntry) {
  if (!entry.version) return;
  for (const selector of entry.selectors) {
    const parsed = packageSelector(selector);
    const target = parsed && resolveYarnTarget(parsed);
    if (target) return target;
  }
}

export function yarnPackages(text: string, root: string, manifest: YarnManifest | undefined): LockfilePackage[] {
  const entries = yarnEntries(text);
  const bySelector = new Map<string, YarnEntry>();
  const workspaceRoots: string[] = [];
  for (const entry of entries) {
    for (const selector of entry.selectors) {
      const parsed = packageSelector(selector);
      if (!parsed) continue;
      bySelector.set(descriptor(parsed.name, parsed.range), entry);
      // A non-root workspace may introduce production edges absent from the root manifest.
      if (parsed.range.startsWith('workspace:') && parsed.range !== 'workspace:.')
        workspaceRoots.push(descriptor(parsed.name, parsed.range));
    }
  }
  const productionRoots = manifestSelectors(manifest, ['dependencies', 'optionalDependencies', 'peerDependencies']);
  const devRoots = manifestSelectors(manifest, ['devDependencies']);
  const declaredSelectors = new Set([...productionRoots, ...devRoots]);
  const production = reachable([...productionRoots, ...workspaceRoots], bySelector);
  const development = reachable(devRoots, bySelector);
  // Classic lockfiles omit workspace declarations, so a root dev pin may also serve a workspace.
  const complete = production.complete && !(manifest?.workspaces && !/^__metadata:/m.test(text));
  const patchSources = new Set<string>();
  for (const entry of entries) {
    const source = registryTarget(entry)?.source;
    if (source) patchSources.add(source);
  }
  // Peer requirements inherit their provider from an ancestor, so they never install the source entry themselves.
  const referencedSelectors = new Set([...declaredSelectors, ...entries.flatMap((entry) => entry.installDependencies)]);
  // Berry keeps the unpatched base entry only as the patch's source; it is not installed unless something else uses it.
  const isPatchSourceOnly = (entry: YarnEntry) =>
    entry.selectors.some((selector) => patchSources.has(selector.replace(/@npm:/, '@'))) &&
    !entry.selectors.some((selector) => referencedSelectors.has(selector.replace(/@npm:/, '@')));
  return entries.flatMap((entry) => {
    const target = registryTarget(entry);
    if (!target || (!target.patched && isPatchSourceOnly(entry))) return [];
    const names = entry.selectors.flatMap((selector) => {
      const declared = packageSelector(selector);
      return declared && declaredSelectors.has(descriptor(declared.name, declared.range)) ? [declared.name] : [];
    });
    return [
      {
        name: target.name,
        version: entry.version,
        direct: names.length > 0,
        dev: complete && development.reached.has(entry) && !production.reached.has(entry),
        ...(target.patched && { patched: true }),
        line: entry.line,
        declarations: [...new Set(names)].map((name) => ({ directory: root, name })),
      },
    ];
  });
}
