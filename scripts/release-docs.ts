// Keeps the Loadwise versions named in the user-facing Markdown in step with the release in package.json.
// Usage: npm run docs:release rewrites current references (install pins, the minimum Node.js version and the
// supported line in SECURITY.md). npm run docs:release -- --check only reports. Both exit 1 while a version
// mention still needs a person: a statement measured on an older release is never rewritten, so re-verify it,
// word it as history, or add a HISTORY entry that says why it stays.

import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { packageRoot } from '../lib/shared/package-root.js';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';

interface HistoryEntry {
  file: RegExp;
  /** The phrase that holds the old version, with the g flag. Omitted when the whole file is a historic record. */
  phrase?: RegExp;
  reason: string;
}

const HISTORY: HistoryEntry[] = [
  { file: /^docs\/guides\/upgrade-0\.13\.mdx$/, reason: 'The 0.12 to 0.13 upgrade guide, with its rollback pins.' },
  { file: /^docs\/release-signatures\.md$/, reason: 'Says how each past release was signed.' },
  {
    file: /\.mdx?$/,
    phrase:
      /\b(?:[Ss]ince|From|removed in|as in)(?: version| Loadwise)? v?0\.\d+(?:\.\d+)?|\bfrom 0\.\d+\.\d+ through\b|\b0\.\d+(?:\.\d+)? (?:or|and) later\b|`v0\.\d+\.\d+` and later/g,
    reason: 'Names the release that introduced something, which stays true.',
  },
  { file: /\.mdx?$/, phrase: /upgrade-0\.13|Upgrade to 0\.13/g, reason: 'The name of the 0.13 upgrade guide page.' },
  {
    file: /^(README\.md|docs\/index\.mdx)$/,
    phrase: /\(0\.13 preview\)|local 0\.13\.0-rc\.1 build/g,
    reason: 'Dates the recorded screenshots.',
  },
  {
    file: /^docs\/(index|quickstart|troubleshooting)\.mdx$/,
    phrase: /Coming from 0\.12\?|moved from 0\.12/g,
    reason: 'Points readers of an older release to the upgrade guide.',
  },
  {
    file: /^docs\/quickstart\.mdx$/,
    phrase: /reports 0\.12/g,
    reason: 'Tells a reader how to recognize an outdated install.',
  },
  {
    file: /^docs\/quickstart\.mdx$/,
    phrase: /Loadwise 0\.7\.0 at revision/g,
    reason: 'A comparison recorded on one revision.',
  },
  {
    file: /^docs\/editor-compatibility\.mdx$/,
    phrase: /local Loadwise 0\.11\.0 builds|local builds of the 0\.10\.4 extension/g,
    reason: 'Records the builds of a dated editor check.',
  },
  {
    file: /^docs\/troubleshooting\.mdx$/,
    phrase: /at least 0\.6\.0|`0\.9\.0-rc\.1`/g,
    reason: 'The oldest project installations the editor extension accepts.',
  },
  {
    file: /^docs\/editor\.mdx$/,
    phrase: /accepts stable versions from 0\.6\.\d+|`0\.9\.0-rc\.1`/g,
    reason: 'The oldest project installations the editor extension accepts.',
  },
  {
    file: /^PERFORMANCE\.md$/,
    phrase:
      /0\.13 (?:defaults?|candidate|check|with)|ran in 0\.12\.3|0\.12\.3 (?:default|CLI)|on 0\.13|\b(?:pre|before)[- ]0\.13|0\.13-candidate|#measuring-a-013-check|0\.1\.0 through 0\.11\.0/g,
    reason: 'Dated measurements of the move to the Go engine.',
  },
  {
    file: /^ROADMAP\.md$/,
    phrase: /0\.9\.0 (?:additions|release took)|0\.13 development build|0\.13-candidate/g,
    reason: 'Dated decisions and reviews on the roadmap.',
  },
  {
    file: /^docs\/false-positives\.mdx$/,
    phrase: /0\.13 (?:candidate|development build) review|0\.13-candidate/g,
    reason: 'Dated reviews before 0.13; security has not been rescored since.',
  },
  {
    file: /^docs\/guides\/express-fastify\.mdx$/,
    phrase: /the 0\.12\.3 review/g,
    reason: 'A dated per-rule security measurement; security has not been rescored since.',
  },
];

