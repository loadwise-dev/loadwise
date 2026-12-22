// Records what the TypeScript fix helpers return for the inputs of their former TypeScript tests, for
// helpers_test.go here and in source/frontend:
//   node record.mjs --dist <built loadwise dist folder>
import { createRequire } from 'node:module';
import { writeFileSync } from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const dist = path.resolve(process.argv[process.argv.indexOf('--dist') + 1]);
const load = (file) => import(pathToFileURL(path.join(dist, 'lib', file)).href);
const ts = createRequire(path.join(dist, 'lib', 'x.js'))('typescript');
const { booleanGuardReturns } = await load('maintainability/site-fixes/boolean-returns.js');
const { singleLine, functionWithBody } = await load('maintainability/site-fixes/helpers.js');
const { forOwnNodes, receiverUse } = await load('maintainability/site-fixes/extract-block-ast.js');
const { ownStatements } = await load('maintainability/site-fixes/extract-block-measure.js');
const { addOptionsArgument } = await load('performance/site-fixes/helpers.js');
const { extractionEdit } = await load('maintainability/site-fixes/extract-block.js');
const { dataFlowOf } = await load('maintainability/site-fixes/extract-block-flow.js');
const { originalProgram, typeChecksAsBefore } = await load('maintainability/site-fixes/isolated-program.js');
const { hasCommentBetween } = await load('performance/site-fixes/helpers.js');
const { angularTrackingCandidate } = await load('performance/frontend/template-tracking.js');

const parse = (file, text) => ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
const orNull = (value) => (value === undefined ? null : value);

const choose = (matched, otherwise) => `function choose(check, next) {
  if (check()) return ${matched};
  return ${otherwise};
}`;
const same = `function same(a, b) {
  if ((a === b)) return true;
  return false;
}`;
const allowed = `function allowed(input) {
  if (input === true) return true;
  return input === 1;
}`;
const booleanSources = [
  ...[
    ['true', 'next()'],
    ['false', 'next()'],
    ['next()', 'true'],
    ['next()', 'false'],
    ['false', 'true'],
    ['true', 'false'],
  ].map(([matched, otherwise]) => ['example.cjs', choose(matched, otherwise)]),
  ['example.cjs', same],
  ['example.cjs', same.replace('return true;', 'return false;').replace('return false;\n}', 'return true;\n}')],
  [
    'example.cjs',
    `function active(check, first, second) {
  if (!check) return false
  return first ?? second
}`,
  ],
  ['example.cjs', allowed.replace('return true;', '{ observe(); return true; }')],
  ['example.cjs', allowed.replace('return true;', 'return true; // audit')],
  ['example.cjs', allowed.replace('  return input', '  /* decision */\n  return input')],
  ['example.cjs', allowed.replace('return true;', 'return input;')],
  ['example.ts', allowed],
  ['example.ts', allowed.replace('(input)', '(input: unknown): boolean')],
];
const booleanReturns = booleanSources.map(([file, source]) => {
  const sourceFile = parse(file, source);
  const [declaration] = sourceFile.statements;
  const edits = booleanGuardReturns(declaration.body, declaration, sourceFile);
  return { file, source, edits: edits.map(({ start, end, text }) => ({ start, end, text })) };
});

const listed = 'matches(\n  [1,,\n  ],\n  {\n    count:  2,\n  },\n)';
const joinedLines = [
  listed,
  listed.replaceAll('\n', '\r\n'),
  '[,\n]',
  '[1, ,\n]',
  '[1,\n  ,\n]',
  '[1,\r\n  ,\r\n]',
  'matches(\n  // preserve this\n  value\n)',
  'matches(\n  `two\nlines`\n)',
  'items.some(item => {\n  record(item)\n  return item.ok\n})',
  'items.some(item => {\n  return\n  item.ok;\n})',
  'items.some(item => {\n  record(item);\n  return item.ok;\n})',
].map((source) => ({ source, joined: orNull(singleLine(source, parse('sample.ts', source).statements[0])) }));

const comments = [
  'queue.add(`a-${id}`, data /* note */);',
  'log(`n=${n}`); // keep',
  'log(`${a}-${ { b: 1 }.b }`); // nested braces',
  'const pattern = /a\\/\\//;',
  'const url = `${base}//x`;',
  'if (ok) return /\\/*x/.test(path);',
  'const half = total / 2; // rounded later',
  'const ratio = (a + b) / c / d;',
].map((source) => ({ source, found: hasCommentBetween(source, 0, source.length) }));

const select = (pushed) => `function select(rows: number[], minimum: number, maximum: number, scale: number, offset: number) {
  const selected: number[] = [];
  for (const row of rows) {
    if (row >= minimum && row <= maximum) selected.push(${pushed});
  }
  return selected;
}`;
const extractions = ['row * scale', 'row * scale + offset'].map((pushed) => {
  const source = select(pushed);
  const sourceFile = parse('select.ts', source);
  const [declaration] = sourceFile.statements;
  if (!functionWithBody(declaration)) throw new Error('not a function');
  const extraction = extractionEdit(declaration.body.statements[1], declaration, sourceFile);
  const edits = extraction && extraction.edits.map(({ start, end, text }) => ({ start, end, text }));
  return { source, edits: orNull(edits) };
});

const total = (read) => `function total(rows: number[]) {
  let sum = 0;
  for (const row of rows) {
    sum += row;
  }
  return ${read};
}`;
const flows = ['sum', '() => sum'].map((read) => {
  const source = total(read);
  const sourceFile = parse('total.ts', source);
  const [declaration] = sourceFile.statements;
  const flow = dataFlowOf(declaration.body.statements[1], declaration, originalProgram(sourceFile).getTypeChecker());
  return { source, found: flow !== undefined, returned: orNull(flow?.returned?.symbol.name) };
});

