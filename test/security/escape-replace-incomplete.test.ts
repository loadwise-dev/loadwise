import assert from 'node:assert/strict';
import test from 'node:test';
import { createAnalyzer } from '../../lib/security/analyze.js';
import { checkEscapeReplace } from '../../lib/security/injection/escape-replace.js';
import { withProgram } from '../performance/helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const analyze = createAnalyzer([{ checks: { CallExpression: [checkEscapeReplace] } }]);

function scan(source: string): Finding[] {
  return withProgram(source, {}, (program, sourceFile) => analyze(program, sourceFile));
}

type ReportedCase = readonly [source: string, line: number, column: number];

function assertReported(cases: readonly ReportedCase[], fragment: string) {
  for (const [source, line, column] of cases) {
    const findings = scan(source);
    assert.equal(findings.length, 1, source);
    assert.equal(findings[0].ruleId, 'escape-replace-incomplete', source);
    assert.match(findings[0].message, new RegExp(fragment), source);
    assert.equal(findings[0].line, line, source);
    assert.equal(findings[0].column, column, source);
  }
}

function assertQuiet(sources: readonly string[]) {
  for (const source of sources) assert.deepEqual(scan(source), [], source);
}

test('escape-replace-incomplete reports a replace that escapes only the first match', () => {
  assertReported(
    [
      [String.raw`export const quote = (name: string) => name.replace('"', '\\"');`, 1, 45],
      [String.raw`export const html = (html: string) => html.replace('<', '&lt;');`, 1, 44],
      [String.raw`export const amp = (text: string) => text.replace('&', '&amp;');`, 1, 43],
      [String.raw`export const apostrophe = (text: string) => text.replace("'", '&#39;');`, 1, 50],
      [String.raw`export const percent = (text: string) => text.replace('%', '%25');`, 1, 47],
      [String.raw`export const newline = (text: string) => text.replace('\n', '\\n');`, 1, 47],
      [String.raw`export const backslash = (text: string) => text.replace('\\', '\\\\');`, 1, 49],
      [String.raw`export const regex = (html: string) => html.replace(/</, '&lt;');`, 1, 45],
      [String.raw`export const matched = (name: string) => name.replace('"', '\\$&');`, 1, 47],
    ],
    'escapes only the first match',
  );
});

test('escape-replace-incomplete reports a backslash escape that leaves backslashes unescaped', () => {
  assertReported(
    [
      [String.raw`export const cell = (cell: string) => cell.replaceAll('|', '\\|');`, 1, 44],
      [String.raw`export const escapeCell = (text: string): string => text.replaceAll('|', '\\|');`, 1, 58],
      [String.raw`export const quote = (s: string) => s.replace(/"/g, '\\"');`, 1, 39],
      [String.raw`export const quotes = (s: string) => s.replace(/["']/g, '\\$&');`, 1, 40],
      [String.raw`export const like = (s: string) => s.trim().replaceAll('%', '\\%');`, 1, 45],
      // Escaping backslashes afterwards doubles the backslash the quote escape added.
      [String.raw`export const late = (s: string) => s.replace(/"/g, '\\"').replace(/\\/g, '\\\\');`, 1, 38],
      [String.raw`export const json = (value: object) => JSON.stringify(value).replaceAll('"', '\\"');`, 1, 62],
    ],
    'leaves backslashes unescaped',
  );
});

