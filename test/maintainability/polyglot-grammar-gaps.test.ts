import test, { type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { tempDirectory } from '../shared/temp-project.js';
import { scanPolyglotFolder } from './polyglot-cli.js';
import { relatedFilesOf } from '../types/polyglot-report.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';

function scan(context: TestContext, sources: Record<string, string>) {
  const root = tempDirectory(context, 'maintainability-grammar-gaps-');
  for (const [name, source] of Object.entries(sources)) fs.writeFileSync(path.join(root, name), source);
  return scanPolyglotFolder(root);
}

const deepGo = (name: string) => `package main

func ${name}(items []int, limit int) *int {
	for _, item := range items {
		if item > 0 {
			for limit > 0 {
				if item > limit {
					total := item + limit
					return new(total * 2)
				}
				limit--
			}
		}
	}
	return new(int)
}
`;

test(
  'Go generic methods preserve body findings and reject invalid type parameters and bodies',
  nativeOnly,
  (context) => {
    const method = deepGo('(store *Store) Read[T Item]').replace('new(total * 2)', '&total');
    const { findings, skipped } = scan(context, {
      'method.go': method,
      'slice.go': method
        .replace('[T Item]', '[S ~[]T, T any]')
        .replace('return &total', 'return new([]int{3, 4}[total])'),
      'generic.go': method.replace('[T Item]', '[R Row[T], T any]').replace('return &total', 'return new(total)'),
      'receiver.go': 'package main\nfunc (d Deps) Get[H Handle](k ModuleKey) (H, bool) { return h, true }',
      'keyword.go': method.replace('[T Item]', '[T return]'),
      'broken.go': method.replace('return &total', 'return 1 +'),
      'constraint.go': method.replace('[T Item]', '[T 2]'),
      'missing.go': method.replace('[T Item]', '[S ~[]T, T]'),
    });
    assert.deepEqual(skipped.map((issue) => issue.file).sort(), [
      'broken.go',
      'constraint.go',
      'keyword.go',
      'missing.go',
    ]);
    assert.deepEqual(findings.map(({ file, line, ruleId }) => [file, line, ruleId]).sort(), [
      ['generic.go', 7, 'deep-control-flow'],
      ['method.go', 7, 'deep-control-flow'],
      ['slice.go', 7, 'deep-control-flow'],
    ]);
  },
);

test('Go 1.26 new(expr) calls parse and keep their findings', nativeOnly, (context) => {
  const { findings, skipped } = scan(context, {
    'deep.go': deepGo('Deep'),
    'values.go': `package main

import "time"

type Params struct{ Env *string; At *time.Time; On *bool }

func values() Params {
	buffer := new([]byte)
	_ = buffer
	return Params{Env: new("dev"), At: new(time.Now().UTC()), On: new(isOn())}
}

// Error recovery folds the second call into the first one's ERROR node, so it needs a second retry.
func paths() { move("app", new("/"), new("parent")) }
`,
  });
  assert.deepEqual(skipped, []);
  assert.deepEqual(
    findings.map(({ file, line, ruleId }) => [file, line, ruleId]),
    [['deep.go', 7, 'deep-control-flow']],
  );
});

test('duplicate Go bodies compare their original new(expr) text', nativeOnly, (context) => {
  const { findings, skipped } = scan(context, {
    'first.go': deepGo('First'),
    'second.go': deepGo('Second'),
    // The retry renames `new` to `ne_` internally; a body that really says `ne_` is different code.
    'renamed.go': deepGo('Renamed').replace('new(total', 'ne_(total'),
  });
  assert.deepEqual(skipped, []);
  const duplicates = findings.filter(({ ruleId }) => ruleId === 'duplicate-implementation');
  assert.equal(duplicates.length, 1);
  assert.deepEqual([duplicates[0].file, ...relatedFilesOf(duplicates[0])], ['first.go', 'second.go']);
});

test('Go new accepts slice values and rejects malformed literals', nativeOnly, (context) => {
  const { skipped } = scan(context, {
    'literal.go': 'package main\n\nfunc names() *[]string { return new([]string{"a"}) }\n',
    'empty.go': 'package main\n\nfunc names() *[]string { return new([]string{}) }\n',
    'broken.go': 'package main\n\nfunc names() *[]string { return new([]string{"a",,"b"}) }\n',
  });
  assert.deepEqual(
    skipped.map(({ file }) => file),
    ['broken.go'],
  );
});

test('C++ Windows callbacks retain body findings and report invalid bodies', nativeOnly, (context) => {
  const callback = [
    '#include <windows.h>',
    'BOOL WINAPI Dispatch(DWORD eventCode) {',
    '  if (eventCode) {',
    '    if (eventCode) {',
    '      if (eventCode) {',
    '        if (eventCode) { return TRUE; }',
    '      }',
    '    }',
    '  }',
    '  return FALSE;',
    '}',
  ].join('\n');
  const { findings, skipped } = scan(context, {
    'callback.cpp': callback,
    'broken.cpp': callback.replace('return TRUE;', 'return 1 + ;'),
  });
  assert.deepEqual(
    skipped.map(({ file }) => file),
    ['broken.cpp'],
  );
  assert.deepEqual(
    findings.map(({ file, line, ruleId }) => [file, line, ruleId]),
    [['callback.cpp', 6, 'deep-control-flow']],
  );
});

test('PHP quoted NUL bytes preserve body findings and leave real parse errors visible', nativeOnly, (context) => {
  const source =
    "<?php\nfunction read($ok) {\n  $v = 'a\0member\0b';\n  if ($ok) { if ($ok) { if ($ok) { if ($ok) { return $v; } } } }\n}\n";
  const { skipped, findings } = scan(context, {
    'string.php': source,
    'broken.php': source.replace('return $v;', 'return 1 +* 2;'),
  });
  assert.deepEqual(
    skipped.map(({ file }) => file),
    ['broken.php'],
  );
  assert.deepEqual(
    findings.map(({ file, line, ruleId }) => [file, line, ruleId]),
    [['string.php', 4, 'deep-control-flow']],
  );
});

test('Kotlin annotated function types parse in parameters, properties and type arguments', nativeOnly, (context) => {
  const { findings, skipped } = scan(context, {
    'Screen.kt': `fun Screen(content: @Composable () -> Unit) {}
fun Row(content: @Composable RowScope.() -> Unit = {}) {}
val slot: @Composable (Int) -> Unit = {}
fun Slots(items: List<@Composable () -> Unit>, fallback: (@Composable () -> Unit)?) {}
@Suppress("unused") fun Deep(values: List<Int>, render: @Composable (Int) -> Unit) {
    for (value in values) {
        if (value > 0) {
            while (value > 1) {
                if (value > 2) {
                    render(value)
                }
            }
        }
    }
}
`,
  });
  assert.deepEqual(skipped, []);
  assert.deepEqual(
    findings.map(({ file, line, ruleId }) => [file, line, ruleId]),
    [['Screen.kt', 9, 'deep-control-flow']],
  );
});

test('C __typeof__ of an address parses in typedefs and function bodies', nativeOnly, (context) => {
  const { skipped, languageCounts } = scan(context, {
    'bridge.h': `typedef __typeof__(&native_core_thumbhash) NativeCoreThumbhashFn;
typedef typeof(&other) OtherFn;
int read_flag(int value) { __typeof__(&value) pointer = &value; return *pointer & 1; }
`,
  });
  assert.deepEqual(languageCounts, { C: 1 });
  assert.deepEqual(skipped, []);
});