// Releases before this minor never shipped, so a smaller 0.x number is another product's version or a duration.
const FIRST_MINOR = 5;
const VERSION = /(?<![\w.])v?(\d+)\.(\d+)(?:\.(\d+))?(-rc\.\d+)?(?!\w|\.\d)/g;
const UNIT_AFTER = /^\s*(?:s|ms|x|%|MB|MiB|GiB|seconds?)\b/;
const OPERATOR_BEFORE = /[-+*<>=]\s*$/;
// A version is another product's when that product is the last one named before it on the line.
const PRODUCTS = /loadwise|Neovim|Helix|LSP4E|LSP4IJ|Oxlint|coc\.nvim|Emacs|VS Code|TypeScript/gi;
const SECURITY_FILE = 'SECURITY.md';
const SECURITY_ROW = /^\|\s*(?:< )?\d+\.\d+(?:\.x|\.\d+)\s*\|/;
const CHANGELOG_STABLE_RELEASE = /^## \[(\d+\.\d+\.\d+)\]/m;
const ROOT_EXCLUDED = new Set(['AGENTS.md', 'CHANGELOG.md', 'CLAUDE.md']);
const README_FOLDERS = ['editor', 'examples', 'integrations'];

interface Manifest {
  version: string;
  engines: { node: string };
}

interface ReleaseDocsResult {
  /** Files whose current references are stale, relative to the root. */
  rewritten: string[];
  problems: string[];
}

function markdownFiles(rootDir: string): string[] {
  const list = (folder: string): string[] => {
    const absolute = path.join(rootDir, folder);
    if (!fs.existsSync(absolute)) return [];
    return fs
      .readdirSync(absolute, { recursive: true, encoding: 'utf8' })
      .map((name) => path.posix.join(folder, name.split(path.sep).join('/')));
  };
  const root = fs.readdirSync(rootDir).filter((name) => name.endsWith('.md') && !ROOT_EXCLUDED.has(name));
  const docs = list('docs').filter((name) => /\.mdx?$/.test(name) && !name.startsWith('docs/changelog/'));
  const readmes = README_FOLDERS.flatMap(list).filter(
    (name) => name.endsWith('README.md') && !name.includes('node_modules'),
  );
  return [...root, ...docs, ...readmes].sort((left, right) => left.localeCompare(right, 'en'));
}

const minorKey = (major: string, minor: string): number => Number(major) * 1000 + Number(minor);

// The release the documentation should name: a prerelease leaves it at the last stable one in the changelog.
function documentedVersion(rootDir: string, version: string): string {
  if (!version.includes('-')) return version;
  const changelog = path.join(rootDir, 'CHANGELOG.md');
  const stable = fs.existsSync(changelog)
    ? CHANGELOG_STABLE_RELEASE.exec(fs.readFileSync(changelog, 'utf8'))?.[1]
    : undefined;
  if (!stable) throw new Error(`CHANGELOG.md names no stable release to document while package.json has ${version}`);
  return stable;
}

function currentPins(version: string, node: string): [RegExp, string][] {
  const minor = version.split('.').slice(0, 2).join('.');
  const release = String.raw`\d+\.\d+\.\d+`;
  return [
    [new RegExp(String.raw`(?<=\bloadwise@v?)${release}(?![\w.-]*\d)`, 'g'), version],
    [new RegExp(String.raw`(?<=\brev: v)${release}`, 'g'), version],
    [new RegExp(String.raw`(?<=\brelease_tag=v)${release}`, 'g'), version],
    [new RegExp(String.raw`(?<=\bLoadwise )${release}(?= requires Node\.js)`, 'g'), version],
    [/(?<=\bThis guide covers Loadwise )\d+\.\d+/g, minor],
    [new RegExp(String.raw`(?<=\bNode\.js )${release}(?= or (?:later|newer))`, 'g'), node],
  ];
}

/** Character ranges of one line that a HISTORY entry keeps, recording which entries matched. */
function historyRanges(line: string, entries: HistoryEntry[], used: Set<HistoryEntry>): [number, number][] {
  return entries.flatMap((entry) => {
    const ranges: [number, number][] = entry.phrase
      ? [...line.matchAll(entry.phrase)].map((match) => [match.index, match.index + match[0].length])
      : [[0, line.length]];
    if (ranges.length) used.add(entry);
    return ranges;
  });
}

const within = (ranges: [number, number][], index: number): boolean =>
  ranges.some(([start, end]) => index >= start && index < end);

function rewriteLine(line: string, pins: [RegExp, string][], kept: [number, number][]): string {
  return pins.reduce(
    (text, [pattern, value]) =>
      text.replace(pattern, (found: string, offset: number) => (within(kept, offset) ? found : value)),
    line,
  );
}

