import assert from 'node:assert/strict';
import test from 'node:test';
import { applyChangesToText, applyFix } from '../../lib/editor/apply-fix.js';

const source = [
  'import x from "y";',
  '',
  'async function load() {',
  '  const found = await repo.findOne(where);',
  '}',
  '',
];

test('a change replaces the original lines and keeps the file line endings', () => {
  const change = {
    file: 'source.ts',
    line: 4,
    before: '  const found = await repo.findOne(where);',
    after: '  const found = await repo.exists(where);',
  };
  const result = applyChangesToText(source.join('\r\n'), [change]);
  assert.equal(result.text, source.join('\r\n').replace('findOne', 'exists'));
});

test('a change still applies after lines were added above it', () => {
  const shifted = ['// added', '// added', ...source].join('\n');
  const change = {
    file: 'source.ts',
    line: 4,
    before: '  const found = await repo.findOne(where);',
    after: '  const found = true;',
  };
  assert.equal(applyChangesToText(shifted, [change]).text, shifted.replace('await repo.findOne(where)', 'true'));
});

test('edited code refuses the stale fix instead of guessing', () => {
  const edited = source.join('\n').replace('findOne(where)', 'findOne(other)');
  const change = {
    file: 'source.ts',
    line: 4,
    before: '  const found = await repo.findOne(where);',
    after: '  const found = true;',
  };
  assert.match(String(applyChangesToText(edited, [change]).error), /changed since the scan/);
});

test('a shifted fix with two matching source blocks asks for a rescan', () => {
  const change = { file: 'source.ts', line: 2, before: 'read();', after: 'await read();' };
  assert.match(String(applyChangesToText('read();\n// changed\nread();', [change]).error), /changed since the scan/);
});

test('a replacement beside the same rewritten line still applies to the flagged line', () => {
  const change = { file: 'source.ts', line: 2, before: 'read();', after: 'await read();' };
  assert.equal(applyChangesToText('await read();\nread();', [change]).text, 'await read();\nawait read();');
});

test('an insertion that is already present is not inserted twice', () => {
  const entity = ['@Entity()', 'export class Order {}'].join('\n');
  const change = { file: 'source.ts', line: 1, before: '@Entity()', after: "@Index(['status'])\n@Entity()" };
  const once = applyChangesToText(entity, [change]).text;
  assert.equal(once, "@Index(['status'])\n@Entity()\nexport class Order {}");
  assert.equal(applyChangesToText(once, [change]).error, 'already applied');
});

test('a change shared with an applied fix is skipped while the fix applies its other changes', () => {
  const helper = {
    file: 'source.ts',
    line: 2,
    before: 'async function ids() {}',
    after: 'async function ids() {}\nasync function idsMany() {}',
  };
  const call = { file: 'source.ts', line: 3, before: 'for (const x of xs) await ids(x);', after: 'await idsMany(xs);' };
  const applied = ['async function ids() {}', 'async function idsMany() {}', 'for (const x of xs) await ids(x);'];
  const result = applyChangesToText(applied.join('\n'), [helper, call]);
  assert.equal(result.text, [...applied.slice(0, 2), 'await idsMany(xs);'].join('\n'));
});

test('applyChangesToText refuses two changes that replace overlapping lines', () => {
  const first = { file: 'source.ts', line: 1, before: 'one();\ntwo();', after: 'both();' };
  const second = { file: 'source.ts', line: 2, before: 'two();', after: 'await two();' };
  assert.equal(applyChangesToText('one();\ntwo();\nthree();', [first, second]).error, 'overlapping changes');
});

test('applyChangesToText keeps an unterminated last line unterminated when it is replaced', () => {
  const change = { file: 'source.ts', line: 2, before: 'two();', after: 'await two();' };
  assert.equal(applyChangesToText('one();\r\ntwo();', [change]).text, 'one();\r\nawait two();');
});

