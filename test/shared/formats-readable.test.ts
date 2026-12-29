import assert from 'node:assert/strict';
import test from 'node:test';
import { formatCompact, formatGrouped, formatHtml } from '../../lib/shared/formats/readable.js';
import type { ReportEntry } from '../../lib/shared/types/report-formats.js';

function sampleEntries(): ReportEntry[] {
  return [
    {
      pillar: 'performance',
      root: process.cwd(),
      report: {
        findings: [
          {
            ruleId: 'missing-index',
            id: 'abc123',
            level: 'warn',
            file: 'src/db.ts',
            line: 12,
            message: 'Add an index\non user_id',
          },
          {
            ruleId: 'missing-index',
            id: 'def456',
            level: 'warn',
            file: 'src/orders.ts',
            line: 44,
            message: 'Add an index on user_id',
          },
        ],
      },
    },
    {
      pillar: 'security',
      root: process.cwd(),
      report: {
        findings: [
          {
            ruleId: 'sql-injection',
            id: 'sec999',
            level: 'error',
            file: 'src/api.ts',
            line: 7,
            message: 'Unsafe SQL <script>alert(1)</script> & more',
            fix: {
              changes: [{ file: 'src/api.ts', line: 7, before: 'db.query(raw)', after: 'db.query(safe)' }],
              note: 'Use parameterized queries.',
            },
          },
        ],
      },
    },
  ];
}

test('formatCompact sorts by severity, includes #id, and collapses multiline messages', () => {
  const out = formatCompact(sampleEntries());
  const lines = out.split('\n');
  assert.ok(lines[0]?.startsWith('ERROR    security/sql-injection #sec999  src/api.ts:7  '));
  assert.ok(out.includes('WARNING  performance/missing-index #abc123  src/db.ts:12  Add an index on user_id'));
  assert.ok(out.endsWith('3 findings (1 error, 2 warning). 2 of 2 selected checkers ran.'));
});

test('formatGrouped groups by rule with counts and #id locations', () => {
  const out = formatGrouped(sampleEntries());
  assert.ok(out.includes('security/sql-injection (error, 1 finding)'));
  assert.ok(out.includes('performance/missing-index (warning, 2 findings)'));
  assert.ok(out.includes('    - src/db.ts:12 (#abc123)'));
  assert.ok(out.endsWith('3 findings across 2 rules (1 error, 2 warning). 2 of 2 selected checkers ran.'));
});

test('formatHtml escapes embedded script tags, provides noscript fallback, and avoids innerHTML', () => {
  const out = formatHtml(sampleEntries());
  assert.ok(!out.includes('<script>alert(1)</script>'));
  assert.ok(out.includes('\\u003cscript\\u003ealert(1)\\u003c/script\\u003e'));
  assert.ok(out.includes('<noscript>'));
  assert.ok(out.includes('id="loadwise-data"'));
  assert.ok(out.includes('vscode://file/'));
  assert.ok(out.includes('- db.query(raw)\\n+ db.query(safe)'));
  assert.ok(!out.includes('innerHTML'));
});
