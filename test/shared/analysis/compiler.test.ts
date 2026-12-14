import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import nativeSyntax from '../../../lib/performance/engine/native-syntax.js';
import { isDefaultLibrary, withSyntax } from '../../../lib/shared/analysis/compiler.js';

test('bundled library recognition works on its first call under native syntax', () => {
  const directory = path.dirname(ts.getDefaultLibFilePath({}));
  const file = path.join(directory, 'lib.es2022.d.ts');
  const checker = ts.createProgram([], { noLib: true }).getTypeChecker();
  const library = (filename: string) => ts.createSourceFile(filename, '', ts.ScriptTarget.Latest);
  withSyntax(nativeSyntax, () => {
    assert.equal(isDefaultLibrary(checker, library(file)), true);
    assert.equal(isDefaultLibrary(checker, library(file.toUpperCase())), !ts.sys.useCaseSensitiveFileNames);
    assert.equal(isDefaultLibrary(checker, library(path.join(directory, 'other', 'lib.es2022.d.ts'))), false);
  });
});