const rewrites = [
  ['counts', 'number', '42', '"item"'],
  ['labels', 'string', '"item"', '42'],
].flatMap(([folder, type, value, invalid]) => {
  const source = `import { missing } from './unresolved';
const items = new Set<${type}>();
items.add(${value});`;
  const sourceFile = parse(`${folder}/same.ts`, source);
  return [value, invalid].map((added) => {
    const rewritten = `${source}\nitems.add(${added});`;
    return { file: `${folder}/same.ts`, source, rewritten, accepted: typeChecksAsBefore(sourceFile, rewritten) };
  });
});

const expression = 'let item of items';
const nativeLoop = '<li *ngFor="let item of items" [id]="item.kind"></li>';
const underscored = '<li *ngFor="let item of _items" [attr.id]="item.kind"></li>';
const templates = [
  [nativeLoop],
  ['<my-row *ngFor="let item of items" [id]="item.kind"></my-row>'],
  ['<my-row *ngFor="let item of items" [attr.id]="item.kind"></my-row>'],
  [`<ng-container *ngIf="otherItems as items">${nativeLoop}</ng-container>`],
  [`<ng-template let-items>${nativeLoop}</ng-template>`],
  [`<input #items>${nativeLoop}`],
  [`<ng-container *ngIf="otherItems &#97;s items">${nativeLoop}</ng-container>`],
  [`@let items = otherItems; ${nativeLoop}`],
  [`@for (items of groups; track items) { ${nativeLoop} }`],
  [`<ng-container *ngIf="visible as shown">${nativeLoop}</ng-container>`],
  [`<input #trackListItem2>${nativeLoop}`],
  [underscored, 'let item of _items'],
  [`<ng-container *ngIf="otherItems as &lowbar;items">${underscored}</ng-container>`, 'let item of _items'],
  [`<ng-container *ngIf="otherItems as &UnderBar;items">${underscored}</ng-container>`, 'let item of _items'],
].map(([template, looped = expression]) => ({
  template,
  expression: looped,
  candidate: orNull(angularTrackingCandidate(template, looped)),
}));

// The library declaration of Math must sit between the start of collect and the loop, so <<PADDING>> becomes this long.
const paddingLength = 100_000;
const statementSources = {
  'collect.ts': `function collect(rows: number[]) {
  /*<<PADDING>>*/
  const out: number[] = [];
  for (const row of rows) {
    const rounded = Math.round(row);
    out.push(rounded);
  }
  return out;
}`,
  'empty.ts': [
    "import { Doc } from './doc';",
    'export function collect(doc: Doc, out: string[]) {',
    '  for (const response of Object.values(doc.responses ?? {})) {',
    "    if (!response || '$ref' in response) continue;",
    '    for (const media of Object.values(response.content ?? {})) {',
    '      out.push(media.example);',
    '      out.push(media.schema);',
    '      out.push(media.other);',
    '    }',
    '  }',
    '}',
  ].join('\n'),
  'caught.ts': [
    "import { z } from 'zod';",
    'export function collect(input: string, out: string[]) {',
    '  try {',
    '    JSON.parse(input);',
    '  } catch (error) {',
    '    if (error instanceof z.ZodError) {',
    '      for (const issue of error.issues) {',
    '        out.push(issue.message);',
    '        out.push(issue.path);',
    '      }',
    '    }',
    '  }',
    '}',
  ].join('\n'),
};
const statementExtractions = Object.entries(statementSources).map(([file, source]) => {
  const sourceFile = parse(file, source.replace('<<PADDING>>', ' '.repeat(paddingLength)));
  const fn = sourceFile.statements.find(functionWithBody);
  const statements = ownStatements(fn).map((statement) => {
    const extraction = extractionEdit(statement, fn, sourceFile);
    return orNull(extraction && extraction.edits.map(({ start, end, text }) => ({ start, end, text })));
  });
  return { file, source, paddingLength, statements };
});

// The TypeScript test chained 5500 terms; the Go parser refuses a tree that deep, as a scan of such a file does.
const scopeSource = `{
    this.value${'+1'.repeat(500)};
    ignored(child);
    const nested = () => inner;
    function local(){ return arguments; }
    last;
  }
  { const arrow = () => arguments; }`;
const [ownBlock, arrowBlock] = parse('scope.ts', scopeSource).statements;
const ownNames = [];
forOwnNodes(ownBlock, (node) => {
  if (ts.isCallExpression(node)) return false;
  if (ts.isIdentifier(node)) ownNames.push(node.text);
});
const scope = { source: scopeSource, ownNames, receivers: [receiverUse(ownBlock), receiverUse(arrowBlock)] };

const optionArguments = ['read /* ( retry */ ();', 'read(url);', 'read(url,);', 'read(\n  url\n);'].map((source) => {
  const sourceFile = parse('sample.ts', source);
  const { start, end, text } = addOptionsArgument(sourceFile.statements[0].expression, 'timeout: 500', source);
  return { source, edit: { start, end, text } };
});

const write = (file, value) => writeFileSync(path.join(import.meta.dirname, file), `${JSON.stringify(value, null, 1)}\n`);
write('cases.json', {
  booleanReturns,
  joinedLines,
  comments,
  extractions,
  statementExtractions,
  scope,
  optionArguments,
  flows,
  rewrites,
});
write('../../../source/frontend/testdata/helpers/angular-candidates.json', templates);