test('every file of a fix is checked before any file is written', () => {
  const files = new Map([
    ['a.ts', 'const one = 1;'],
    ['b.ts', 'const two = 2;'],
  ]);
  const writes: string[] = [];
  const fix = {
    changes: [
      { file: 'a.ts', line: 1, before: 'const one = 1;', after: 'const one = 10;' },
      { file: 'b.ts', line: 1, before: 'const two = 3;', after: 'const two = 20;' },
    ],
  };
  const result = applyFix(fix, { readFile: (file) => files.get(file), writeFile: (file) => writes.push(file) });
  assert.match(String(result.error), /^b\.ts: /);
  assert.deepEqual(writes, []);
});

test('a file that another fix already changed is skipped while the rest of the fix applies', () => {
  const files = new Map([
    ['helper.ts', 'export async function ids() {}\nexport async function idsMany() {}'],
    ['caller.ts', 'for (const x of xs) await ids(x);'],
  ]);
  const writes = new Map<string, string>();
  const fix = {
    changes: [
      {
        file: 'helper.ts',
        line: 1,
        before: 'export async function ids() {}',
        after: 'export async function ids() {}\nexport async function idsMany() {}',
      },
      { file: 'caller.ts', line: 1, before: 'for (const x of xs) await ids(x);', after: 'await idsMany(xs);' },
    ],
  };
  const result = applyFix(fix, {
    readFile: (file) => files.get(file),
    writeFile: (file, text: string) => writes.set(file, text),
  });
  assert.deepEqual(result.files, ['caller.ts']);
  assert.equal(writes.get('caller.ts'), 'await idsMany(xs);');
});

test('fixes that each add names to one import line compose in any order', () => {
  const original = "import { eq, sql } from 'drizzle-orm';";
  const file = [original, '', 'db.update(a);', 'db.update(b);'].join('\n');
  const addOrNe = {
    file: 'source.ts',
    line: 1,
    before: original,
    after: "import { eq, sql, or, ne } from 'drizzle-orm';",
  };
  const addNe = { file: 'source.ts', line: 1, before: original, after: "import { eq, sql, ne } from 'drizzle-orm';" };
  const first = applyChangesToText(file, [addOrNe]).text;
  assert.ok(first);
  assert.equal(applyChangesToText(first, [addNe]).error, 'already applied');
  const addedNe = applyChangesToText(file, [addNe]).text;
  assert.ok(addedNe);
  const reversed = applyChangesToText(addedNe, [addOrNe]).text;
  assert.ok(reversed);
  assert.equal(reversed.split('\n')[0], "import { eq, sql, ne, or } from 'drizzle-orm';");
});

test('a stale named import cannot absorb a removal or replacement', () => {
  const before = "import { read, write } from 'pkg';";
  const current = "import { read, write, flush } from 'pkg';";
  for (const after of ["import { read } from 'pkg';", "import { read, save, close } from 'pkg';"]) {
    const change = { file: 'source.ts', line: 1, before, after };
    assert.equal(applyChangesToText(before, [change]).text, after);
    assert.match(String(applyChangesToText(current, [change]).error), /changed since the scan/);
  }
});

test('compatible fallback imports share a single captured edit on the relocated line', () => {
  const before = "import { read } from 'pkg';";
  const current = "import { read, flush } from 'pkg';";
  const expected = "import { read, flush, write, close } from 'pkg';";
  const file = 'source.ts';
  const addition = (name: string) => ({ file, line: 1, before, after: before.replace('read', 'read, ' + name) });
  const changes = [addition('write'), addition('close'), addition('write')];
  const captured: unknown[] = [];
  const result = applyChangesToText('// header\r\n' + current, changes, { capture: (change) => captured.push(change) });
  assert.equal(result.text, '// header\r\n' + expected);
  assert.deepEqual(captured, [{ file, line: 2, before: current, after: expected }]);
  assert.match(String(applyChangesToText(current, changes, { exactLocation: true }).error), /changed since the scan/);
  assert.equal(
    applyChangesToText(current, [addition('write'), addition('save as write')]).error,
    'overlapping changes',
  );
});

