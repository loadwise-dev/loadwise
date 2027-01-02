// Keeps the rule index in README.md and the Mintlify docs site in step with the one-page-per-rule docs in
// docs/rules/.
// Usage: npm run docs:rules rewrites each marker block in README.md and the docs site guide pages, and the
// Rules tab and legacy rule redirects of docs/docs.json. It also refreshes selected editor examples in canonical
// rule pages. npm run docs:rules -- --check exits 1 when any generated content is stale.
// A README marker block looks like
//   <!-- loadwise:rules:start checker=reliability group=migration-safety -->
//   <!-- loadwise:rules:end -->
// and holds one anchored link per rule page with that checker and group slug. MDX rejects
// HTML comments, so a guide page (docs/**/*.mdx) marks its block with MDX comments instead
//   {/* loadwise:rules:start checker=reliability group=migration-safety */}
//   {/* loadwise:rules:end */}
// and holds one link per rule page. The Rules tab lists every page by checker, then by group in README order.

import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import prettier from 'prettier';
import {
  impactByRule as accessibilityImpact,
  descriptionByRule as accessibilityDescriptions,
} from '../lib/shared/rules/accessibility/rule-ids.js';
import { exampleFor as accessibilityExample } from '../lib/editor/accessibility-examples.js';
import { exampleFor as maintainabilityExample } from '../lib/editor/maintainability-examples.js';
import { exampleFor as performanceExample } from '../lib/editor/performance-examples.js';
import { exampleFor as reliabilityExample } from '../lib/editor/reliability-examples.js';
import { exampleFor as securityExample } from '../lib/editor/security-examples.js';
import {
  impactByRule as maintainabilityImpact,
  descriptionByRule as maintainabilityDescriptions,
} from '../lib/shared/rules/maintainability/rule-ids.js';
import {
  databaseRules,
  impactByRule as performanceImpact,
  descriptionByRule as performanceDescriptions,
  polyglotRules as performancePolyglotRules,
} from '../lib/shared/rules/performance/rule-ids.js';
import {
  impactByRule as reliabilityImpact,
  descriptionByRule as reliabilityDescriptions,
  polyglotRules as reliabilityPolyglotRules,
} from '../lib/shared/rules/reliability/rule-ids.js';
import { descriptionByRule as securityDescriptions } from '../lib/shared/rules/security/rule-descriptions.js';
import { repositoryUrl, undocumentedRules } from '../lib/shared/reporting/rule-docs.js';
import {
  impactByRule as securityImpact,
  polyglotRules as securityPolyglotRules,
  securityRules,
} from '../lib/shared/rules/security/rule-ids.js';
import {
  additionalConfirmation,
  defaultAdmittedRules,
  isRuleHiddenByDefault,
  reviewFirstRules,
  shownWhenConfirmed,
} from '../lib/shared/review-first-rules.js';
import { packageRoot } from '../lib/shared/package-root.js';
import { writeResolvedFileAtomic } from '../lib/shared/system/atomic-write.js';
import { isRecord } from '../lib/shared/system/is-record.js';

const CHECKERS = ['performance', 'reliability', 'maintainability', 'security', 'accessibility'] as const;
type Checker = (typeof CHECKERS)[number];

const FIXABLE_VALUES = ['none', 'inline', 'manual'] as const;
type Fixable = (typeof FIXABLE_VALUES)[number];

const RULE_DOCS_DIR = 'docs/rules';
const RULE_ALIAS_MARKER = '<!-- loadwise:rule-alias -->';
const FRONTMATTER_PATTERN = /^---\n([\s\S]*?)\n---\n([\s\S]*)$/;
const MARKER_PATTERN =
  /<!-- loadwise:rules:start checker=([a-z]+) group=([a-z0-9-]+) -->[\s\S]*?<!-- loadwise:rules:end -->/g;
