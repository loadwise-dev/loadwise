import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import type { CallExpression, Expression, Node } from 'typescript';
import { applyTransform, bindingView, runRuleVariants } from './rule-variants.js';
import type { RuleVariantSpec, TransformId, VariantFinding, VariantRunner } from '../types/rule-variants.js';

// --- (a) The harness on toy rules: each injected bug is caught by its transform and no other. ---

function toyLine(node: Node): VariantFinding {
  const sourceFile = node.getSourceFile();
  return { ruleId: '', line: sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile)).line + 1 };
}

function walk(node: Node, visit: (node: Node) => void, enterFunctions = true): void {
  ts.forEachChild(node, (child) => {
    visit(child);
    if (enterFunctions || !ts.isFunctionLike(child)) walk(child, visit, enterFunctions);
  });
}

function moduleOf(node: Node): string | undefined {
  for (let current: Node | undefined = node; current; current = current.parent) {
    if (ts.isImportDeclaration(current) && ts.isStringLiteral(current.moduleSpecifier))
      return current.moduleSpecifier.text;
  }
}

function requiredModule(expression: Expression | undefined): string | undefined {
  if (!expression || !ts.isCallExpression(expression)) return;
  const [argument] = expression.arguments;
  const isRequire = ts.isIdentifier(expression.expression) && expression.expression.text === 'require';
  return isRequire && argument && ts.isStringLiteral(argument) ? argument.text : undefined;
}

// `toy-imported-call`: a call of `run` from 'toy-lib' whose options do not set `safe: true`.
function toyImportedCall(bugs: ReadonlySet<TransformId>): VariantRunner {
  return (source) => {
    const { sourceFile, checker } = bindingView(source);
    const unwrap = (node: Expression) => (bugs.has('T1') ? node : ts.skipOuterExpressions(node));
    const declarationOf = (node: Expression) =>
      ts.isIdentifier(node) ? checker.getSymbolAtLocation(node)?.declarations?.[0] : undefined;
    const isRun = (callee: Expression): boolean => {
      const declaration = declarationOf(callee);
      if (declaration && ts.isImportSpecifier(declaration)) {
        const imported = bugs.has('T2') ? declaration.name : (declaration.propertyName ?? declaration.name);
        return imported.text === 'run' && moduleOf(declaration) === 'toy-lib';
      }
      if (declaration && ts.isBindingElement(declaration) && !bugs.has('T7')) {
        const imported = declaration.propertyName ?? declaration.name;
        const holder = declaration.parent.parent;
        return (
          ts.isIdentifier(imported) &&
          imported.text === 'run' &&
          ts.isVariableDeclaration(holder) &&
          requiredModule(holder.initializer) === 'toy-lib'
        );
      }
      let member: string | undefined;
      if (ts.isPropertyAccessExpression(callee)) member = callee.name.text;
      else if (ts.isElementAccessExpression(callee) && ts.isStringLiteral(callee.argumentExpression) && !bugs.has('T4'))
        member = callee.argumentExpression.text;
      if (member !== 'run' || !(ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)))
        return false;
      const receiver = declarationOf(unwrap(callee.expression));
      if (receiver && ts.isNamespaceImport(receiver)) return moduleOf(receiver) === 'toy-lib';
      return (
        !bugs.has('T7') &&
        receiver !== undefined &&
        ts.isVariableDeclaration(receiver) &&
        requiredModule(receiver.initializer) === 'toy-lib'
      );
    };
    const isSafe = (call: CallExpression) => {
      const [options] = call.arguments;
      if (!options || !ts.isObjectLiteralExpression(options)) return false;
      return options.properties.some((property) => {
        if (!ts.isPropertyAssignment(property)) return false;
        const name = property.name;
        const key = ts.isIdentifier(name) || (!bugs.has('T3') && ts.isStringLiteral(name)) ? name.text : undefined;
        return key === 'safe' && property.initializer.kind === ts.SyntaxKind.TrueKeyword;
      });
    };
    const findings: VariantFinding[] = [];
    walk(sourceFile, (node) => {
      if (ts.isCallExpression(node) && isRun(unwrap(node.expression)) && !isSafe(node))
        findings.push({ ...toyLine(node), ruleId: 'toy-imported-call' });
    });
    return findings;
  };
}