test('escape-replace-incomplete stays quiet for complete escapes, other replacements and other receivers', () => {
  assertQuiet([
    String.raw`export const chain = (s: string) => s.replaceAll('\\', '\\\\').replaceAll('"', '\\"');`,
    String.raw`export const regex = (s: string) => s.replace(/\\/g, '\\\\').replace(/"/g, '\\"');`,
    String.raw`export const fixed = (text: string): string => text.replaceAll('\\', '\\\\').replaceAll('|', '\\|');`,
    String.raw`export function variable(s: string) { const e = s.replaceAll('\\', '\\\\'); return e.replaceAll('"', '\\"'); }`,
    String.raw`export function reassigned(s: string) { let out = s; out = out.replace(/\\/g, '\\\\'); return out.replace(/"/g, '\\"'); }`,
    String.raw`export function sameVariable(s: string) { s = s.replace(/\\/g, '/'); return s.replace(/"/g, '\\"'); }`,
    String.raw`export const both = (s: string) => s.replace(/[\\|]/g, '\\$&');`,
    "export const regexEscape = (s: string) => s.replace(/[.*+?^${}()|[\\]\\\\]/g, '\\\\$&');",
    String.raw`export const extension = (path: string) => path.replace('.ts', '.js');`,
    String.raw`export const removal = (s: string) => s.replace('<', '');`,
    String.raw`export const globalEntity = (s: string) => s.replace(/</g, '&lt;');`,
    String.raw`export const all = (s: string) => s.replaceAll('<', '&lt;');`,
    String.raw`export const display = (s: string) => s.replace(/\n/g, '\\n');`,
    String.raw`export const json = (s: string) => JSON.stringify(s);`,
    String.raw`export const callback = (s: string) => s.replace('<', () => '&lt;');`,
    String.raw`export const dynamic = (s: string, to: string) => s.replace('<', to);`,
    String.raw`export const sticky = (s: string) => s.replace(/</y, '&lt;');`,
    String.raw`declare function escapeBackslashes(s: string): string;
export const helper = (s: string) => escapeBackslashes(s).replaceAll('|', '\\|');`,
    String.raw`class Doc { replace(from: string, to: string) { return from + to; } }
export const own = new Doc().replace('<', '&lt;');`,
    String.raw`export function untyped(s: any) { return s.replace('<', '&lt;'); }`,
    String.raw`const BACKSLASHES = /\\/g; export const named = (s: string) => s.replace(BACKSLASHES, '\\\\').replace(/"/g, '\\"');`,
    String.raw`export const unknown = (s: string, re: RegExp) => s.replace(re, '').replaceAll('|', '\\|');`,
    String.raw`export const encoded = (s: string) => encodeURIComponent(s).replaceAll("'", "\\'");`,
    String.raw`let LT = '<'; export const mutable = (s: string) => s.replace(LT, '&lt;');`,
  ]);
});

test('escape-replace-incomplete stays quiet for comparison operands and final JSON encoding', () => {
  assertQuiet([
    String.raw`export const contains = (outer: string, inner: string) => outer.includes(inner.replace(/"/g, '\\"'));`,
    String.raw`export const equal = (outer: string, inner: string) => inner.replace(/"/g, '\\"') === outer;`,
    String.raw`export const encode = (value: string) => JSON.stringify(value.replaceAll("'", "\\'"));`,
    String.raw`function replaceValue(_key: string, value: unknown) {
      if (typeof value === 'string') return value.replaceAll("'", "\\'");
      return value;
    }
    export const encode = (value: unknown) => JSON.stringify(value, replaceValue);`,
    String.raw`export const encode = (value: unknown) => JSON.stringify(value, (_key, item) => typeof item === 'string' ? item.replaceAll("'", "\\'") : item);`,
    String.raw`export const encode = (value: unknown) => JSON.stringify(value, (_key, item) => {
      if (typeof item === 'string') return item.replaceAll("'", "\\'");
      return item;
    });`,
    String.raw`export const encode = (value: unknown) => JSON.stringify(value, function (_key, item) {
      return typeof item === 'string' ? item.replace(/"/g, '\\"') : item;
    });`,
    String.raw`const replaceValue = (_key: string, item: unknown) => typeof item === 'string' ? item.replaceAll("'", "\\'") : item;
    export const encode = (value: unknown) => JSON.stringify(value, replaceValue);`,
    String.raw`function replaceValue(_key: string, value: unknown) {
      return typeof value === 'string' ? value.replaceAll("'", "\\'") : value;
    }
    export const encode = (value: unknown) => JSON.stringify(value, replaceValue);`,
    String.raw`const replaceValue = 0;
    export { replaceValue };
    export function encode(value: unknown) {
      const replaceValue = (_key: string, item: unknown) => typeof item === 'string' ? item.replaceAll("'", "\\'") : item;
      return JSON.stringify(value, replaceValue);
    }`,
  ]);
  assertReported(
    [
      [
        String.raw`class Sink { includes(value: string) { return value; } }
        export const encode = (input: string) => new Sink().includes(input.replaceAll("'", "\\'"));`,
        2,
        76,
      ],
      [
        String.raw`function replaceValue(_key: string, value: string) { return value.replaceAll("'", "\\'"); }
        export const encode = (value: string) => JSON.stringify(value, replaceValue);
        export const raw = (value: string) => replaceValue('', value);`,
        1,
        67,
      ],
      [
        String.raw`export const encode = (value: string, JSON: { stringify(input: string): string }) => JSON.stringify(value.replaceAll("'", "\\'"));`,
        1,
        107,
      ],
      [
        String.raw`export const encode = (value: string) => JSON.stringify(value.replaceAll("'", "\\'"), (_key, item) => item);`,
        1,
        63,
      ],
      [
        String.raw`function replaceValue(_key: string, value: string) { return value.replaceAll("'", "\\'"); }
        export const encode = (value: string) => JSON.stringify(value, replaceValue);
        export { replaceValue as exportedReplacer };`,
        1,
        67,
      ],
      [
        String.raw`const replaceValue = (_key: string, value: string) => value.replaceAll("'", "\\'");
        export const encode = (value: string) => JSON.stringify(value, replaceValue);
        export const raw = (value: string) => replaceValue('', value);`,
        1,
        61,
      ],
      [
        String.raw`export const replaceValue = (_key: string, value: string) => value.replaceAll("'", "\\'");
        export const encode = (value: string) => JSON.stringify(value, replaceValue);`,
        1,
        68,
      ],
      [
        String.raw`export const encode = (values: string[]) => values.map((value) => value.replaceAll("'", "\\'"));`,
        1,
        73,
      ],
    ],
    'leaves backslashes unescaped',
  );
  assertReported(
    [
      [
        String.raw`export const contains = (outer: string, inner: string) => outer.includes(inner.replace('"', '\\"'));`,
        1,
        80,
      ],
    ],
    'first match',
  );
});