const SITE_DIR = 'docs';
const SITE_CONFIG = 'docs/docs.json';
const SITE_RULES_TAB = 'Rules';
const SITE_MARKER_PATTERN =
  /\{\/\* loadwise:rules:start checker=([a-z]+) group=([a-z0-9-]+) \*\/\}[\s\S]*?\{\/\* loadwise:rules:end \*\/\}/g;
// Characters that start markup, an expression or emphasis or a link in MDX prose.
const MDX_SPECIAL_PATTERN = /[\\<>{}*_[\]]/g;
const EXAMPLE_HEADING = '## Example from the editor';
const CONFIGURATION_HEADING = /^## Configuration\r?$/m;
const EXAMPLE_SECTION_PATTERN = /(?:^|\r?\n)## Example from the editor\r?\n[\s\S]*?(?=\r?\n## |$)/;
const EXAMPLE_FENCE = '```';
const exampleByChecker = {
  accessibility: accessibilityExample,
  maintainability: maintainabilityExample,
  performance: performanceExample,
  reliability: reliabilityExample,
  security: securityExample,
};
// Prefer examples whose language and applicability can be determined without diagnostic context.
const publishedExampleLanguages = new Map([
  ['a11y-img-missing-alt', 'html'],
  ['array-repeated-membership', 'typescript'],
  ['dependency-cycle', 'typescript'],
  ['insecure-random-for-secret', 'typescript'],
  ['python-copy-growing-list', 'python'],
  ['swallowed-error', 'typescript'],
  ['typeorm-transaction-in-loop', 'typescript'],
]);

// Each rule page states whether its findings show by default, at the end of its "What it flags" section.
const HIDDEN_BY_DEFAULT_LINK = '[Rules hidden by default](/false-positives#rules-hidden-by-default)';
const VISIBILITY_PARAGRAPH = /\n\nThis rule is (?:hidden|shown) by default\b.*\n*$/;
const WHAT_IT_FLAGS_HEADING = '## What it flags\n';
// Only `loadwise perf db` reports these, and it reads neither the Loadwise config nor the default-hiding policy.
const databaseOnlyRules: ReadonlySet<string> = new Set(databaseRules);
// Only the `polyglot` subcommands run these, so `check` and `agent triage` never list them.
const polyglotCommandByRule: ReadonlyMap<string, string> = new Map([
  ...performancePolyglotRules.map((ruleId) => [ruleId, 'perf'] as const),
  ...reliabilityPolyglotRules.map((ruleId) => [ruleId, 'rel'] as const),
  ...securityPolyglotRules.map((ruleId) => [ruleId, 'sec'] as const),
]);
// engine/internal/polyglotcli runs these only with `--all-findings`, whatever `rules` says.
const allFindingsOnlyRules: ReadonlySet<string> = new Set([
  'go-http-call-without-deadline',
  'python-requests-without-timeout',
]);

const visibilityText = {
  admitted: `This rule is shown by default: labelled sites from projects Loadwise was not tuned on admitted it. See ${HIDDEN_BY_DEFAULT_LINK}.`,
  unproven: `This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with \`--all-findings\` and in \`loadwise agent triage --include-review-first\`, which lists findings the rule marks \`confidence: "confirmed"\` first. Set it to \`"warn"\` or \`"error"\` under \`rules\` in the Loadwise config to show it by default. See ${HIDDEN_BY_DEFAULT_LINK}.`,
  reviewFirst: `This rule is hidden by default because it is often wrong without project context that Loadwise cannot see. Show its findings with \`--all-findings\`, or set it to \`"warn"\` or \`"error"\` under \`rules\` in the Loadwise config to show it by default. See ${HIDDEN_BY_DEFAULT_LINK}.`,
};

function databaseVisibility(ruleId: string): string {
  return `This rule is shown by default by \`loadwise perf db\`, the only command that reports it. The \`rules\` setting in the Loadwise config does not apply to it: pass \`--ignore ${ruleId}\` to leave it out. Lower-confidence findings appear only with \`--all-findings\`.`;
}

