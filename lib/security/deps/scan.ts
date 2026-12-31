// Scans a project's lockfile for packages with known vulnerabilities and reports one finding per
// package@version.
import path from 'node:path';
import { findLockfile, readLockfilePackages, createManifestLocator } from './lockfiles.js';
import { findVulnerabilities, packageKey } from './osv.js';
import { severityLevel, highestSeverity, fixedVersion, advisoryGroups } from './advisory.js';
import { advisoryMatchesInstalled } from './fixed-version.js';
import type { Finding } from '../../shared/types.js';
import type { DependencyCoverage, DependencyPathTrace, Lockfile, LockfilePackage } from '../types/lockfile.js';
import type { OsvVulnerability, VulnerabilityLookupOptions } from '../types/osv-vulnerability.js';
import { relativePosix } from '../../shared/system/posix-path.js';

const ruleId = 'dependency-known-vulnerability';
const devOnlyReason = 'development-only dependency';
const advisoryUrl = 'https://osv.dev/vulnerability/';

const installCommands: Record<string, string> = { npm: 'npm install', pnpm: 'pnpm add', yarn: 'yarn add' };
const overrideHints: Record<string, (name: string, fixed: string) => string> = {
  npm: (name, fixed) => `add "overrides": { "${name}": "${fixed}" } to package.json, then run npm install`,
  pnpm: (name, fixed) =>
    `add "pnpm": { "overrides": { "${name}": "${fixed}" } } to package.json, then run pnpm install`,
  yarn: (name, fixed) => `add "resolutions": { "${name}": "${fixed}" } to package.json, then run yarn install`,
};

function fixAdvice(
  { name, direct, declarations, patched, productionReachability }: LockfilePackage,
  aliases: string[],
  fixed: string | undefined,
  { manager, filename }: Lockfile,
) {
  if (productionReachability === 'unknown') {
    const recommendation = fixed
      ? `Review whether to update ${name} to the fixed release ${fixed}.`
      : 'Review the advisory and the lockfile before replacing or removing the package.';
    return `Production reachability is unknown. ${recommendation}`;
  }
  if (patched)
    return 'Patched via Yarn patch: protocol; confirm whether the local patch already remediates this advisory before replacing or updating the dependency.';
  if (!fixed)
    return 'The advisory records do not establish a fixed version; review the advisories, or replace or remove the package.';
  const owner = (directory: string) => relativePosix(path.dirname(filename), directory) || '.';
  const owners = [...new Set(declarations.map(({ directory }) => owner(directory)))];
  const scope = owners.some((owner) => owner !== '.') ? ` Declaring project directories: ${owners.join(', ')}.` : '';
  if (aliases.length && owners.length > 1) {
    const keys = declarations.map(
      (declaration) => `${owner(declaration.directory)}/package.json (${declaration.name})`,
    );
    return `Update the declarations resolving to ${name}@${fixed} in ${[...new Set(keys)].join(', ')}.`;
  }
  if (aliases.length)
    return `Review the npm alias ${aliases.join(', ')} and update its registry target to ${name}@${fixed}.` + scope;
  if (scope) return `Update the declaration of ${name} to ${fixed} in each listed project.` + scope;
  return direct
    ? `Fix: ${installCommands[manager]} ${name}@${fixed}`
    : `Fix: transitive dependency; ${overrideHints[manager](name, fixed)}`;
}

// A finding of the dependency scan: positioned in the lockfile or the manifest that declares the
// package.
interface DependencyFinding extends Finding {
  file: string;
  line: number;
}

function dependencyChain(trace: DependencyPathTrace): string[] {
  const dependencies = [trace.identity];
  for (let previous = trace.previous; previous; previous = previous.previous) dependencies.push(previous.identity);
  return dependencies.reverse();
}

// Keep normal enumerable, assignable report fields while sharing trace prefixes until a consumer reads them.
function deferPathField<Value>(target: object, key: string, read: () => Value): void {
  let cached: Value | undefined;
  function store(this: object, value: Value): void {
    Object.defineProperty(this, key, { value, enumerable: true, configurable: true, writable: true });
  }
  Object.defineProperty(target, key, {
    enumerable: true,
    configurable: true,
    get() {
      cached ??= read();
      if (Object.getOwnPropertyDescriptor(target, key)?.configurable) store.call(target, cached);
      return cached;
    },
    set: store,
  });
}

