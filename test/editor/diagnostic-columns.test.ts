import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { buildDiagnostics } from '../../lib/editor/diagnostics.js';
import { createEditorDocument, wordRangeAt } from '../../lib/editor/editor-document.js';

test('a fallback range spans the complete supplementary character inside a token', () => {
  const root = path.resolve('project');
  const file = 'example.ts';
  const document = createEditorDocument(path.join(root, file), 'a\u{1f600}b');
  for (const column of [2, 3]) {
    const [entry] = buildDiagnostics(
      root,
      'loadwise perf',
      [{ file, line: 1, column, ruleId: 'test', message: 'Example' }],
      { documentFor: () => document },
    );
    assert.deepEqual(entry.diagnostic.range, { start: { line: 0, character: 1 }, end: { line: 0, character: 3 } });
  }
});

test('closed editor files retain their language associations', () => {
  for (const [filename, language] of Object.entries({
    'site.astro': 'astro',
    'site.htm': 'html',
    'config.yaml': 'yaml',
    'config.yml': 'yaml',
    Dockerfile: 'dockerfile',
    'Dockerfile.dev': 'dockerfile',
    'dev.dockerfile': 'dockerfile',
  })) {
    assert.equal(createEditorDocument(filename, '').languageId, language);
  }
});

test('C# client aliases agree on diagnostic columns after a supplementary Unicode character', () => {
  const root = path.resolve('project');
  const text = '/*\u{1f600}*/ risky();';
  const utf16 = text.indexOf('risky');
  const codePoints = Array.from(text.slice(0, utf16)).length;
  for (const [languageId, file, column] of [
    ['cs', 'example.cs', codePoints],
    ['csharp', 'example.cs', codePoints],
    ['typescript', 'example.ts', utf16],
  ] as const) {
    const document = createEditorDocument(path.join(root, file), text, { languageId });
    const [entry] = buildDiagnostics(
      root,
      'loadwise perf',
      [{ file, line: 1, column: column + 1, ruleId: 'test', message: 'Example' }],
      {
        documentFor: () => document,
      },
    );
    assert.equal(entry.diagnostic.range.start.character, utf16, languageId);
  }
});

test('wordRangeAt preserves VS Code word boundaries across numbers, identifiers, punctuation, and Unicode', () => {
  const line = 'const x = -12.34f + .5 + foo_bar(1.2.3) /*\u{1f600}*/ 42';
  const doc = createEditorDocument('example.ts', line);
  const textAt = (character: number) => {
    const range = wordRangeAt(doc, { line: 0, character });
    return range ? line.slice(range.start.character, range.end.character) : undefined;
  };
  assert.equal(textAt(0), 'const');
  assert.equal(textAt(5), 'const');
  assert.equal(textAt(line.indexOf('-12.34f')), '-12.34f');
  assert.equal(textAt(line.indexOf('.34f')), '-12.34f');
  assert.equal(textAt(line.indexOf('.5')), '.5');
  assert.equal(textAt(line.indexOf('foo_bar')), 'foo_bar');
  assert.equal(textAt(line.indexOf('1.2.3')), '1.2');
  assert.equal(textAt(line.indexOf('.3)')), '1.2');
  assert.equal(textAt(line.indexOf('.3)') + 1), '.3');
  assert.equal(textAt(line.indexOf('\u{1f600}')), '\u{1f600}');
  assert.equal(textAt(line.indexOf('42')), '42');
  assert.equal(textAt(line.indexOf('+')), undefined);
  assert.equal(wordRangeAt(doc, { line: -1, character: 0 }), undefined);
  assert.equal(wordRangeAt(doc, { line: 1, character: 0 }), undefined);
  const longDigits = createEditorDocument('digits.ts', '1'.repeat(50_000));
  assert.deepEqual(wordRangeAt(longDigits, { line: 0, character: 100 }), {
    start: { line: 0, character: 0 },
    end: { line: 0, character: 50_000 },
  });
  assert.equal(wordRangeAt(longDigits, { line: 0, character: 50_001 }), undefined);
});

test('local word lookup matches full-line tokenization at every numeric and Unicode boundary', () => {
  const fragments = ['12.3.4', '-.5f', 'x2', '_name', '😀', '0x23.5'];
  const separators = ['', ' ', '.', '-', '/', '\t'];
  const lines = fragments.flatMap((left) =>
    fragments.flatMap((right) => separators.map((separator) => left + separator + right)),
  );
  for (const text of lines) {
    const document = createEditorDocument('sample.ts', text);
    // This alphabet uses only whitespace, dots, slashes and hyphens as word separators.
    const words = [...text.matchAll(/-?\d*\.\d+\w*|[^\s./-]+/gu)];
    for (let character = -1; character <= text.length + 1; character++) {
      const match = words.find((word) => word.index <= character && character <= word.index + word[0].length);
      const expected = match && {
        start: { line: 0, character: match.index },
        end: { line: 0, character: match.index + match[0].length },
      };
      assert.deepEqual(wordRangeAt(document, { line: 0, character }), expected, text + ' at ' + character);
    }
  }
});