function polyglotVisibility(ruleId: string, checker: string): string {
  const only = `\`loadwise check\` and \`loadwise agent triage\` do not run it. Only \`loadwise ${checker} polyglot <paths...>\` does, and it needs the optional ast-grep program.`;
  if (allFindingsOnlyRules.has(ruleId))
    return `This rule is hidden by default. ${only} It runs only with \`--all-findings\`, even when \`rules\` sets it to \`"warn"\` or \`"error"\`.`;
  return `This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. ${only} Add \`--all-findings\` to see its findings, or set it to \`"warn"\` or \`"error"\` under \`rules\` in the Loadwise config. See ${HIDDEN_BY_DEFAULT_LINK}.`;
}

function visibilityFor(ruleId: string): string | undefined {
  if (databaseOnlyRules.has(ruleId)) return databaseVisibility(ruleId);
  const polyglotChecker = polyglotCommandByRule.get(ruleId);
  if (polyglotChecker && isRuleHiddenByDefault(ruleId)) return polyglotVisibility(ruleId, polyglotChecker);
  if (reviewFirstRules.has(ruleId)) return visibilityText.reviewFirst;
  if (defaultAdmittedRules.has(ruleId)) return visibilityText.admitted;
  if (!isRuleHiddenByDefault(ruleId)) return undefined;
  const proof = shownWhenConfirmed.get(ruleId);
  if (!proof) return visibilityText.unproven;
  const alternative = additionalConfirmation.get(ruleId);
  if (alternative) {
    return `This rule is shown by default for two confirmed patterns. ${proof} ${alternative} Other findings appear with \`--all-findings\`. See ${HIDDEN_BY_DEFAULT_LINK}.`;
  }
  return `This rule is hidden by default except when Loadwise confirms the following behavior. ${proof} Other findings appear with \`--all-findings\`. See ${HIDDEN_BY_DEFAULT_LINK}.`;
}

/** The page text with its visibility paragraph regenerated; `text` uses LF line endings. */
function withVisibility(text: string, ruleId: string): string {
  const sectionStart = text.indexOf(WHAT_IT_FLAGS_HEADING);
  if (sectionStart === -1) return text;
  const nextHeading = text.indexOf('\n## ', sectionStart + WHAT_IT_FLAGS_HEADING.length);
  const sectionEnd = nextHeading === -1 ? text.length : nextHeading;
  // Similar wording in examples and authored notes is not a generated notice.
  const section = text.slice(sectionStart, sectionEnd);
  const body = section.replace(VISIBILITY_PARAGRAPH, '');
  const paragraph = visibilityFor(ruleId);
  if (!paragraph && body === section) return text;
  const notice = paragraph ? '\n\n' + paragraph : '';
  return text.slice(0, sectionStart) + body.trimEnd() + notice + '\n' + text.slice(sectionEnd);
}

interface NavigationGroup {
  group: string;
  pages: (string | NavigationGroup)[];
}

interface RuleRecord {
  id: string;
  checker: Checker;
  impact: string;
  description: string;
}

interface RulePage {
  route: string;
  id: string;
  title: string;
  description: string;
  checker: string;
  group: string;
  impact: string;
  fixable: string;
  related: string[];
  body: string;
}

interface RulePageEntry {
  file: string;
  page: RulePage;
  source: string;
}

interface GeneratedRuleDoc {
  source: string;
  text: string;
}

const isChecker = (value: string): value is Checker => CHECKERS.some((checker) => checker === value);
// Exported for tests: docs-sync checks each page's `fixable` value with it.
const isFixable = (value: string): value is Fixable => FIXABLE_VALUES.some((fixable) => fixable === value);

function recordsFor(
  checker: Checker,
  ruleIds: readonly string[],
  impacts: Readonly<Record<string, string>>,
  descriptions: Readonly<Record<string, string>>,
): RuleRecord[] {
  return ruleIds
    .filter((id) => !undocumentedRules.has(id))
    .map((id) => {
      const impact = impacts[id];
      const description = descriptions[id];
      if (!impact || !description) throw new Error(`${checker} rule ${id} has no impact or description`);
      return { id, checker, impact, description };
    });
}

