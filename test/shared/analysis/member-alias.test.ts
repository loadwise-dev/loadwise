import assert from 'node:assert/strict';
import test from 'node:test';
import { memberAliasMatcher } from '../../../lib/shared/analysis/member-alias.js';
import { escapeRegExp } from '../../../lib/shared/system/text-helpers.js';
import { assertLinearTime } from '../linear-time.js';

// The lazy pattern memberAliasMatcher replaced, kept to pin that both give the same answer.
function previousPattern(name: string): RegExp {
  const escaped = escapeRegExp(name);
  return new RegExp(
    `(?:const|let|var)\\s+(?!${escaped}\\s*=)[A-Za-z_$][\\w$]*\\s*=[^;]*?` +
      `(?:\\.\\s*${escaped}|\\[\\s*['"\`]${escaped}['"\`]\\s*\\])(?![\\w$]|\\s*\\()`,
  );
}

test('memberAliasMatcher finds a declaration reading the name as a member before the next semicolon', () => {
  const cases: [string, string, boolean][] = [
    ["const g = require('./x').save;", 'save', true],
    ["const g = api['save'];", 'save', true],
    ['const g = api[ "save" ]', 'save', true],
    ['let g = client\n  .save\n', 'save', true],
    ['var a = 1, g = api.save;', 'save', true],
    ['const g = api.save();', 'save', false],
    ['const g = api.save ();', 'save', false],
    ['const g = api.saveAll;', 'save', false],
    ['const save = other.save;', 'save', false],
    ['const a = 1; api.save;', 'save', false],
    ['api.save; const a = 2', 'save', false],
    ['const a = 1\nconst b = 2\nexport default api.save\n', 'save', true],
    ['const g = api.$save;', '$save', true],
    ["const g = api['a.a'];", 'a.a', true],
    ['const g = x.a.a.a', 'a.a', true],
    ['const g = 1; x .a.a', 'a.a', false],
  ];
  for (const [text, name, expected] of cases) {
    assert.equal(previousPattern(name).test(text), expected, `the previous pattern on ${text}`);
    assert.equal(memberAliasMatcher(name)(text), expected, text);
  }
});

test('memberAliasMatcher stays linear in code written without semicolons', () => {
  const lines = 10_000;
  const source = (count: number) =>
    Array.from({ length: count }, (_unused, index) => `const value${index} = compute(${index})\n`).join('') +
    'save(1)\n';
  const inputs = new Map([1, 1 / 4].map((scale) => [scale, source(lines * scale)]));
  const matches = memberAliasMatcher('save');
  assert.equal(matches(source(lines)), false);
  assertLinearTime((scale) => matches(inputs.get(scale) ?? ''), 'member alias matcher');
});
