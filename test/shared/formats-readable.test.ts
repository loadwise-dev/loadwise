import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import vm from 'node:vm';
import { formatFixDiff } from '../../lib/shared/formats/fix-diff.js';
import { formatCompact, formatGrouped, formatHtml, formatMarkdown } from '../../lib/shared/formats/readable.js';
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

test('terminal and HTML previews share multiline changes, blank lines and notes', () => {
  assert.equal(formatFixDiff(undefined), '');
  const preview = formatFixDiff({
    changes: [
      { file: 'contact.ts', line: 4, before: 'old\r\nline', after: 'new\nline' },
      { file: 'added.ts', line: 1, before: '', after: 'created' },
    ],
    note: 'Review both files.',
  });
  assert.equal(
    preview,
    '--- contact.ts:4\n- old\n- line\n+ new\n+ line\n\n--- added.ts:1\n+ created\n\nReview both files.',
  );
});

test('noninteractive reports skip generating HTML-only previews', () => {
  const finding = {
    ruleId: 'example',
    message: 'No preview needed',
    get fix(): never {
      return assert.fail('The renderer should not need to read the fix.');
    },
  };
  const reports: ReportEntry[] = [{ pillar: 'performance', root: process.cwd(), report: { findings: [finding] } }];
  for (const format of [formatCompact, formatGrouped, formatMarkdown])
    assert.match(format(reports), /No preview needed/);
});

test('compact and grouped reports preserve more coverage rows than a single call can accept', () => {
  const skippedFileCount = 150_000;
  const skippedFiles = Array<{ file: string; reason: string }>(skippedFileCount).fill({
    file: 'omitted.ts',
    reason: 'No parser',
  });
  const reports: ReportEntry[] = [
    { pillar: 'performance', root: process.cwd(), report: { findings: [], skippedFiles } },
  ];
  for (const format of [formatCompact, formatGrouped]) {
    const output = format(reports);
    assert.ok(output.startsWith('Coverage:\n  - performance — omitted.ts — No parser\n'));
    assert.equal(output.split('\n').length, skippedFileCount + 3);
    assert.ok(output.endsWith('\n\n0 findings. 1 of 1 selected checkers ran.'));
  }
});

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

test('HTML file links encode path components while keeping line and column separators', () => {
  const file = path.sep === '/' ? 'src/back\\slash/é +@#5.ts' : 'src/é +@#5.ts';
  const findings = [{ file, line: 3, column: 8, ruleId: 'example', message: 'Review' }];
  const html = formatHtml([{ pillar: 'performance', root: process.cwd(), report: { findings } }]);
  const directory = path.sep === '/' ? 'src/back%5Cslash' : 'src';
  assert.ok(html.includes(`/${directory}/%C3%A9%20%2B%40%235.ts:3:8`));
});

test('the HTML report filter accepts a displayed #id or a bare id', () => {
  const html = formatHtml(sampleEntries());
  const payload = html.match(/<script id="loadwise-data" type="application\/json">(.*?)<\/script>/s)?.[1];
  const script = html.match(/<script>(.*?)<\/script>/s)?.[1];
  assert.ok(payload && script);
  const labels = new Set<string>();
  const element = {
    appendChild() {},
    set textContent(label: string) {
      labels.add(label);
    },
  };
  const search = { value: '', oninput() {} };
  const document = {
    getElementById: (id: string) => (id === 'loadwise-data' ? { textContent: payload } : element),
    createElement: (tag: string) => (tag === 'input' ? search : element),
  };
  vm.runInNewContext(script, { document });
  for (const query of ['#abc123', 'ABC123']) {
    labels.clear();
    search.value = query;
    search.oninput();
    assert.ok(labels.has('missing-index #abc123'));
    assert.ok(!labels.has('missing-index #def456'));
  }
});
