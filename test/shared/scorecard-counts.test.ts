import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { fixRuleIds, PILLARS, registeredRules } from '../../scripts/scorecard.js';

test('scorecard fix availability matches the Go registry across checkers', async () => {
  const tables = JSON.parse(fs.readFileSync(packagePath('engine/internal/finish/data/finish-data.json'), 'utf8'));
  const generated = new Set(['unused-export', ...tables.sitefix.javaScriptRules, ...tables.maint.fixRuleIds]);
  const found = new Set<string>();
  for (const [pillar, { ruleIds }] of Object.entries(registeredRules())) {
    const fixes = await fixRuleIds(pillar);
    for (const id of fixes) {
      assert.ok(ruleIds.includes(id), `${pillar}/${id}`);
      found.add(id);
    }
  }
  assert.deepEqual(found, generated);
});

const statuses: readonly (string | undefined)[] = ['measured', 'provisional', 'thin', 'unmeasured', 'not-scanned'];
const countLine = /^\d+ rules: /;

/** The count line and the Status cell of every rule row in one pillar section of the scorecard. */
function pillarSection(lines: readonly string[], pillar: string) {
  const start = lines.indexOf(`## ${pillar}`);
  assert.notEqual(start, -1, `bench/corpus/scorecard.md has no "## ${pillar}" section`);
  const next = lines.findIndex((line, index) => index > start && line.startsWith('## '));
  const section = lines.slice(start + 1, next === -1 ? undefined : next);
  const summary = section.find((line) => countLine.test(line));
  assert.ok(summary, `the ${pillar} section has no count line`);
  // The first two table lines are the header and the divider.
  const rowStatuses = section
    .filter((line) => line.startsWith('|'))
    .slice(2)
    .map((row) => row.split('|').at(-2)?.trim());
  return { summary, rowStatuses };
}

// Rule PRs add rows and edit the count line by hand, so concurrent merges can leave the line behind its table.
test('every scorecard count line matches the status column of its table rows', () => {
  const lines = fs.readFileSync(packagePath('bench/corpus/scorecard.md'), 'utf8').split(/\r?\n/);
  for (const pillar of Object.keys(PILLARS)) {
    const { summary, rowStatuses } = pillarSection(lines, pillar);
    const count = (status: string) => rowStatuses.filter((rowStatus) => rowStatus === status).length;
    for (const status of rowStatuses) assert.ok(statuses.includes(status), `${pillar}: status ${status}`);
    const parts = [`${count('measured')} measured`];
    if (count('provisional')) parts.push(`${count('provisional')} provisional`);
    parts.push(`${count('thin')} thin`, `${count('unmeasured')} unmeasured`);
    if (count('not-scanned')) parts.push(`${count('not-scanned')} not-scanned`);
    assert.equal(summary, `${rowStatuses.length} rules: ${parts.join(', ')}`, `count line of the ${pillar} section`);
  }
});
