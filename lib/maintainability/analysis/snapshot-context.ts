import fs from 'node:fs';
import path from 'node:path';
import { isVendoredMinified } from '../../shared/analysis/execution-context.js';
import { testPathKindInProject } from '../../shared/test-paths.js';
import { readBoundedFixText } from '../../shared/fix/read-fix-text.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { isVendoredSourcePath } from './source-exclusions.js';
import type { Finding } from '../../shared/types.js';
import type { AnalyzedSource } from '../types/source-analysis.js';

export function createSourceGroups() {
  const generated = new Set<string>();
  const bundles = new Set<string>();
  function record(file: string, analysis: AnalyzedSource): void {
    if (analysis.generated) generated.add(file);
    if (analysis.bundled) bundles.add(file);
  }
  return { generated, bundles, record };
}

// A before/after tree in an archive is useful evidence only when a live counterpart exists.
function archivedCopies(files: readonly string[]): Set<string> {
  const snapshots = new Map<string, string>();
  const suffixes = new Set<string>();
  for (const file of files) {
    const match = /(?:^|\/)(?:handoffs?|archives?|snapshots?)\/(?:[^/]+\/)*?(?:before|after|baseline)\/(.+\/.+)/i.exec(
      file,
    );
    if (match) {
      snapshots.set(file, match[1]);
      suffixes.add(match[1]);
    }
  }
  const confirmed = new Set<string>();
  if (!snapshots.size) return confirmed;
  const live = new Set<string>();
  for (const file of files) {
    if (snapshots.has(file)) continue;
    let suffix = file;
    while (suffix.includes('/')) {
      if (suffixes.has(suffix)) live.add(suffix);
      suffix = suffix.slice(suffix.indexOf('/') + 1);
    }
  }
  for (const [file, suffix] of snapshots) if (live.has(suffix)) confirmed.add(file);
  return confirmed;
}

// Findings in these rules describe request-path code, so tests, seeds and operator scripts are
// context only.
const setupSourceRules = new Set(['high-branch-complexity', 'deep-control-flow', 'query-mutates-state']);
const seedSourcePattern = /(?:(?:^|\/)(?:seeds?|seeders?|scripts?)\/)|(?:(?:^|[/.-])seed\.[cm]?[jt]sx?$)/i;

function setupSourceContext(file: string, root?: string): string | undefined {
  if (testPathKindInProject(root ? path.resolve(root, file) : file, () => file))
    return 'This source is a test rather than a request path.';
  if (seedSourcePattern.test(file)) return 'This source is seed or script tooling rather than a request path.';
}

const vendorAttributionFiles = ['LICENSE', 'LICENSE.txt', 'LICENSE.md', 'NOTICE', 'NOTICE.txt', 'NOTICE.md'];
const maxVendorAttributionBytes = 8 * 1024;
const namedCopyright = /^[ \t]*(?:copyright(?:[ \t]+\(c\))?|©)[ \t]+\d{4}\b[ \t]+\p{L}/imu;

function isVendoredFlowSource(file: string, root: string | undefined): boolean {
  const normalized = normalizeSlashes(file);
  if (isVendoredMinified(path.posix.basename(normalized))) return true;
  if (!root) return false;
  const directory = path.posix.dirname(normalized);
  // Look inside an individual vendor module. A license at the vendor collection or package root
  // can cover unrelated files.
  if (!isVendoredSourcePath(directory)) return false;
  const absolute = path.join(root, directory);
  if (fs.existsSync(path.join(absolute, 'package.json'))) return false;
  return vendorAttributionFiles.some((name) => {
    const filename = path.join(absolute, name);
    try {
      if (!fs.lstatSync(filename, { throwIfNoEntry: false })?.isFile()) return false;
      const text = readBoundedFixText(filename, maxVendorAttributionBytes);
      return text !== undefined && namedCopyright.test(text);
    } catch {
      return false;
    }
  });
}

function sourceContext(
  finding: Finding,
  snapshots: ReadonlySet<string>,
  generated: ReadonlySet<string>,
  root?: string,
  bundles?: ReadonlySet<string>,
): string | undefined {
  if (setupSourceRules.has(finding.ruleId)) {
    const reason = setupSourceContext(finding.file ?? '', root);
    if (reason) return reason;
  }
  if (!['high-branch-complexity', 'deep-control-flow', 'duplicate-implementation'].includes(finding.ruleId)) return;
  if (finding.ruleId === 'duplicate-implementation') {
    const related: readonly Finding[] = Array.isArray(finding.related) ? finding.related : [];
    const sites = [finding, ...related];
    if (bundles?.size && sites.length > 1 && sites.filter((site) => !bundles.has(site.file ?? '')).length < 2)
      return 'Attributed library bundles account for the duplicate group.';
    if (
      sites.every((site) => !snapshots.has(site.file ?? '')) ||
      sites.filter((site) => !snapshots.has(site.file ?? '')).length >= 2
    )
      return;
    return 'Historical snapshot locations account for the duplicate group.';
  }
  if (bundles?.has(finding.file ?? '')) return 'This source appears to be a bundled library with upstream attribution.';
  if (generated.has(finding.file ?? '')) return 'This source is marked as generated; review the generator.';
  if (snapshots.has(finding.file ?? '')) return 'Archived before/after source has a corresponding live project file.';
  if (isVendoredFlowSource(finding.file ?? '', root)) return 'This source is vendored or minified.';
}

export { archivedCopies, sourceContext };