// The registered rules of all five checkers, the ids that need a page.
function readRegistry(): RuleRecord[] {
  const records = [
    ...recordsFor('performance', Object.keys(performanceImpact), performanceImpact, performanceDescriptions),
    ...recordsFor('reliability', Object.keys(reliabilityImpact), reliabilityImpact, reliabilityDescriptions),
    ...recordsFor(
      'maintainability',
      Object.keys(maintainabilityImpact),
      maintainabilityImpact,
      maintainabilityDescriptions,
    ),
    ...recordsFor('accessibility', Object.keys(accessibilityImpact), accessibilityImpact, accessibilityDescriptions),
    ...recordsFor('security', [...securityRules, ...securityPolyglotRules], securityImpact, securityDescriptions),
  ];
  const seen = new Set<string>();
  for (const { id } of records) {
    if (seen.has(id)) throw new Error(`Rule id ${id} is registered twice`);
    seen.add(id);
  }
  return records;
}

function parseFrontmatterValue(raw: string): string | string[] {
  if (raw.startsWith('"')) {
    const parsed: unknown = JSON.parse(raw);
    if (typeof parsed !== 'string') throw new Error(`Expected a string, got ${raw}`);
    return parsed;
  }
  if (raw.startsWith('[')) {
    if (!raw.endsWith(']')) throw new Error(`Unterminated frontmatter list: ${raw}`);
    return raw
      .slice(1, -1)
      .split(',')
      .map((item) => item.trim())
      .filter(Boolean);
  }
  return raw;
}

function frontmatterText(fields: Map<string, string | string[]>, key: string, file: string): string {
  const value = fields.get(key);
  if (typeof value !== 'string' || !value) throw new Error(`${file}: frontmatter needs a text value for "${key}"`);
  return value;
}

function parsePage(file: string, text: string): RulePage {
  const match = FRONTMATTER_PATTERN.exec(text.replaceAll('\r\n', '\n'));
  if (!match) throw new Error(`${file}: expected frontmatter between --- lines`);
  const fields = new Map<string, string | string[]>();
  for (const line of match[1].split('\n')) {
    const separator = line.indexOf(': ');
    if (separator === -1) throw new Error(`${file}: cannot read frontmatter line "${line}"`);
    const key = line.slice(0, separator);
    if (fields.has(key)) throw new Error(`${file}: duplicate frontmatter key "${key}"`);
    fields.set(key, parseFrontmatterValue(line.slice(separator + 2)));
  }
  const related = fields.get('related') ?? [];
  if (typeof related === 'string') throw new Error(`${file}: "related" must be a list`);
  const id = frontmatterText(fields, 'id', file);
  const checker = frontmatterText(fields, 'checker', file);
  if (!isChecker(checker)) throw new Error(`${file}: unknown checker "${checker}"`);
  const flatFile = `${id}.md`;
  const categorizedFile = `${checker}/${flatFile}`;
  if (file !== flatFile && file !== categorizedFile) {
    throw new Error(`${file}: expected ${flatFile} or ${categorizedFile}`);
  }
  return {
    route: `rules/${file.slice(0, -3)}`,
    id,
    title: frontmatterText(fields, 'title', file),
    description: frontmatterText(fields, 'description', file),
    checker,
    group: frontmatterText(fields, 'group', file),
    impact: frontmatterText(fields, 'impact', file),
    fixable: frontmatterText(fields, 'fixable', file),
    related,
    body: match[2],
  };
}

