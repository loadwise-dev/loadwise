import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { buildDiagnostics } from '../../lib/editor/diagnostics.js';
import { createEditorDocument } from '../../lib/editor/editor-document.js';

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