test('escape-replace-incomplete sees through receiver syntax variants', () => {
  assertReported(
    [
      [String.raw`export const parenthesized = (cell: string) => (cell).replace('<', '&lt;');`, 1, 55],
      [String.raw`export const converted = (value: unknown) => String(value).replace('<', '&lt;');`, 1, 60],
      [String.raw`export const optional = (s?: string) => s?.replace('<', '&lt;');`, 1, 44],
      [
        String.raw`export function aliased(cell: string) { const alias = cell; return alias.replace('<', '&lt;'); }`,
        1,
        74,
      ],
      [String.raw`export const element = (s: string) => s['replace']('<', '&lt;');`, 1, 41],
      [
        String.raw`const LT = '<'; const ENTITY = '&lt;'; export const named = (s: string) => s.replace(LT, ENTITY);`,
        1,
        78,
      ],
    ],
    'escapes only the first match',
  );
  assertReported(
    [
      [String.raw`export const parenthesized = (cell: string) => (cell).replaceAll('|', '\\|');`, 1, 55],
      [String.raw`export const converted = (value: unknown) => String(value).replaceAll('|', '\\|');`, 1, 60],
      [String.raw`export const optional = (s?: string) => s?.replaceAll('|', '\\|');`, 1, 44],
      [
        String.raw`export function aliased(cell: string) { const alias = cell; return alias.replaceAll('|', '\\|'); }`,
        1,
        74,
      ],
      [String.raw`const QUOTES = /["']/g; export const named = (s: string) => s.replace(QUOTES, '\\$&');`, 1, 63],
    ],
    'leaves backslashes unescaped',
  );
  assertQuiet([
    String.raw`export const converted = (value: unknown) => String(value).replaceAll('\\', '\\\\').replaceAll('|', '\\|');`,
    String.raw`export function aliased(cell: string) { const alias = cell.replaceAll('\\', '\\\\'); return (alias)?.replaceAll('|', '\\|'); }`,
  ]);
});