function readPages(rootDir: string): RulePageEntry[] {
  const pagesDir = path.join(rootDir, RULE_DOCS_DIR);
  const files = fs
    .readdirSync(pagesDir, { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile() && entry.name.endsWith('.md'))
    .map((entry) => path.relative(pagesDir, path.join(entry.parentPath, entry.name)).split(path.sep).join('/'))
    .sort();
  const pages = new Map<string, RulePageEntry>();
  const aliases = new Map<string, string>();
  for (const file of files) {
    const source = fs.readFileSync(path.join(pagesDir, file), 'utf8');
    if (source.startsWith(RULE_ALIAS_MARKER)) {
      aliases.set(file, source.replaceAll('\r\n', '\n'));
      continue;
    }
    const page = parsePage(file, source);
    if (pages.has(page.id)) throw new Error(`${RULE_DOCS_DIR}/${file}: duplicate rule page for ${page.id}`);
    pages.set(page.id, { file, page, source });
  }
  for (const [file, text] of aliases) {
    const id = file.slice(0, -3);
    const target = pages.get(id)?.file;
    if (
      !target ||
      !target.includes('/') ||
      text !== `${RULE_ALIAS_MARKER}\n\n[Read the \`${id}\` rule](${target}).\n`
    ) {
      throw new Error(`${RULE_DOCS_DIR}/${file}: expected a rule alias linking to its categorized page`);
    }
  }
  return [...pages.values()];
}

const groupSlug = (group: string): string =>
  group
    .toLowerCase()
    .replaceAll(/[^a-z0-9]+/g, '-')
    .replaceAll(/^-|-$/g, '');

function indexBlock(checker: string, groupKey: string, pages: readonly RulePage[]): string {
  const linksByInitial = new Map<string, string[]>();
  for (const { id, route } of groupPages(checker, groupKey, pages)) {
    const initial = id.charAt(0);
    const links = linksByInitial.get(initial) ?? [];
    links.push(`<a id="${id}"></a>[\`${id}\`](${repositoryUrl}/blob/main/${SITE_DIR}/${route}.md)`);
    linksByInitial.set(initial, links);
  }
  if (!linksByInitial.size) throw new Error(`README marker checker=${checker} group=${groupKey} matches no rule page`);
  return [
    `<!-- loadwise:rules:start checker=${checker} group=${groupKey} -->`,
    '',
    [...linksByInitial.values()].map((links) => links.join(' · ')).join(' ·\n'),
    '',
    '<!-- loadwise:rules:end -->',
  ].join('\n');
}

// A missing end marker can make a block consume authored text up to the next block's end.
function checkRuleMarkers(file: string, text: string, blockPattern: RegExp): void {
  const markers = text.match(/(?:<!--|\{\/\*) loadwise:rules:(?:start checker=|end\b)/g);
  if (!markers) return;
  const blocks = text.match(blockPattern) ?? [];
  if (markers.length !== blocks.length * 2) throw new Error(`${file}: nested or unpaired rule markers`);
}

// Pages that no README marker covers would be missing from the index, so they fail the build.
function uncoveredPages(readme: string, pages: readonly RulePage[]): string[] {
  const covered = new Set([...readme.matchAll(MARKER_PATTERN)].map((match) => `${match[1]}/${match[2]}`));
  return pages.filter((page) => !covered.has(`${page.checker}/${groupSlug(page.group)}`)).map((page) => page.id);
}

async function renderReadme(readmePath: string, readme: string, pages: readonly RulePage[]): Promise<string> {
  checkRuleMarkers(readmePath, readme, MARKER_PATTERN);
  const uncovered = uncoveredPages(readme, pages);
  if (uncovered.length > 0) {
    throw new Error(`No README marker block covers the checker and group of: ${uncovered.join(', ')}`);
  }
  const withSummary = readme.replace(
    /<summary><strong>Explore \d+ rules across \d+ checkers<\/strong><\/summary>/,
    `<summary><strong>Explore ${pages.length} rules across ${CHECKERS.length} checkers</strong></summary>`,
  );
  const withIndex = withSummary.replaceAll(MARKER_PATTERN, (_block, checker: string, groupKey: string) =>
    indexBlock(checker, groupKey, pages),
  );
  const options = (await prettier.resolveConfig(readmePath)) ?? {};
  return prettier.format(withIndex, { ...options, filepath: readmePath });
}

const sortById = (pages: readonly RulePage[]): RulePage[] =>
  [...pages].sort((left, right) => (left.id < right.id ? -1 : left.id > right.id ? 1 : 0));

const groupPages = (checker: string, groupKey: string, pages: readonly RulePage[]): RulePage[] =>
  sortById(pages.filter((page) => page.checker === checker && groupSlug(page.group) === groupKey));

// Escapes MDX markup characters outside inline code, so a description renders as plain text.
const escapeMdx = (text: string): string =>
  text
    .split(/(`[^`]*`)/)
    .map((part, index) => (index % 2 === 1 ? part : part.replaceAll(MDX_SPECIAL_PATTERN, '\\$&')))
    .join('');

async function renderRuleExamples(
  rootDir: string,
  entries: readonly RulePageEntry[],
): Promise<Map<string, GeneratedRuleDoc>> {
  const pending = new Set(publishedExampleLanguages.keys());
  const outputs = new Map<string, GeneratedRuleDoc>();
  for (const { file, page, source } of entries) {
    const language = publishedExampleLanguages.get(page.id);
    const relative = `${RULE_DOCS_DIR}/${file}`;
    const newline = source.includes('\r\n') ? '\r\n' : '\n';
    let next = language || page.body.includes(EXAMPLE_HEADING) ? source.replace(EXAMPLE_SECTION_PATTERN, '') : source;
    if (language) {
      const filename = path.join(rootDir, relative);
      const example = isChecker(page.checker) ? exampleByChecker[page.checker](page.id, language, '') : undefined;
      if (
        !example?.code.trim() ||
        !/^[a-z0-9-]+$/.test(example.language) ||
        [example.code, example.before].some((code) => code?.includes(EXAMPLE_FENCE))
      ) {
        throw new Error(`${relative}: missing or unsupported editor example for ${language}`);
      }
      if (!CONFIGURATION_HEADING.test(next))
        throw new Error(`${relative}: expected a Configuration heading for the editor example`);
      const fenced = (code: string): string =>
        [EXAMPLE_FENCE + example.language, code.trim(), EXAMPLE_FENCE].join('\n');
      const section = [
        EXAMPLE_HEADING,
        ...(example.before ? ['### Flagged example', fenced(example.before), '### Possible rewrite'] : []),
        fenced(example.code),
        ...[example.note, example.review].filter((note): note is string => Boolean(note)).map(escapeMdx),
      ].join('\n\n');
      // Format only generated Markdown so authored content retains its exact bytes.
      const options = (await prettier.resolveConfig(filename)) ?? {};
      const formatted = await prettier.format(section, { ...options, filepath: filename, endOfLine: 'lf' });
      next = next.replace(CONFIGURATION_HEADING, (heading) => formatted.replaceAll('\n', newline) + newline + heading);
      pending.delete(page.id);
    }
    const current = next.replaceAll('\r\n', '\n');
    outputs.set(relative, { source, text: withVisibility(current, page.id).replaceAll('\n', newline) });
  }
  if (pending.size) throw new Error(`Cannot find the rule pages for editor examples: ${[...pending].join(', ')}`);
  return outputs;
}

function writeRuleDoc(filename: string, { source, text }: GeneratedRuleDoc): void {
  writeResolvedFileAtomic(filename, text, () => {
    if (fs.readFileSync(filename, 'utf8') !== source) {
      throw new Error(`Rule page changed during generation: ${filename}. Run npm run docs:rules again.`);
    }
  });
}

function siteBlock(checker: string, groupKey: string, pages: readonly RulePage[]): string {
  const items = groupPages(checker, groupKey, pages).map(
    (page) => `- [\`${page.id}\`](/${page.route}) (${page.impact}): ${escapeMdx(page.description)}`,
  );
  if (items.length === 0)
    throw new Error(`Guide page marker checker=${checker} group=${groupKey} matches no rule page`);
  return [
    `{/* loadwise:rules:start checker=${checker} group=${groupKey} */}`,
    '',
    ...items,
    '',
    '{/* loadwise:rules:end */}',
  ].join('\n');
}

// The guide pages of the docs site, as posix paths relative to the site root. Rule pages are .md.
function siteGuideFiles(rootDir: string): string[] {
  return fs
    .readdirSync(path.join(rootDir, SITE_DIR), { recursive: true, encoding: 'utf8' })
    .map((name) => name.split(path.sep).join('/'))
    .filter((name) => name.endsWith('.mdx'))
    .sort();
}

// Rewrites the rule link blocks of every guide page; each rule page must be linked from one block.
async function renderSitePages(rootDir: string, pages: readonly RulePage[]): Promise<Map<string, GeneratedRuleDoc>> {
  const rendered = new Map<string, GeneratedRuleDoc>();
  const covered = new Set<string>();
  for (const name of siteGuideFiles(rootDir)) {
    const filePath = path.join(rootDir, SITE_DIR, name);
    const source = fs.readFileSync(filePath, 'utf8');
    const text = source.replaceAll('\r\n', '\n');
    checkRuleMarkers(name, text, SITE_MARKER_PATTERN);
    let hasMarkers = false;
    const withLinks = text.replaceAll(SITE_MARKER_PATTERN, (_block, checker: string, groupKey: string) => {
      hasMarkers = true;
      covered.add(`${checker}/${groupKey}`);
      return siteBlock(checker, groupKey, pages);
    });
    if (!hasMarkers) continue;
    const options = (await prettier.resolveConfig(filePath)) ?? {};
    rendered.set(name, { source, text: await prettier.format(withLinks, { ...options, filepath: filePath }) });
  }
  const uncovered = pages.filter((page) => !covered.has(`${page.checker}/${groupSlug(page.group)}`));
  if (uncovered.length > 0) {
    throw new Error(
      `No guide page marker block covers the checker and group of: ${uncovered.map((page) => page.id).join(', ')}`,
    );
  }
  return rendered;
}

const checkerLabel = (checker: Checker): string => checker.charAt(0).toUpperCase() + checker.slice(1);

// One navigation group per checker; its rule groups follow the README marker order and pages sort by id.
// A checker with a single rule group lists its pages directly.
function ruleNavigation(readme: string, pages: readonly RulePage[]): NavigationGroup[] {
  const groupKeys = [...new Set([...readme.matchAll(MARKER_PATTERN)].map((match) => `${match[1]}/${match[2]}`))];
  return CHECKERS.map((checker) => {
    const groups = groupKeys
      .filter((key) => key.startsWith(`${checker}/`))
      .map((key) => groupPages(checker, key.slice(checker.length + 1), pages))
      .filter((members) => members.length > 0)
      .map((members) => ({ group: members[0].group, pages: members.map((page) => page.route) }));
    return { group: checkerLabel(checker), pages: groups.length === 1 ? groups[0].pages : groups };
  }).filter((checkerGroup) => checkerGroup.pages.length > 0);
}

function ruleRedirects(existing: unknown, pages: readonly RulePage[]): unknown[] {
  const generated = sortById(pages)
    .filter(({ id, route }) => route !== `rules/${id}`)
    .map(({ id, route }) => ({ source: `/rules/${id}`, destination: `/${route}` }));
  const sources = new Set(generated.map(({ source }) => source));
  const current: unknown[] = Array.isArray(existing) ? existing : [];
  const otherRedirects = current.filter((redirect) => {
    if (!isRecord(redirect) || typeof redirect.source !== 'string') return true;
    const id = /^\/rules\/([a-z0-9-]+)$/.exec(redirect.source)?.[1];
    if (
      id !== undefined &&
      Object.keys(redirect).length === 2 &&
      CHECKERS.some((checker) => redirect.destination === `/rules/${checker}/${id}`)
    )
      return false;
    if (sources.has(redirect.source))
      throw new Error(`${SITE_CONFIG} has a conflicting redirect for ${redirect.source}`);
    return true;
  });
  return [...otherRedirects, ...generated];
}

// Replaces the Rules navigation and its generated legacy redirects in docs.json.
async function renderSiteConfig(
  configPath: string,
  configText: string,
  readme: string,
  pages: readonly RulePage[],
): Promise<string> {
  const config: unknown = JSON.parse(configText);
  if (!isRecord(config)) throw new Error(`${SITE_CONFIG} must be a JSON object`);
  const navigation = config.navigation;
  const tabs: unknown = isRecord(navigation) ? navigation.tabs : undefined;
  const rulesTab = Array.isArray(tabs)
    ? tabs.find((tab: unknown) => isRecord(tab) && tab.tab === SITE_RULES_TAB)
    : undefined;
  if (!isRecord(rulesTab)) throw new Error(`${SITE_CONFIG} needs a navigation tab named "${SITE_RULES_TAB}"`);
  rulesTab.groups = ruleNavigation(readme, pages);
  config.redirects = ruleRedirects(config.redirects, pages);
  const options = (await prettier.resolveConfig(configPath)) ?? {};
  return prettier.format(JSON.stringify(config, null, 2), { ...options, filepath: configPath });
}

function ruleDocMode(argv: readonly string[]): 'help' | 'check' | 'write' {
  const { values } = parseArgs({
    args: [...argv],
    options: { check: { type: 'boolean' }, help: { type: 'boolean' } },
  });
  if (values.help) return 'help';
  return values.check ? 'check' : 'write';
}

async function main(argv: readonly string[]): Promise<number> {
  const mode = ruleDocMode(argv);
  if (mode === 'help') {
    console.log(
      'npm run docs:rules updates the generated rule docs. Use npm run docs:rules -- --check to check for stale files without writing.',
    );
    return 0;
  }
  const rootDir = packageRoot;
  const readmePath = path.join(rootDir, 'README.md');
  const configPath = path.join(rootDir, SITE_CONFIG);
  const readmeSource = fs.readFileSync(readmePath, 'utf8');
  const readme = readmeSource.replaceAll('\r\n', '\n');
  const entries = readPages(rootDir);
  const pages = entries.map(({ page }) => page);
  const outputs = new Map<string, GeneratedRuleDoc>();
  outputs.set('README.md', { source: readmeSource, text: await renderReadme(readmePath, readme, pages) });
  const configText = fs.readFileSync(configPath, 'utf8');
  outputs.set(SITE_CONFIG, { source: configText, text: await renderSiteConfig(configPath, configText, readme, pages) });
  for (const [name, doc] of await renderSitePages(rootDir, pages)) outputs.set(`${SITE_DIR}/${name}`, doc);
  const examples = await renderRuleExamples(rootDir, entries);
  for (const [file, doc] of examples) outputs.set(file, doc);
  const stale = [...outputs].filter(
    ([file, { source, text }]) => (examples.has(file) ? source : source.replaceAll('\r\n', '\n')) !== text,
  );
  if (mode === 'check') {
    if (stale.length === 0) return 0;
    console.error(
      `Generated rule docs are stale in ${stale.map(([file]) => file).join(', ')}. Run: npm run docs:rules`,
    );
    return 1;
  }
  for (const [file, doc] of stale) writeRuleDoc(path.join(rootDir, file), doc);
  console.log(
    stale.length === 0
      ? 'The rule docs are up to date.'
      : `Updated the rule docs in ${stale.map(([file]) => file).join(', ')}.`,
  );
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  main(process.argv.slice(2)).then(
    (code) => {
      process.exitCode = code;
    },
    (error: unknown) => {
      console.error(error instanceof Error ? error.message : String(error));
      process.exitCode = 1;
    },
  );
}

export {
  CHECKERS,
  RULE_DOCS_DIR,
  SITE_CONFIG,
  SITE_DIR,
  SITE_RULES_TAB,
  isChecker,
  isFixable,
  parsePage,
  readPages,
  readRegistry,
  renderReadme,
  renderRuleExamples,
  writeRuleDoc,
  ruleDocMode,
  renderSiteConfig,
  renderSitePages,
  escapeMdx,
  siteGuideFiles,
};
