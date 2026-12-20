import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { extractionEdit } from '../../lib/maintainability/site-fixes/extract-block.js';
import { dataFlowOf } from '../../lib/maintainability/site-fixes/extract-block-flow.js';
import { functionWithBody } from '../../lib/maintainability/site-fixes/helpers.js';
import { originalProgram, typeChecksAsBefore } from '../../lib/maintainability/site-fixes/isolated-program.js';

test('isolated rewrite checks keep same-named sources separate when library lookups repeat', () => {
  const missingModuleCode = 2307;
  for (const [folder, type, value, invalid] of [
    ['counts', 'number', '42', '"item"'],
    ['labels', 'string', '"item"', '42'],
  ] as const) {
    const text = `import { missing } from './unresolved';
const items = new Set<${type}>();
items.add(${value});`;
    const source = ts.createSourceFile(`${folder}/same.ts`, text, ts.ScriptTarget.Latest, true);
    const diagnostics = originalProgram(source).getSemanticDiagnostics(source);
    assert.deepEqual(
      diagnostics.map((diagnostic) => diagnostic.code),
      [missingModuleCode],
    );
    assert.equal(typeChecksAsBefore(source, text + `\nitems.add(${value});`), true);
    assert.equal(typeChecksAsBefore(source, text + `\nitems.add(${invalid});`), false);
  }
});

test('block extraction can move a collection alongside four parameters but cannot pass a fifth', () => {
  function extract(expression: string) {
    const text = `function select(rows: number[], minimum: number, maximum: number, scale: number, offset: number) {
  const selected: number[] = [];
  for (const row of rows) {
    if (row >= minimum && row <= maximum) selected.push(${expression});
  }
  return selected;
}`;
    const source = ts.createSourceFile('select.ts', text, ts.ScriptTarget.Latest, true);
    const declaration = source.statements[0];
    assert.ok(functionWithBody(declaration) && ts.isBlock(declaration.body));
    return extractionEdit(declaration.body.statements[1], declaration, source);
  }
  const extraction = extract('row * scale');
  assert.ok(extraction);
  assert.equal(extraction.edits[0].text, '  const selected = buildSelected(rows, minimum, maximum, scale);');
  assert.equal(extract('row * scale + offset'), undefined);
});

test('a read-only extraction defers the enclosing reference walk until the references are needed', (context) => {
  const text = `function visit(rows: number[], label: string) {
  for (const row of rows) {
    print(label, row);
  }
  return rows.length;
}`;
  const source = ts.createSourceFile('visit.ts', text, ts.ScriptTarget.Latest, true);
  const declaration = source.statements[0];
  assert.ok(functionWithBody(declaration) && ts.isBlock(declaration.body));
  const checker = originalProgram(source).getTypeChecker();
  const lookup = context.mock.method(checker, 'getSymbolAtLocation');
  const flow = dataFlowOf(declaration.body.statements[0], declaration, checker);
  assert.ok(flow);
  const [rows, label] = flow.variables;
  const checkedLength = () => lookup.mock.calls.some((call) => call.arguments[0].getText(source) === 'length');
  assert.equal(checkedLength(), false);
  assert.equal(rows.references.length, 3);
  assert.equal(checkedLength(), true);
  const lookups = lookup.mock.callCount();
  assert.equal(label.references.length, 2);
  assert.equal(lookup.mock.callCount(), lookups);
});

test('extracting an assignment still checks closures outside the chosen statement', () => {
  function analyze(read: string) {
    const source = ts.createSourceFile(
      'total.ts',
      `function total(rows: number[]) {
  let sum = 0;
  for (const row of rows) {
    sum += row;
  }
  return ${read};
}`,
      ts.ScriptTarget.Latest,
      true,
    );
    const declaration = source.statements[0];
    assert.ok(functionWithBody(declaration) && ts.isBlock(declaration.body));
    return dataFlowOf(declaration.body.statements[1], declaration, originalProgram(source).getTypeChecker());
  }
  assert.equal(analyze('sum')?.returned?.symbol.name, 'sum');
  assert.equal(analyze('() => sum'), undefined);
});