test('escape-replace-incomplete reports each call of a chain at its method name', () => {
  const findings = scan(String.raw`export const html = (s: string) => s.replace('<', '&lt;').replace('>', '&gt;');`);
  assert.deepEqual(
    findings.map(({ column }) => column),
    [38, 59],
  );
});
test('escape-replace-incomplete only credits assignments that feed the same receiver', () => {
  assertReported(
    [
      [
        String.raw`export function preview(cell: string) { const preview = cell.replaceAll('\\', '\\\\'); return [preview, cell.replaceAll('|', '\\|')]; }`,
        1,
        110,
      ],
      [
        String.raw`export function discard(cell: string) { cell.replaceAll('\\', '\\\\'); return cell.replaceAll('|', '\\|'); }`,
        1,
        84,
      ],
      [
        String.raw`export function shadow(cell: string) { { let cell = 'plain'; cell = cell.replaceAll('\\', '\\\\'); } return cell.replaceAll('|', '\\|'); }`,
        1,
        114,
      ],
      [
        String.raw`export function overwrite(cell: string, plain: string) { cell = cell.replaceAll('\\', '\\\\'); cell = plain; return cell.replaceAll('|', '\\|'); }`,
        1,
        122,
      ],
      [
        String.raw`export function branch(cell: string, show: boolean) { if (show) cell = cell.replaceAll('\\', '\\\\'); return cell.replaceAll('|', '\\|'); }`,
        1,
        115,
      ],
    ],
    'leaves backslashes unescaped',
  );
  assertQuiet([
    String.raw`export function assigned(cell: string) { cell = cell.replaceAll('\\', '\\\\'); return cell.replaceAll('|', '\\|'); }`,
    String.raw`export function another(cell: string, plain: string) { cell = plain.replaceAll('\\', '\\\\'); return cell.trim().replaceAll('|', '\\|'); }`,
  ]);
});

test('escape-replace-incomplete tracks the matching initializer in a declaration list', () => {
  assertQuiet([
    String.raw`export function formatCell(cell: string) { let escaped = cell.replaceAll('\\', '\\\\'), label = 'row'; return [label, escaped.replaceAll('|', '\\|')]; }`,
  ]);
  assertReported(
    [
      [
        String.raw`export function formatCell(cell: string) { let escaped = cell.replaceAll('\\', '\\\\'), label = (escaped = cell); return [label, escaped.replaceAll('|', '\\|')]; }`,
        1,
        138,
      ],
    ],
    'leaves backslashes unescaped',
  );
});

test('escape-replace-incomplete preserves reads before a containing assignment writes', () => {
  assertQuiet([
    String.raw`export function formatCell(cell: string) { cell = cell.replaceAll('\\', '\\\\'); cell = cell.replaceAll('|', '\\|'); return cell; }`,
    String.raw`export function formatCell(cell: string) { cell = cell.replaceAll('\\', '\\\\'); cell = cell.trim(); return cell.replaceAll('|', '\\|'); }`,
    String.raw`export function formatCell(cell: string, plain: string) { cell = cell.replaceAll('\\', '\\\\'); cell = (cell.replaceAll('|', '\\|'), cell = plain); return cell; }`,
  ]);
  assertReported(
    [
      [
        String.raw`export function formatCell(cell: string, plain: string) { cell = cell.replaceAll('\\', '\\\\'); cell = (cell = plain, cell.replaceAll('|', '\\|')); return cell; }`,
        1,
        124,
      ],
    ],
    'leaves backslashes unescaped',
  );
});

test('escape-replace-incomplete traces direct enclosing blocks without crossing uncertain writes', () => {
  assertQuiet([
    String.raw`export function formatCell(cell: string, show: boolean) { let escaped = cell.replaceAll('\\', '\\\\'); if (show) { { return escaped.replaceAll('|', '\\|'); } } }`,
    String.raw`export function formatCell(cell: string) { let escaped = cell; if ((escaped = cell.replaceAll('\\', '\\\\'))) { return escaped.replaceAll('|', '\\|'); } }`,
    String.raw`export function formatCell(cell: string) { let escaped = cell; if ((escaped = cell.replaceAll('\\', '\\\\'))) { return escaped; } else { return escaped.replaceAll('|', '\\|'); } }`,
  ]);
  assertReported(
    [
      [
        String.raw`export function formatCell(cell: string, show: boolean) { let escaped = cell.replaceAll('\\', '\\\\'); if (show) { escaped = cell; return escaped.replaceAll('|', '\\|'); } }`,
        1,
        147,
      ],
      [
        String.raw`export function formatCell(cell: string) { let escaped = cell.replaceAll('\\', '\\\\'); if ((escaped = cell)) { return escaped.replaceAll('|', '\\|'); } }`,
        1,
        128,
      ],
      [
        String.raw`export function formatCell(cell: string, show: boolean) { let escaped = cell; if (show || (escaped = cell.replaceAll('\\', '\\\\'))) { return escaped.replaceAll('|', '\\|'); } }`,
        1,
        151,
      ],
    ],
    'leaves backslashes unescaped',
  );
});

test('escape-replace-incomplete defers when the receiver walk exhausts its depth limit', () => {
  const normalizers = '.trim()'.repeat(10);
  assertQuiet([
    String.raw`export function formatCell(cell: string) { return cell.replaceAll('\\', '\\\\')${normalizers}.replaceAll('|', '\\|'); }`,
  ]);
});