// `toy-handler-exit`: an inline `process.on('uncaughtException', ...)` handler that never exits.
function toyHandlerExit(bugs: ReadonlySet<TransformId>): VariantRunner {
  return (source) => {
    const { sourceFile, checker } = bindingView(source);
    const isProcess = (node: Expression) =>
      ts.isIdentifier(node) &&
      node.text === 'process' &&
      (bugs.has('T6') || !checker.getSymbolAtLocation(node)?.declarations?.length);
    const isProcessCall = (node: Node, method: string): node is CallExpression =>
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === method &&
      isProcess(node.expression.expression);
    const findings: VariantFinding[] = [];
    walk(sourceFile, (node) => {
      if (!isProcessCall(node, 'on')) return;
      const [event, handler] = node.arguments;
      if (!event || !ts.isStringLiteral(event) || event.text !== 'uncaughtException') return;
      if (!handler || !(ts.isArrowFunction(handler) || ts.isFunctionExpression(handler))) return;
      let exits = false;
      walk(handler.body, (inner) => (exits ||= isProcessCall(inner, 'exit')), bugs.has('T5'));
      if (!exits) findings.push({ ...toyLine(node), ruleId: 'toy-handler-exit' });
    });
    return findings;
  };
}

function toyCallSpec(bugs: ReadonlySet<TransformId> = new Set()): RuleVariantSpec {
  return {
    rule: 'toy-imported-call',
    run: toyImportedCall(bugs),
    positives: [
      "import { run } from 'toy-lib';\nrun({ mode: 'fast' });",
      "import * as lib from 'toy-lib';\nlib.run();",
    ],
    negatives: ["import { run } from 'toy-lib';\nrun({ safe: true });", "import { run } from 'other-lib';\nrun();"],
    transforms: ['T1', 'T2', 'T3', 'T4', 'T7'],
    excluded: { T5: 'the toy reads no suppressing statement', T6: 'the toy reads no global' },
  };
}

function toyHandlerSpec(bugs: ReadonlySet<TransformId> = new Set()): RuleVariantSpec {
  const covered = 'covered by toy-imported-call';
  return {
    rule: 'toy-handler-exit',
    run: toyHandlerExit(bugs),
    positives: ["process.on('uncaughtException', (error) => { console.error(error); });"],
    negatives: ["process.on('uncaughtException', () => { process.exit(1); });"],
    transforms: ['T5', 'T6'],
    shadows: ['process'],
    excluded: { T1: covered, T2: covered, T3: covered, T4: covered, T7: covered },
  };
}

function failingTransforms(spec: RuleVariantSpec): string[] {
  const failed = runRuleVariants(spec).filter(
    (outcome) => outcome.status === 'fail' || outcome.status === 'count-mismatch',
  );
  return [...new Set(failed.map((outcome) => outcome.transform))].sort();
}

test('rule variants: the correct toy rules keep every variant', () => {
  assert.deepEqual(failingTransforms(toyCallSpec()), []);
  assert.deepEqual(failingTransforms(toyHandlerSpec()), []);
});

test('rule variants: each transform catches its own bug class', () => {
  const callBugs: TransformId[] = ['T1', 'T2', 'T3', 'T4', 'T7'];
  for (const bug of callBugs) assert.deepEqual(failingTransforms(toyCallSpec(new Set([bug]))), [bug], bug);
  const handlerBugs: TransformId[] = ['T5', 'T6'];
  for (const bug of handlerBugs) assert.deepEqual(failingTransforms(toyHandlerSpec(new Set([bug]))), [bug], bug);
});