function buildFinding(
  entry: LockfilePackage,
  vulnerabilities: OsvVulnerability[],
  lockfile: Lockfile,
  manifestLocation: ReturnType<typeof createManifestLocator>,
): DependencyFinding {
  const advisories = advisoryGroups(vulnerabilities).map((group) => ({
    id: group[0].id,
    severity: highestSeverity(group.map(severityLevel)),
    summary: group[0].summary,
    url: advisoryUrl + group[0].id,
    // A locked release inside this alias group's own affected data is a known vulnerability, not a guess.
    matchesInstalled: advisoryMatchesInstalled(group, entry.name, entry.version, entry.ecosystem),
  }));
  // A confirmed finding takes its severity and impact only from the advisories that confirm it, so an advisory
  // whose affected data does not hold the locked version cannot raise a confirmed finding's impact.
  const confirmedAdvisories = advisories.filter((advisory) => advisory.matchesInstalled);
  const rated = confirmedAdvisories.length ? confirmedAdvisories : advisories;
  const severity = highestSeverity(rated.map((advisory) => advisory.severity));
  const impactLevel = highestSeverity(rated.map((advisory) => advisory.severity ?? 'medium'));
  const partlyConfirmed = confirmedAdvisories.length > 0 && confirmedAdvisories.length < advisories.length;
  const fixed = fixedVersion(vulnerabilities, entry.name, entry.version, entry.ecosystem);
  const aliases = [...new Set(entry.declarations.map(({ name }) => name).filter((name) => name !== entry.name))];
  const location = (entry.direct && manifestLocation(entry.declarations)) || {
    file: lockfile.filename,
    line: entry.line,
  };
  const ids = advisories.map(({ id }) => id).join(', ');
  const message =
    `${entry.name}@${entry.version} has ${advisories.length} known ${advisories.length === 1 ? 'vulnerability' : 'vulnerabilities'} ` +
    `(${ids}), highest ${partlyConfirmed ? 'confirmed' : 'known'} severity ${severity ?? 'unknown'}. ${fixAdvice(entry, aliases, fixed, lockfile)}`;
  const packageDetails = {
    name: entry.name,
    version: entry.version,
    direct: entry.direct,
    dev: entry.dev,
    ...(entry.ecosystem && { ecosystem: entry.ecosystem }),
    ...(entry.productionReachability && { productionReachability: entry.productionReachability }),
    ...(entry.patched && { patched: true }),
    ...(aliases.length && { aliases }),
  };
  const finding: DependencyFinding = {
    file: location.file,
    line: location.line,
    column: 1,
    ruleId,
    message,
    severity: severity ?? 'unknown',
    impactLevel,
    package: packageDetails,
    fixedVersion: fixed,
    advisories: advisories.map(({ matchesInstalled: _matchesInstalled, ...advisory }) => ({
      ...advisory,
      severity: advisory.severity ?? 'unknown',
    })),
  };
  // A confirmed finding stays in the default output; an unparsable version or range leaves it hidden by the strict
  // default.
  if (confirmedAdvisories.length) {
    finding.confidence = 'confirmed';
    finding.confidenceReason = partlyConfirmed
      ? `The locked version ${entry.version} is inside the affected versions of ${confirmedAdvisories.map(({ id }) => id).join(', ')}; the other advisories do not establish it.`
      : `The locked version ${entry.version} is inside the advisory's affected versions.`;
  }
  const traces = entry.dependencyPathTraces;
  if (traces?.length) {
    deferPathField(finding, 'message', () => {
      const paths = traces.map((trace) => `${trace.project}: ${dependencyChain(trace).join(' → ')}`);
      return `${message} Dependency paths: ${paths.join('; ')}.`;
    });
    deferPathField(packageDetails, 'dependencyPaths', () =>
      traces.map((trace) => ({
        project: trace.project,
        location: trace.location,
        dependencies: dependencyChain(trace),
      })),
    );
  }
  const reasons = [
    entry.dev ? devOnlyReason : undefined,
    entry.patched ? 'patched via Yarn patch: protocol' : undefined,
  ].filter(Boolean);
  if (reasons.length) finding.contextualReason = reasons.join('; ');
  return finding;
}

// `options` carries the injected fetch, cache directory and clock for tests; see osv.cjs.
async function scanDependencies(directory: string, options?: VulnerabilityLookupOptions) {
  const lockfile = findLockfile(directory);
  if (!lockfile)
    throw new Error(
      `No package-lock.json, npm-shrinkwrap.json, pnpm-lock.yaml, yarn.lock, deno.lock, bun.lock or Cargo.lock found in ${directory} or above it.`,
    );
  let skippedIdentities = 0;
  const packages = readLockfilePackages(lockfile, (count) => (skippedIdentities += count));
  const vulnerable = await findVulnerabilities(packages, options);
  const manifestLocation = createManifestLocator(path.dirname(lockfile.filename));
  const findings = packages
    .flatMap((entry) => {
      const vulnerabilities = vulnerable.get(packageKey(entry));
      return vulnerabilities ? [buildFinding(entry, vulnerabilities, lockfile, manifestLocation)] : [];
    })
    .sort((left, right) => left.file.localeCompare(right.file) || left.line - right.line);
  return {
    scannedFiles: 1,
    scannedPackages: packages.length,
    dependencyCoverage: {
      lockfile: lockfile.filename,
      manager: lockfile.manager,
      skippedIdentities,
    } satisfies DependencyCoverage,
    findings,
  };
}

function incompleteDependencyCoverage(
  { dependencyCoverage, scannedPackages }: { dependencyCoverage?: DependencyCoverage; scannedPackages?: number },
  requireEveryIdentity = false,
): string | undefined {
  if (!dependencyCoverage) return;
  const skipped = dependencyCoverage.skippedIdentities;
  if (skipped === 0) return;
  if (scannedPackages === 0) return `none of the package identities in ${dependencyCoverage.lockfile} could be checked`;
  if (requireEveryIdentity)
    return `the dependency scan skipped ${skipped} ${skipped === 1 ? 'identity' : 'identities'} in ${dependencyCoverage.lockfile}`;
}

export { scanDependencies, incompleteDependencyCoverage };