test('escape-replace-incomplete only carries escape evidence through value-preserving array maps', () => {
  const source = (callback: string) =>
    String.raw`export function format(input: string, raw: string) {
      const lines = input.replaceAll('\\', '\\\\').split('\n');
      const output = lines.map(${callback}).join('\n');
      return output.replaceAll('|', '\\|');
    }`;
  assertQuiet([
    source('(line) => line'),
    source('function (line) { return (line); }'),
    source("() => 'plain'"),
    source('(line, index) => line'),
  ]);
  assertReported(
    [
      [source('() => raw'), 4, 21],
      [source('(line) => line.slice(1)'), 4, 21],
      [source('(line, index) => index === 0 ? raw : line'), 4, 21],
      [source('(line) => { line = raw; return line; }'), 4, 21],
      [source('(line, index, items, ignored = (line = raw)) => line'), 4, 21],
    ],
    'leaves backslashes unescaped',
  );
});

test('escape-replace-incomplete accepts array map callbacks that escape backslashes on each element', () => {
  const source = (callback: string) =>
    String.raw`export function format(raw: string) {
      return raw.split(',').map(${callback}).join(',').replaceAll('|', '\\|');
    }`;
  assertQuiet([
    source("(line) => line.replaceAll('\\\\', '\\\\\\\\')"),
    source("(line) => line.trim().replaceAll('\\\\', '\\\\\\\\')"),
  ]);
  assertReported([[source('(line) => line.trim()'), 2, 66]], 'leaves backslashes unescaped');
});

const serializer = (escapeStep: string, partition: string, startRewrite: string) =>
  String.raw`export function esc(str: string, startOfLine: boolean, inTable: boolean) {
    ${escapeStep}
    str = str
      .split('\n')
      .map((line) => {
        const last = line.lastIndexOf('](');
        if (last === -1) {
          return line;
        }
        return line.slice(0, last).replace(/\[/g, '\\$&') + ${partition};
      })
      .join('\n');
    if (startOfLine) {
      str = ${startRewrite};
    }
    if (inTable) {
      str = str.replace(/\|/gi, '\\$&');
    }
    return str;
  }`;
const ESCAPE_STEP = String.raw`str = str.replace(/[*\\~]/g, '\\$&');`;
const KEPT_START = String.raw`str.replace(/^[:#\-*+]/, '\\$&').replace(/^(\d+)\.(?=\s|$)/, '$1\\.')`;

test('escape-replace-incomplete follows escaped backslashes through slice partitions and keeping conditional edits', () => {
  assertQuiet([serializer(ESCAPE_STEP, 'line.slice(last)', KEPT_START)]);
});

test('escape-replace-incomplete reports when a map callback or conditional write can drop escaped backslashes', () => {
  assertReported(
    [
      [serializer('', 'line.slice(last)', KEPT_START), 17, 17],
      [serializer(ESCAPE_STEP, 'line.slice(last + 1)', KEPT_START), 17, 17],
      [
        serializer(ESCAPE_STEP, 'line.slice(otherIndex)', KEPT_START).replace(
          'slice(0, last)',
          'slice(0, missingIndex)',
        ),
        17,
        17,
      ],
      [serializer(ESCAPE_STEP, 'line.slice(last)', String.raw`str.replace(/^[:#\-*+]./, '')`), 17, 17],
      [serializer(ESCAPE_STEP, 'line.slice(last)', String.raw`str.replace(/^[:#\-*+]/, '\$&').slice(1)`), 17, 17],
    ],
    'leaves backslashes unescaped',
  );
});

test('escape-replace-incomplete reports map callbacks whose replace can split or add backslashes', () => {
  const source = (callback: string) =>
    String.raw`export function format(raw: string) {
      return raw.replaceAll('\\', '\\\\').split(',').map(${callback}).join(',').replaceAll('|', '\\|');
    }`;
  assertQuiet([source("(line) => line.replaceAll('a', '\\\\$&')")]);
  assertReported(
    [
      [source("(line) => line.replace(/(?:)/g, '|')"), 2, 106],
      [source("(line) => line.replaceAll('', '|')"), 2, 104],
      [source("(line) => line.replace(/a/g, '\\\\')"), 2, 104],
    ],
    'leaves backslashes unescaped',
  );
});