function staleMentions(line: string, current: string, isSecurityRow: boolean, kept: [number, number][]): string[] {
  const [currentMajor, currentMinor, currentPatch] = current.split('.');
  const stale: string[] = [];
  for (const match of line.matchAll(VERSION)) {
    const [text, major, minor, patch, candidate] = match;
    const key = minorKey(major, minor);
    if (key < minorKey('0', String(FIRST_MINOR)) || key > minorKey(currentMajor, currentMinor)) continue;
    const isCurrent =
      key === minorKey(currentMajor, currentMinor) && (patch === undefined || patch === currentPatch) && !candidate;
    if (isCurrent || isSecurityRow || within(kept, match.index)) continue;
    // A two-part number can also be a duration or an operand, such as `Math.random() < 0.5`.
    const before = line.slice(0, match.index);
    if (patch === undefined && (UNIT_AFTER.test(line.slice(match.index + text.length)) || OPERATOR_BEFORE.test(before)))
      continue;
    const product = before.match(PRODUCTS)?.at(-1);
    if (product && product.toLowerCase() !== 'loadwise') continue;
    stale.push(text);
  }
  return stale;
}

// The new line gets its own row. Older rows and the unsupported cutoff change only after the release is live.
function withSupportedLine(text: string, version: string): string {
  const [major, minor] = version.split('.');
  const line = `${major}.${minor}.x`;
  if (text.includes(`| ${line} `)) return text;
  return text.replace(
    /^(\|[ -]+\|[ -]+\|)(\r?\n)/m,
    (_match, separator: string, newline: string) =>
      `${separator}${newline}| ${line.padEnd('Version'.length)} | Yes       |${newline}`,
  );
}

function releaseDocs(rootDir: string, write: boolean, history: HistoryEntry[] = HISTORY): ReleaseDocsResult {
  const manifest: Manifest = JSON.parse(fs.readFileSync(path.join(rootDir, 'package.json'), 'utf8'));
  const prerelease = manifest.version.includes('-');
  const current = documentedVersion(rootDir, manifest.version);
  const pins = prerelease ? [] : currentPins(current, manifest.engines.node.replace(/^>=/, ''));
  const used = new Set<HistoryEntry>();
  const rewritten: string[] = [];
  const problems: string[] = [];
  for (const file of markdownFiles(rootDir)) {
    const absolute = path.join(rootDir, file);
    const source = fs.readFileSync(absolute, 'utf8');
    const entries = history.filter((entry) => entry.file.test(file));
    const isSecurity = file === SECURITY_FILE;
    const staleLines: number[] = [];
    let text = source
      .split('\n')
      .map((line, index) => {
        const kept = historyRanges(line, entries, used);
        const next = rewriteLine(line, pins, kept);
        if (next !== line) staleLines.push(index + 1);
        // A rewrite changes lengths only after history was excluded, so the ranges are read again.
        const checked = next === line ? kept : historyRanges(next, entries, used);
        for (const version of staleMentions(next, current, isSecurity && SECURITY_ROW.test(next), checked)) {
          problems.push(
            `${file}:${index + 1}: names ${version}, but the release is ${current}. Re-verify the statement on ` +
              `${current}, word it as history, or add a HISTORY entry with a reason in scripts/release-docs.ts.`,
          );
        }
        return next;
      })
      .join('\n');
    if (isSecurity && !prerelease) {
      const withLine = withSupportedLine(text, current);
      if (withLine !== text) staleLines.push(1);
      text = withLine;
    }
    if (text === source) continue;
    rewritten.push(file);
    if (write) writeFileAtomic(absolute, text);
    else
      for (const line of staleLines)
        problems.push(`${file}:${line}: stale current reference. Run: npm run docs:release`);
  }
  for (const entry of history) {
    if (!used.has(entry))
      problems.push(`scripts/release-docs.ts: HISTORY entry matches nothing, remove it: ${entry.reason}`);
  }
  return { rewritten, problems };
}

function main(): number {
  const { values } = parseArgs({ options: { check: { type: 'boolean', default: false } } });
  const { rewritten, problems } = releaseDocs(packageRoot, !values.check);
  if (!values.check)
    console.log(rewritten.length ? `Rewrote ${rewritten.join(', ')}` : 'No current reference changed.');
  for (const problem of problems) console.error(problem);
  return problems.length ? 1 : 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) process.exitCode = main();

export { releaseDocs, HISTORY };
export type { HistoryEntry };