test('rule variants: a failure prints the original and the transformed source', () => {
  const failure = runRuleVariants(toyCallSpec(new Set(['T2']))).find((outcome) => outcome.status === 'count-mismatch');
  assert.ok(failure);
  assert.equal(failure.label, 'T2 positive 0');
  assert.match(failure.detail, /expected 1 finding\(s\), got 0/);
  assert.match(failure.detail, /--- original\nimport \{ run \} from 'toy-lib';/);
  assert.match(failure.detail, /--- T2 \(aliased named imports\)\nimport \{ run as run2 \} from 'toy-lib';\nrun2\(/);
});

test('rule variants: a transform that changes nothing is not applicable, never a silent pass', () => {
  const spec = {
    ...toyCallSpec(),
    positives: ["import { run } from 'toy-lib';\nrun();"],
    negatives: ["import { run } from 'other-lib';\nrun();"],
  };
  const t3 = runRuleVariants(spec).filter((outcome) => outcome.transform === 'T3');
  assert.deepEqual(
    t3.map(({ label, status }) => ({ label, status })),
    [
      { label: 'T3 coverage', status: 'fail' },
      { label: 'T3 positive 0', status: 'not-applicable' },
      { label: 'T3 negative 0', status: 'not-applicable' },
    ],
  );
});

test('rule variants: an inapplicable variant with a known gap fails explicitly', () => {
  const label = 'T3 positive 1';
  const outcomes = runRuleVariants({ ...toyCallSpec(), todo: { [label]: 'toy gap' } });
  const outcome = outcomes.find((entry) => entry.label === label);
  assert.equal(outcome?.status, 'fail');
  assert.match(outcome?.detail ?? '', /known gap.*no longer applicable.*changes nothing/i);
});

test('rule variants: syntax errors differ from finding-count mismatches', () => {
  const label = 'T6[process] positive 0';
  const spec = toyHandlerSpec();
  const invalid = runRuleVariants({
    ...spec,
    positives: spec.positives.map((source) => '#!/usr/bin/env node\n' + source),
    todo: { [label]: 'toy gap' },
  }).find((entry) => entry.label === label);
  assert.equal(invalid?.status, 'fail');
  assert.match(invalid?.detail ?? '', /produced invalid syntax/);

  const mismatch = runRuleVariants(toyHandlerSpec(new Set(['T6']))).find((entry) => entry.label === label);
  assert.equal(mismatch?.status, 'count-mismatch');
});

test('rule variants: T5 preserves semicolonless statements and directive prologues', () => {
  const source =
    "'use client'\n'use strict'\nfunction render() {\n  'use strict'\n  'custom directive'\n  show()\n}\nrender()";
  const transformed = applyTransform('T5', source);
  assert.ok(transformed);
  assert.match(
    transformed,
    /^'use client'\n'use strict'\nfunction render\(\) \{\n  'use strict'\n  'custom directive'\n/,
  );
  const { program, sourceFile } = bindingView(transformed);
  assert.deepEqual(program.getSyntacticDiagnostics(sourceFile), []);
});

test('rule variants: T5 uses a fresh name even for an escaped existing binding', () => {
  const source = 'const loadwiseUnused1 = 1; const loadwiseUnused\\u0032 = 2; show(loadwiseUnused1);';
  const transformed = applyTransform('T5', source);
  assert.ok(transformed);
  assert.match(transformed, /const loadwiseUnused3 = \(\) =>/);
  assert.doesNotMatch(transformed, /const loadwiseUnused[12] = \(\) =>/);
});

test('rule variants: T2 keeps the imported reference separate from an escaped parameter', () => {
  const source = "import { run } from 'toy-lib'; function invoke(run\\u0032: () => void) { run(); }";
  assert.equal(
    applyTransform('T2', source),
    "import { run as run3 } from 'toy-lib'; function invoke(run\\u0032: () => void) { run3(); }",
  );
});

test('rule variants: T4 preserves complete JSX tag names while rewriting value expressions', () => {
  const source = '<UI.List.Item>{data.label}<UI.List.Icon /></UI.List.Item>';
  assert.equal(
    applyTransform('T4', source, 'main.tsx'),
    "<UI.List.Item>{data['label']}<UI.List.Icon /></UI.List.Item>",
  );
});

test('rule variants: T6 can retain findings independent of the shadowed global', () => {
  const label = 'T6[process] positive 0';
  const spec = toyHandlerSpec();
  const merged = {
    ...spec,
    positives: spec.positives.map((source) => source + '\nreportIndependentIssue();'),
    run: (source: string) => [
      ...spec.run(source),
      ...(source.includes('reportIndependentIssue();') ? [{ ruleId: spec.rule }] : []),
    ],
    retainedFindings: { [label]: 1 },
  };
  assert.equal(runRuleVariants(merged).find((entry) => entry.label === label)?.status, 'pass');
  const staleSpec = { ...merged, retainedFindings: { 'T6[process] positive 9': 1 } };
  assert.throws(() => runRuleVariants(staleSpec), /retained finding count needs an existing positive T6 variant/);
});

test('rule variants: T7 leaves unknown default imports intact', () => {
  assert.equal(applyTransform('T7', "import render from 'esm-view';\nrender();"), undefined);
  assert.equal(applyTransform('T7', "import { default as render } from 'esm-view';\nrender();"), undefined);
});

test('rule variants: a fixture whose baseline is wrong fails before any variant runs', () => {
  const spec = { ...toyCallSpec(), negatives: ["import { run } from 'toy-lib';\nrun();"] };
  const outcomes = runRuleVariants(spec);
  assert.equal(outcomes.find((outcome) => outcome.label === 'baseline negative 0')?.status, 'count-mismatch');
  assert.ok(!outcomes.some((outcome) => outcome.label.endsWith(' negative 0') && outcome.transform !== 'baseline'));
});

test('rule variants: every transform is either applied or excluded with a reason', () => {
  const { T5: _ignored, ...excluded } = toyCallSpec().excluded;
  assert.throws(() => runRuleVariants({ ...toyCallSpec(), excluded }), /T5 must be either applied or excluded/);
  assert.throws(
    () => runRuleVariants({ ...toyCallSpec(), excluded: { ...excluded, T5: ' ' } }),
    /T5 needs an exclusion reason/,
  );
});

test('rule variants: the transforms keep fixtures readable', () => {
  const cases: [TransformId, string, string][] = [
    ['T1', 'a.b(c);\nnew Pool({});\nx?.y();', '((a).b)(c);\nnew (Pool)({});\nx?.y();'],
    [
      'T2',
      "import { run } from 'm';\nrun({ run });\nexport { run };\nfunction f(run: number) { return run; }",
      "import { run as run2 } from 'm';\nrun2({ run: run2 });\nexport { run2 as run };\nfunction f(run: number) { return run; }",
    ],
    ['T3', 'f({ a: 1, b, c() {}, __proto__: null });', "f({ 'a': 1, 'b': b, 'c'() {}, __proto__: null });"],
    ['T4', 'a.b?.c.d();', "a['b']?.['c']['d']();"],
    [
      'T5',
      "const child = spawn('ls');",
      "const child = spawn('ls'); const loadwiseUnused1 = () => { child.on('error', () => {}); process.exit(1); throw new Error('x'); };",
    ],
    ['T7', "import { a } from 'm';\na();", "const { a } = require('m');\na();\nexport {};"],
  ];
  for (const [id, source, expected] of cases) assert.equal(applyTransform(id, source), expected, id);
  assert.equal(
    applyTransform(
      'T7',
      "import d, { a, b as c, type T } from 'm';\nimport * as ns from 'n';\nimport { default as cp } from 'cp';\nimport 'side';",
      'main.ts',
      { commonJsDefaultModules: ['m', 'cp'] },
    ),
    "import { type T } from 'm';\nconst d = require('m');\nconst { a, b: c } = require('m');\nconst ns = require('n');\nconst cp = require('cp');\nrequire('side');",
  );
  assert.equal(
    applyTransform('T6', "'use client';\nprocess.env.X;", 'main.ts', { shadow: 'process' }),
    "'use client';\nconst process = { env: Object.create(null), exitCode: 0, on() {}, once() {}, prependOnceListener() {}, exit() {} };\nprocess.env.X;\nexport {};",
  );
  assert.equal(
    applyTransform('T6', 'const process = {};\nprocess.env.X;', 'main.ts', { shadow: 'process' }),
    undefined,
  );
  assert.equal(applyTransform('T6', 'config.process.env;', 'main.ts', { shadow: 'process' }), undefined);
  assert.equal(
    applyTransform('T4', 'import.meta.env.X;\n<Foo.Bar />;', 'view.tsx'),
    "import.meta['env']['X'];\n<Foo.Bar />;",
  );
});