test('compatible import additions preserve existing aliases and reject local name conflicts', () => {
  const before = "import { read as load } from 'pkg';";
  const current = "import { read as load, flush } from 'pkg';";
  const addition = (name: string) => ({
    file: 'source.ts',
    line: 1,
    before,
    after: before.replace('load', 'load, ' + name),
  });
  const result = applyChangesToText(current, [addition('write as save'), addition('close')]);
  assert.equal(result.text, "import { read as load, flush, write as save, close } from 'pkg';");
  assert.match(String(applyChangesToText(current, [addition('write as load')]).error), /changed since the scan/);
  assert.equal(applyChangesToText(current, [addition('write as save'), addition('save')]).error, 'overlapping changes');
});

test('the first binding in an empty named import never gets a leading comma', () => {
  const change = { file: 'source.ts', line: 1, before: "import {} from 'pkg';", after: "import { name } from 'pkg';" };
  for (const source of [change.before, "import {   } from 'pkg';"]) {
    assert.equal(applyChangesToText(source, [change]).text, change.after);
  }
  assert.equal(applyChangesToText("import { other } from 'pkg';", [change]).text, "import { other, name } from 'pkg';");
});

test('an import merge never targets another module or an import missing the original names', () => {
  const original = "import { eq } from 'drizzle-orm';";
  const change = { file: 'source.ts', line: 1, before: original, after: "import { eq, ne } from 'drizzle-orm';" };
  assert.match(String(applyChangesToText("import { eq } from 'other';", [change]).error), /changed since the scan/);
  assert.match(
    String(applyChangesToText("import { sql } from 'drizzle-orm';", [change]).error),
    /changed since the scan/,
  );
});

test('applyChangesToText keeps the endings of unchanged lines around an inserted line', () => {
  const result = applyChangesToText('a();\nb();\r\nc();\n', [
    { file: 'mixed.ts', line: 1, before: 'a();\nb();\nc();', after: 'a();\ninserted();\nb();\nc();' },
  ]);
  assert.equal(result.text, 'a();\ninserted();\nb();\r\nc();\n');
});

test('applyChangesToText gives an inserted line the terminator of the line before it', () => {
  const result = applyChangesToText('a();\r\nb();\nc();\n', [
    { file: 'mixed.ts', line: 1, before: 'a();\nb();\nc();', after: 'a();\nb();\ninserted();\nc();' },
  ]);
  assert.equal(result.text, 'a();\r\nb();\ninserted();\nc();\n');
});

test('applyChangesToText keeps a separator when lines are appended after an unterminated last line', () => {
  const result = applyChangesToText('// header', [
    { file: 'eof.ts', line: 1, before: '// header', after: '// header\nrun();' },
  ]);
  assert.equal(result.text, '// header\nrun();');
});

test('applyChangesToText keeps an unterminated EOF when a retained line becomes last', () => {
  const result = applyChangesToText('start();\nkeep();\nremove();', [
    { file: 'eof.ts', line: 1, before: 'start();\nkeep();\nremove();', after: 'updated();\nkeep();' },
  ]);
  assert.equal(result.text, 'updated();\nkeep();');
});

test('applyChangesToText preserves untouched LF and CRLF line endings in mixed-EOL files', () => {
  const before = [
    'function check(rows: number[]) {\n',
    '  const a = 1;\r\n',
    '\n',
    '  const b = 2;\n',
    '  return rows.filter(row => row > 0).length > 0;\n',
    '}\n',
  ].join('');
  const result = applyChangesToText(before, [
    {
      file: 'mixed.ts',
      line: 5,
      before: '  return rows.filter(row => row > 0).length > 0;',
      after: '  return rows.some(row => row > 0);',
    },
  ]);
  assert.equal(
    result.text,
    [
      'function check(rows: number[]) {\n',
      '  const a = 1;\r\n',
      '\n',
      '  const b = 2;\n',
      '  return rows.some(row => row > 0);\n',
      '}\n',
    ].join(''),
  );

  const crlfEdit = applyChangesToText(before, [
    {
      file: 'mixed.ts',
      line: 2,
      before: '  const a = 1;',
      after: '  const a = 2;',
    },
  ]);
  assert.equal(crlfEdit.text?.includes('  const a = 2;\r\n'), true);
  assert.equal(crlfEdit.text?.includes('function check(rows: number[]) {\n'), true);
});
