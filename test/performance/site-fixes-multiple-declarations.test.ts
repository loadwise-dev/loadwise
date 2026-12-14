import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { knownReadsFix } from '../../lib/performance/site-fixes/collection-lookups.js';
import preflightFixes from '../../lib/performance/site-fixes/delete-preflight.js';
import { preflightDigest } from '../../lib/performance/orm/drizzle-write-preflight.js';

for (const extraBinding of ['', ', count = computeCount()']) {
  const expected = extraBinding ? 'declines' : 'offers';
  test(`known reads builder ${expected} a whole-statement edit for "const users = await readUsers()${extraBinding}"`, () => {
    const text = `const orders = await readOrders();\nconst users = await readUsers()${extraBinding};`;
    const sourceFile = ts.createSourceFile('service.ts', text, ts.ScriptTarget.Latest, true);
    const second = sourceFile.statements[1];
    assert.ok(ts.isVariableStatement(second));
    const result = knownReadsFix({
      node: second.declarationList.declarations[0].initializer,
      finding: { ruleId: 'known-reads-awaited-serially', message: '' },
      load: () => null,
    });
    assert.equal(Boolean(result), !extraBinding);
  });

  test(`preflight builder ${expected} a whole-statement edit for "const [rows] = await read()${extraBinding}"`, () => {
    const text = `const [rows] = await read()${extraBinding};\nif (!rows.length) throw Error();\nawait remove();`;
    const sourceFile = ts.createSourceFile('service.ts', text, ts.ScriptTarget.Latest, true);
    const [read, , write] = sourceFile.statements;
    const result = preflightFixes['drizzle-write-preflight']({
      node: read,
      sourceFile,
      text,
      finding: { ruleId: 'drizzle-write-preflight', message: '', mysql2DeletePreflight: preflightDigest(read, write) },
      load: () => null,
    });
    assert.equal(Boolean(result), !extraBinding);
  });
}
