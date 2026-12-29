import assert from 'node:assert/strict';
import test from 'node:test';
import { applyRewrites, maskPhpTemplate } from '../../lib/shared/analysis/polyglot-compatibility.js';
import type { AstGrepMatch } from '../../lib/performance/types/ast-grep-match.js';

function makeMatch(ruleId: string, source: string, text: string, startIndex?: number): AstGrepMatch {
  const start = startIndex ?? source.indexOf(text);
  const lineStart = source.lastIndexOf('\n', start - 1) + 1;
  return {
    ruleId,
    message: 'test',
    file: 'test',
    text,
    language: 'Go',
    range: {
      start: { line: 0, column: start - lineStart },
      byteOffset: { start, end: start + text.length },
    },
  };
}

test('maskPhpTemplate masks exponent-shaped static class names and leaves controls intact', () => {
  const body = 'e123::run(); $result = E7::next(); useClass(e42\\Model\\Item::class);';
  const controls =
    "echo 1e123; $e123::run(); \\e123::run(); Name123::run(); 'e123::'; /* e123:: */ // e123::\n" +
    'namespace e123\\Model; use e123\\Model\\Item;\n' +
    'echo <<<TEXT\ne123::\nTEXT;\n';
  const source = '<?php\n' + body + '\n' + controls;
  const want = '     \n_123::run(); $result = _7::next(); useClass(_42\\Model\\Item::class);\n' + controls;
  assert.equal(maskPhpTemplate(Buffer.from(source))?.toString('utf8'), want);
  assert.equal(maskPhpTemplate(Buffer.from('<?php\n' + controls)), undefined);
});

test('maskPhpTemplate masks NUL bytes inside single-quoted PHP strings only', () => {
  const source = "<?php echo 'a\0field\0';";
  assert.equal(maskPhpTemplate(Buffer.from(source))?.toString('utf8'), "      echo 'a_field_';");
  for (const invalid of ['<?php echo \0;', "<?php echo 'foo\0", '<?php /* \0 */', '<?php echo "foo\0";']) {
    assert.equal(maskPhpTemplate(Buffer.from(invalid)), undefined, invalid);
  }
});

test('applyRewrites masks valid C# 13 allows ref struct anti-constraints only', () => {
  const cases: readonly [string, string | undefined][] = [
    ['class C<T> where T : allows ref struct { }', 'class C<T> where T : allows_ref_struct { }'],
    [
      'class C<T> where T : class, new(), allows  ref\tstruct { }',
      'class C<T> where T : class, new(), allows__ref_struct { }',
    ],
    [
      'void M<T, U>() where T : struct where U : allows ref struct;',
      'void M<T, U>() where T : struct where U : allows_ref_struct;',
    ],
    [
      'interface I<T>\n    where T :\n        allows ref struct { }',
      'interface I<T>\n    where T :\n        allows_ref_struct { }',
    ],
    ['class C : allows ref struct { }', undefined],
    ['class C<T> where T : I { void M() { allows ref struct x; } }', undefined],
    ['class C<T> where T : allows\nref struct { }', undefined],
  ];
  for (const [source, want] of cases) {
    const evidence = makeMatch('syntax-error', source, 'allows');
    const updated = applyRewrites('CSharp', [evidence], Buffer.from(source));
    assert.equal(updated?.toString('utf8'), want, source);
  }
  const candidate = makeMatch('csharp-conditional-access-in-error', 'allows where T : allows ref struct', 'allows', 0);
  assert.equal(applyRewrites('CSharp', [candidate], Buffer.from('allows where T : allows ref struct')), undefined);
});

test('applyRewrites allows Go new() slice value literals and rejects bare/malformed slice types', () => {
  const cases: readonly [string, boolean][] = [
    ['[]byte', false],
    [' []byte', false],
    [' map[string]int', false],
    ['[]string{}', true],
    [' []int{1, 2}', true],
    ['[]int{,}', false],
    ['[]int{3, 4}[index]', true],
    ['[]string{"value"}', true],
    ['[]int{3,,4}', false],
    ['[]int{3}, 4', false],
    ['[]int{3}[', false],
  ];
  for (const [argument, recoverable] of cases) {
    const source = `new(${argument})`;
    const evidence = makeMatch('go-new-call-candidate', source, 'new', 0);
    const updated = applyRewrites('Go', [evidence], Buffer.from(source));
    assert.equal(updated !== undefined, recoverable, source);
  }
});

test('applyRewrites masks Go 1.27 multi-param, ~[]T, and generic method type parameter lists', () => {
  const prefix = 'func (client *Client) Read';
  const cases: readonly [string, boolean][] = [
    ['[S ~[]T, T any]', true],
    ['[Item Row[ID], ID any]', true],
    ['[T any]', true],
    ['[T 2]', false],
    ['[R Row[T], T return]', false],
    ['[S ~[]T, T]', false],
    ['[S ~[], T any]', false],
    ['[S ~[]T,, T any]', false],
  ];
  for (const [parameters, recoverable] of cases) {
    const source = `${prefix}${parameters}(ctx Context) {}`;
    const start = prefix.length + 1;
    const text = parameters.slice(1).trim().split(/\s+/)[0];
    const evidence = makeMatch('syntax-error', source, text, start);
    const updated = applyRewrites('Go', [evidence], Buffer.from(source));
    if (recoverable) {
      assert.equal(updated?.toString('utf8'), source.replace(parameters, ' '.repeat(parameters.length)), parameters);
    } else {
      assert.equal(updated, undefined, parameters);
    }
  }
});
