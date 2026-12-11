import ts from 'typescript';
import { walkNodes } from '../analysis/walk.js';
import { targetsEnclosingTypeParameter } from './generic-assertion-target.js';
import { checkTypeEscapeHatches } from './type-escape-hatches.js';
import { isExcludedSource } from './unowned-source.js';
import { hasTestCaseFileName, testPathKindInProject } from '../../shared/analysis/execution-context.js';
import { originalProgram } from '../site-fixes/isolated-program.js';
import type { Node, SourceFile } from 'typescript';
import type { Finding } from '../../shared/types.js';

const TYPESCRIPT_FILE = /\.[cm]?tsx?$/i;
const E2E_TEST_DIRECTORY = /(?:^|[/\\])e2e-test[/\\]/i;
const FOCUSABLE_RUNNERS = new Set(['describe', 'it', 'test', 'suite']);
const BENCHMARK_FILE = /\.bench\.[cm]?[jt]sx?$/i;
// Jasmine's focused forms, which are plain functions rather than `.only` members.
const JASMINE_FOCUSED = new Set(['fit', 'fdescribe']);
// The compiler accepts two or three contiguous slashes in a line comment, not a directive nested in commented-out code.
const LINE_SUPPRESSION_DIRECTIVE = /^\/\/\/?\s*@ts-(ignore|expect-error|nocheck)\b(.*)$/s;
// The last line of a block comment can put a `*` gutter before the directive.
const BLOCK_SUPPRESSION_DIRECTIVE = /^\s*[/*]*\s*@ts-(ignore|expect-error|nocheck)\b(.*)$/s;
const INVALID_TEST_CASE_REASON = /^\s*\/\/\s*invalid:\s*(.*)$/i;
const WORD_CHARACTER = /[\p{L}\p{N}]/u;
const WATCHED_DIRECTIVE = /@ts-(?:ignore|expect-error|nocheck)/;
const CANONICAL_INTEGER = /^(?:0|[1-9]\d*)$/;
// ECMAScript array indices end at 2**32 - 2, because an array's length must itself fit in 32 bits.
const MAX_ARRAY_INDEX = 2 ** 32 - 2;

// Vitest chain flags that a test's registration options still apply over.
const VITEST_CHAIN_MODIFIERS = new Set(['concurrent', 'sequential']);
// `test.concurrent.only(...)` and `test.describe.serial.only(...)` still focus the runner.
const RUNNER_MODIFIERS = new Set(['concurrent', 'sequential', 'serial', 'parallel', 'describe']);

// A runner imported under another name (`import { test as nodeTest } from 'node:test'`) is still a runner.
function runnerNamesOf(sourceFile: SourceFile): Set<string> {
  const runnerNames = new Set(FOCUSABLE_RUNNERS);
  for (const statement of sourceFile.statements) {
    if (!ts.isImportDeclaration(statement)) continue;
    const { importClause, moduleSpecifier } = statement;
    if (!importClause || importClause.isTypeOnly) continue;
    const importsNodeTest = ts.isStringLiteral(moduleSpecifier) && moduleSpecifier.text === 'node:test';
    if (importsNodeTest && importClause.name) {
      runnerNames.add(importClause.name.text);
    }
    const bindings = importClause.namedBindings;
    if (!bindings || !ts.isNamedImports(bindings)) continue;
    for (const specifier of bindings.elements) {
      if (specifier.isTypeOnly || !FOCUSABLE_RUNNERS.has((specifier.propertyName ?? specifier.name).text)) continue;
      runnerNames.add(specifier.name.text);
    }
  }
  return runnerNames;
}

function isTestExpressionWrapper(
  node: Node,
): node is
  ts.ParenthesizedExpression | ts.AsExpression | ts.TypeAssertion | ts.NonNullExpression | ts.SatisfiesExpression {
  return (
    ts.isParenthesizedExpression(node) ||
    ts.isAsExpression(node) ||
    ts.isTypeAssertionExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isSatisfiesExpression(node)
  );
}

function unwrapTestExpression(node: Node): Node;
function unwrapTestExpression(node: Node | undefined): Node | undefined;
function unwrapTestExpression(node: Node | undefined): Node | undefined {
  while (node && isTestExpressionWrapper(node)) {
    node = node.expression;
  }
  return node;
}

function outerTestExpression(node: Node): Node {
  while (node.parent && isTestExpressionWrapper(node.parent) && node.parent.expression === node) {
    node = node.parent;
  }
  return node;
}

function isMemberAccess(node: Node): node is ts.PropertyAccessExpression | ts.ElementAccessExpression {
  return ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node);
}

function refersToImport(identifier: ts.Identifier): boolean {
  const checker = originalProgram(identifier.getSourceFile()).getTypeChecker();
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  return declaration !== undefined && (ts.isImportClause(declaration) || ts.isImportSpecifier(declaration));
}

function isFocusableRunner(expression: Node, runnerNames: ReadonlySet<string>): boolean {
  const node = unwrapTestExpression(expression);
  if (ts.isIdentifier(node)) {
    // An imported alias is an ordinary name wherever a parameter or local shadows the import.
    return (
      (runnerNames.has(node.text) && (FOCUSABLE_RUNNERS.has(node.text) || refersToImport(node))) ||
      isExplicitFocusRunner(node)
    );
  }
  if (ts.isCallExpression(node)) {
    // `it.each(cases).only(...)`
    const callee = unwrapTestExpression(node.expression);
    return (
      isMemberAccess(callee) &&
      focusedMemberName(callee) === 'each' &&
      isFocusableRunner(callee.expression, runnerNames)
    );
  }
  return (
    isMemberAccess(node) &&
    (isExplicitFocusRunner(node) ||
      (RUNNER_MODIFIERS.has(focusedMemberName(node) ?? '') && isFocusableRunner(node.expression, runnerNames)))
  );
}

function isExplicitFocusRunner(
  node: ts.Identifier | ts.PropertyAccessExpression | ts.ElementAccessExpression,
): boolean {
  // Only a binding from vitest or mocha can be `bench` or `context`, so a file that never names either module is
  // settled without building a type checker.
  if (!ts.isIdentifier(node) && !['bench', 'context'].includes(focusedMemberName(node) ?? '')) return false;
  if (!/(["'`])(?:vitest|mocha)\1/.test(node.getSourceFile().text)) return false;
  const checker = originalProgram(node.getSourceFile()).getTypeChecker();
  if (ts.isIdentifier(node)) {
    const declaration = checker.getSymbolAtLocation(node)?.declarations?.[0];
    const imported = declaration && optionRunnerImport(declaration, checker);
    return (
      (imported?.moduleName === 'vitest' && imported.exportName === 'bench') ||
      (imported?.moduleName === 'mocha' && imported.exportName === 'context')
    );
  }
  const member = focusedMemberName(node);
  if (member === 'bench') return namespaceRunnerModule(node.expression, checker) === 'vitest';
  return member === 'context' && namespaceRunnerModule(node.expression, checker) === 'mocha';
}

function focusedMemberName(node: ts.PropertyAccessExpression | ts.ElementAccessExpression): string | undefined {
  if (ts.isPropertyAccessExpression(node)) return node.name.text;
  const key = unwrapTestExpression(node.argumentExpression);
  if (ts.isStringLiteralLike(key)) return key.text;
}

function isInvokedExpression(node: Node): boolean {
  const { parent } = node;
  if (ts.isCallExpression(parent)) return parent.expression === node;
  return ts.isTaggedTemplateExpression(parent) && parent.tag === node;
}

function referencedSymbol(identifier: ts.Identifier, checker: ts.TypeChecker): ts.Symbol | undefined {
  const { parent } = identifier;
  if (ts.isShorthandPropertyAssignment(parent)) return checker.getShorthandAssignmentValueSymbol(parent);
  if (ts.isExportSpecifier(parent)) return checker.getExportSpecifierLocalTargetSymbol(parent);
  return checker.getSymbolAtLocation(identifier);
}

// Collected once per file: searching the file again for every stored factory is quadratic.
const referencedDeclarations = new WeakMap<SourceFile, ReadonlySet<ts.Declaration>>();

function referencedDeclarationsOf(sourceFile: SourceFile): ReadonlySet<ts.Declaration> {
  const cached = referencedDeclarations.get(sourceFile);
  if (cached) return cached;
  const checker = originalProgram(sourceFile).getTypeChecker();
  const referenced = new Set<ts.Declaration>();
  walkNodes(sourceFile, (node) => {
    if (!ts.isIdentifier(node)) return;
    const declaration = referencedSymbol(node, checker)?.valueDeclaration;
    // The declaration's own name is not a use of it.
    if (declaration && ts.getNameOfDeclaration(declaration) !== node) referenced.add(declaration);
  });
  referencedDeclarations.set(sourceFile, referenced);
  return referenced;
}

// Only a factory that provably never runs stays quiet; any other use may call it and register focused tests.
function isDeadFactory(factory: Node): boolean {
  const { parent } = factory;
  if (ts.isExpressionStatement(parent) || ts.isVoidExpression(parent)) return true;
  if (!ts.isVariableDeclaration(parent) || !ts.isIdentifier(parent.name)) return false;
  if (!(parent.parent.flags & ts.NodeFlags.Const)) return false;
  if (ts.getCombinedModifierFlags(parent) & ts.ModifierFlags.Export) return false;
  return !referencedDeclarationsOf(parent.getSourceFile()).has(parent);
}

function isFocusedMember(node: Node, runnerNames: ReadonlySet<string>): boolean {
  if (!isMemberAccess(node)) return false;
  if (focusedMemberName(node) !== 'only' || !isFocusableRunner(node.expression, runnerNames)) return false;
  // `it.only(...)` and `describe.only.each(table)(...)` run focused; a bare `it.only` or `it.only.each` reference does not.
  const expression = outerTestExpression(node);
  const { parent } = expression;
  if (isMemberAccess(parent) && parent.expression === expression && focusedMemberName(parent) === 'each') {
    // `.each(table)` only builds a function; tests are registered when that function is called.
    const each = outerTestExpression(parent);
    if (!isInvokedExpression(each)) return false;
    const factory = outerTestExpression(each.parent);
    // A factory invoked on the spot shows its registration options; a stored or passed one does not.
    return !isDeadFactory(factory) && !(isInvokedExpression(factory) && isVitestTestUnfocused(node, factory.parent));
  }
  return isInvokedExpression(expression) && !isVitestTestUnfocused(node, expression.parent);
}

function isJasmineFocusedCall(node: Node): boolean {
  if (!ts.isCallExpression(node) || !ts.isIdentifier(node.expression)) return false;
  if (!JASMINE_FOCUSED.has(node.expression.text)) return false;
  // `fit` is also a common name outside test runners, so a title string must lead the arguments.
  const [title] = node.arguments;
  return title !== undefined && ts.isStringLiteralLike(title);
}

function isPrimitiveLiteral(node: Node): boolean {
  return (
    ts.isStringLiteralLike(node) ||
    ts.isNumericLiteral(node) ||
    ts.isBigIntLiteral(node) ||
    node.kind === ts.SyntaxKind.NullKeyword ||
    node.kind === ts.SyntaxKind.TrueKeyword ||
    node.kind === ts.SyntaxKind.FalseKeyword
  );
}

function readOnlyOption(properties: readonly ts.ObjectLiteralElementLike[]): boolean | undefined {
  // A later spread or computed property can overwrite an earlier literal value.
  for (const property of properties.toReversed()) {
    if (ts.isSpreadAssignment(property)) {
      const spread = unwrapTestExpression(property.expression);
      if (isPrimitiveLiteral(spread)) continue;
      if (!ts.isObjectLiteralExpression(spread)) return false;
      const value = readCopiedOnlyOption(spread.properties);
      if (value !== undefined) return value;
      continue;
    }
    const key = ts.isComputedPropertyName(property.name)
      ? unwrapTestExpression(property.name.expression)
      : property.name;
    if (ts.isComputedPropertyName(property.name) && !ts.isStringLiteralLike(key) && !ts.isNumericLiteral(key)) {
      return false;
    }
    if ((ts.isIdentifier(key) || ts.isStringLiteralLike(key)) && key.text === 'only') {
      return (
        ts.isPropertyAssignment(property) &&
        unwrapTestExpression(property.initializer).kind === ts.SyntaxKind.TrueKeyword
      );
    }
  }
}

function staticPropertyKey({ name }: ts.ObjectLiteralElementLike): string | undefined {
  if (!name) return;
  if (ts.isComputedPropertyName(name)) {
    const key = unwrapTestExpression(name.expression);
    return ts.isStringLiteralLike(key) || ts.isNumericLiteral(key) ? key.text : undefined;
  }
  if (ts.isIdentifier(name) || ts.isStringLiteral(name) || ts.isNumericLiteral(name)) return name.text;
}

function mayDefineKey(property: ts.ObjectLiteralElementLike, key: string): boolean {
  if (ts.isSpreadAssignment(property)) {
    const spread = unwrapTestExpression(property.expression);
    if (ts.isObjectLiteralExpression(spread)) return spread.properties.some((inner) => mayDefineKey(inner, key));
    return !isPrimitiveLiteral(spread);
  }
  const definedKey = staticPropertyKey(property);
  return definedKey === undefined || definedKey === key;
}

function isArrayIndex(key: string): boolean {
  return CANONICAL_INTEGER.test(key) && Number(key) <= MAX_ARRAY_INDEX;
}

// Array index keys are enumerated first and a redefined key keeps its first position, whatever the source order shows.
function mayBeEnumeratedEarly(accessor: ts.ObjectLiteralElementLike, earlier: ts.ObjectLiteralElementLike[]): boolean {
  const key = staticPropertyKey(accessor);
  return key === undefined || isArrayIndex(key) || earlier.some((property) => mayDefineKey(property, key));
}

// Copying runs getters in key order, so one can change an `only` that has not been copied yet.
function readOnlyOptionDuringCopy(
  properties: ts.NodeArray<ts.ObjectLiteralElementLike>,
  canChangeOnly: (property: ts.ObjectLiteralElementLike) => boolean,
): boolean | undefined {
  const value = readOnlyOption(properties);
  const firstIndex = properties.findIndex(canChangeOnly);
  if (!value || firstIndex < 0) return value;
  if (readOnlyOption(properties.slice(firstIndex)) !== undefined) return false;
  return !properties.some(
    (property, index) => canChangeOnly(property) && mayBeEnumeratedEarly(property, properties.slice(0, index)),
  );
}

function readCopiedOnlyOption(properties: ts.NodeArray<ts.ObjectLiteralElementLike>): boolean | undefined {
  return readOnlyOptionDuringCopy(properties, ts.isAccessor);
}

function canReachOwnObject(getter: ts.ObjectLiteralElementLike): boolean {
  if (!ts.isGetAccessorDeclaration(getter)) return false;
  let reachesObject = false;
  walkNodes(getter, (node) => {
    reachesObject ||= node.kind === ts.SyntaxKind.ThisKeyword || node.kind === ts.SyntaxKind.SuperKeyword;
  });
  return reachesObject;
}

// Inline options have no other reference, so their getters can only change `only` through `this` or `super`.
function readDirectOnlyOption(properties: ts.NodeArray<ts.ObjectLiteralElementLike>): boolean | undefined {
  return readOnlyOptionDuringCopy(properties, canReachOwnObject);
}

// Only a literal `only: false` that nothing later can overwrite counts.
function setsOnlyFalse(options: ts.ObjectLiteralExpression): boolean {
  for (const property of options.properties.toReversed()) {
    if (!property.name || !ts.isIdentifier(property.name)) return false;
    if (property.name.text !== 'only') continue;
    return ts.isPropertyAssignment(property) && property.initializer.kind === ts.SyntaxKind.FalseKeyword;
  }
  return false;
}

// Vitest merges a test's options over its chain flags, so `test.only(name, { only: false }, fn)` is not focused.
// Suites and node:test keep the `.only` modifier whatever the options say.
function isVitestTestUnfocused(
  member: ts.PropertyAccessExpression | ts.ElementAccessExpression,
  registration: Node,
): boolean {
  let receiver = unwrapTestExpression(member.expression);
  while (isMemberAccess(receiver) && VITEST_CHAIN_MODIFIERS.has(focusedMemberName(receiver) ?? '')) {
    receiver = unwrapTestExpression(receiver.expression);
  }
  if (!ts.isIdentifier(receiver) || !ts.isCallExpression(registration)) return false;
  const options = unwrapTestExpression(registration.arguments[1]);
  if (!options || !ts.isObjectLiteralExpression(options) || !setsOnlyFalse(options)) return false;
  const checker = originalProgram(member.getSourceFile()).getTypeChecker();
  const declaration = checker.getSymbolAtLocation(receiver)?.declarations?.[0];
  const imported = declaration && optionRunnerImport(declaration, checker);
  return imported?.moduleName === 'vitest' && (imported.exportName === 'test' || imported.exportName === 'it');
}

function requiredRunnerModuleCall(node: Node | undefined, checker: ts.TypeChecker): string | undefined {
  const initializer = unwrapTestExpression(node);
  if (!initializer || !ts.isCallExpression(initializer) || initializer.arguments.length !== 1) return undefined;
  const {
    expression,
    arguments: [module],
  } = initializer;
  if (
    ts.isIdentifier(expression) &&
    expression.text === 'require' &&
    !checker.getSymbolAtLocation(expression)?.declarations?.length &&
    ts.isStringLiteralLike(module)
  )
    return module.text;
}

function requiredRunnerModule(declaration: ts.VariableDeclaration, checker: ts.TypeChecker): string | undefined {
  if (!ts.isVariableDeclarationList(declaration.parent) || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  return requiredRunnerModuleCall(declaration.initializer, checker);
}

function writesTestContext(identifier: ts.Identifier): boolean {
  const reference = outerTestExpression(identifier);
  if (ts.isAssignmentTarget(reference)) return true;
  const { parent } = reference;
  if (!isMemberAccess(parent) || parent.expression !== reference) return false;
  // A computed key that cannot be read may name `test`.
  return (focusedMemberName(parent) ?? 'test') === 'test' && ts.isAssignmentTarget(outerTestExpression(parent));
}

const reassignedContexts = new WeakMap<ts.ParameterDeclaration, boolean>();

function contextIsReassigned(
  parameter: ts.ParameterDeclaration,
  callback: ts.ArrowFunction | ts.FunctionExpression,
  checker: ts.TypeChecker,
): boolean {
  const cached = reassignedContexts.get(parameter);
  if (cached !== undefined) return cached;
  let reassigned = false;
  walkNodes(callback, (node) => {
    if (reassigned || !ts.isIdentifier(node) || !writesTestContext(node)) return;
    const reference = ts.isShorthandPropertyAssignment(node.parent)
      ? checker.getShorthandAssignmentValueSymbol(node.parent)
      : checker.getSymbolAtLocation(node);
    reassigned = reference?.valueDeclaration === parameter;
  });
  reassignedContexts.set(parameter, reassigned);
  return reassigned;
}

function nodeContextRegistration(receiver: Node, checker: ts.TypeChecker): Node | undefined {
  const identifier = unwrapTestExpression(receiver);
  if (!ts.isIdentifier(identifier)) return;
  const parameter = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter)) return;
  const callback = parameter.parent;
  if ((!ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) || callback.parameters[0] !== parameter)
    return;
  const argument = outerTestExpression(callback);
  const parentCall = argument.parent;
  if (!ts.isCallExpression(parentCall) || parentCall.arguments.length > 3 || parentCall.arguments.at(-1) !== argument)
    return;
  // A write in the callback may run before this call, including through a closure or a loop.
  if (contextIsReassigned(parameter, callback, checker)) return;
  const parentRunner = unwrapTestExpression(parentCall.expression);
  return isMemberAccess(parentRunner) && focusedMemberName(parentRunner) === 'only'
    ? parentRunner.expression
    : parentRunner;
}

type OptionRunnerKind = 'node-test' | 'node-suite' | 'vitest';

function optionRunnerExport(moduleName: string, exportName: string): OptionRunnerKind | undefined {
  if (moduleName === 'node:test') {
    if (exportName === 'test' || exportName === 'it' || exportName === 'default') return 'node-test';
    if (exportName === 'describe' || exportName === 'suite') return 'node-suite';
  }
  if (moduleName === 'vitest' && FOCUSABLE_RUNNERS.has(exportName)) return 'vitest';
}

function namespaceRunnerModule(receiver: Node, checker: ts.TypeChecker): string | undefined {
  const identifier = unwrapTestExpression(receiver);
  if (!ts.isIdentifier(identifier)) return;
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!declaration) return;
  if (ts.isVariableDeclaration(declaration)) return requiredRunnerModule(declaration, checker);
  if (!ts.isNamespaceImport(declaration) || declaration.parent.isTypeOnly) return;
  const module = declaration.parent.parent.moduleSpecifier;
  if (ts.isStringLiteral(module)) return module.text;
}

function optionRunnerKind(expression: Node, checker: ts.TypeChecker): OptionRunnerKind | undefined {
  const callee = unwrapTestExpression(expression);
  if (isMemberAccess(callee)) {
    const member = focusedMemberName(callee);
    if (!member) return;
    if (member === 'concurrent' || member === 'sequential') {
      if (optionRunnerKind(callee.expression, checker) === 'vitest') return 'vitest';
      return;
    }
    const module = namespaceRunnerModule(callee.expression, checker);
    const namespaceRunner = module && optionRunnerExport(module, member);
    if (namespaceRunner) return namespaceRunner;
    if (member !== 'test') return;
    const runner = nodeContextRegistration(callee.expression, checker);
    if (runner && optionRunnerKind(runner, checker) === 'node-test') return 'node-test';
    return;
  }
  if (!ts.isIdentifier(callee)) return;
  const declaration = checker.getSymbolAtLocation(callee)?.declarations?.[0];
  if (!declaration) return;
  if (ts.isVariableDeclaration(declaration) && requiredRunnerModule(declaration, checker) === 'node:test')
    return 'node-test';
  const imported = optionRunnerImport(declaration, checker);
  if (imported) return optionRunnerExport(imported.moduleName, imported.exportName);
}

function optionRunnerImport(
  declaration: ts.Declaration,
  checker: ts.TypeChecker,
): { moduleName: string; exportName: string } | undefined {
  if (ts.isBindingElement(declaration) && ts.isVariableDeclaration(declaration.parent.parent)) {
    const moduleName = requiredRunnerModule(declaration.parent.parent, checker);
    if (!declaration.initializer && !declaration.dotDotDotToken && moduleName) {
      const name = declaration.propertyName ?? declaration.name;
      if (ts.isIdentifier(name) || ts.isStringLiteral(name)) return { moduleName, exportName: name.text };
    }
  } else if (ts.isImportSpecifier(declaration) || ts.isImportClause(declaration)) {
    const importClause = ts.isImportClause(declaration) ? declaration : declaration.parent.parent;
    if (importClause.isTypeOnly || (ts.isImportSpecifier(declaration) && declaration.isTypeOnly)) return;
    const module = importClause.parent.moduleSpecifier;
    if (!ts.isStringLiteral(module)) return;
    const exportName = ts.isImportSpecifier(declaration)
      ? (declaration.propertyName ?? declaration.name).text
      : 'default';
    return { moduleName: module.text, exportName };
  }
}

function nodeTestImportIdentity(binding: ts.Symbol, checker: ts.TypeChecker): 'node-test' | 'node-suite' | undefined {
  const declaration = binding.declarations?.[0];
  if (declaration && (ts.isVariableDeclaration(declaration) || ts.isNamespaceImport(declaration))) {
    const name = ts.getNameOfDeclaration(declaration);
    if (name && namespaceRunnerModule(name, checker) === 'node:test') return 'node-test';
  }
  const imported = declaration && optionRunnerImport(declaration, checker);
  if (imported?.moduleName !== 'node:test') return;
  const kind = optionRunnerExport(imported.moduleName, imported.exportName);
  if (kind === 'node-test' || kind === 'node-suite') return kind;
}

type VitestRunnerIdentity = 'vitest:test' | 'vitest:suite';

function vitestRegistrationIdentity(name: string | undefined): VitestRunnerIdentity | undefined {
  if (name === 'test' || name === 'it') return 'vitest:test';
  if (name === 'describe' || name === 'suite') return 'vitest:suite';
}

function vitestRunnerImportIdentity(
  binding: ts.Symbol,
  member: string | undefined,
  checker: ts.TypeChecker,
): VitestRunnerIdentity | 'vitest-module' | undefined {
  const declaration = binding.declarations?.[0];
  if (!declaration) return;
  const imported = optionRunnerImport(declaration, checker);
  if (imported?.moduleName === 'vitest') return vitestRegistrationIdentity(imported.exportName);
  const name = ts.getNameOfDeclaration(declaration);
  if (name && namespaceRunnerModule(name, checker) === 'vitest')
    return vitestRegistrationIdentity(member) ?? 'vitest-module';
}

function hasFocusedTestOptions(node: Node, sourceFile: SourceFile): boolean {
  if (!ts.isCallExpression(node)) return false;
  const first = unwrapTestExpression(node.arguments[0]);
  const second = unwrapTestExpression(node.arguments[1]);
  const options = first && ts.isObjectLiteralExpression(first) ? first : second;
  if (!options || !ts.isObjectLiteralExpression(options) || !readDirectOnlyOption(options.properties)) return false;
  const runnerKind = optionRunnerKind(node.expression, originalProgram(sourceFile).getTypeChecker());
  return runnerKind === 'vitest' ? options === second : runnerKind === 'node-test' || runnerKind === 'node-suite';
}

function isDirectFocusedTestModifier(node: Node): node is ts.PropertyAccessExpression {
  if (!ts.isPropertyAccessExpression(node) || node.questionDotToken || node.name.text !== 'only') return false;
  const call = node.parent;
  if (!ts.isCallExpression(call) || call.expression !== node) return false;
  const sourceFile = node.getSourceFile();
  return (
    isFocusedMember(node, runnerNamesOf(sourceFile)) &&
    optionRunnerKind(node.expression, originalProgram(sourceFile).getTypeChecker()) !== undefined &&
    !call.arguments.some(mayFocusAfterRemovingModifier)
  );
}

function mayFocusAfterRemovingModifier(argument: ts.Expression): boolean {
  const value = unwrapTestExpression(argument);
  if (isPrimitiveLiteral(value) || ts.isArrowFunction(value) || ts.isFunctionExpression(value)) return false;
  if (!ts.isObjectLiteralExpression(value)) return true;
  if (value.properties.some(ts.isAccessor)) return true;
  return !setsOnlyFalse(value) && value.properties.some((property) => mayDefineKey(property, 'only'));
}

function findingAt(
  sourceFile: SourceFile,
  file: string,
  position: number,
  { ruleId, message }: { ruleId: string; message: string },
): Finding {
  const { line, character } = sourceFile.getLineAndCharacterOfPosition(position);
  return { file, line: line + 1, column: character + 1, ruleId, message };
}

function isTestFile(sourceFile: SourceFile, file: string): boolean {
  return Boolean(testPathKindInProject(sourceFile.fileName, () => file));
}

function checkFocusedTests(sourceFile: SourceFile, file: string): Finding[] {
  if (!/\bonly\b|\bf(?:it|describe)\b/.test(sourceFile.text)) return [];
  const kind = testPathKindInProject(sourceFile.fileName, () => file);
  const isTest = kind === 'test-file' || kind === 'test-directory' || kind === 'e2e' || hasTestCaseFileName(file);
  if (!isTest && (kind || !BENCHMARK_FILE.test(file))) return [];
  const findings: Finding[] = [];
  const runnerNames = isTest ? runnerNamesOf(sourceFile) : new Set<string>();
  walkNodes(sourceFile, (node) => {
    if (
      !isFocusedMember(node, runnerNames) &&
      !(isTest && (isJasmineFocusedCall(node) || hasFocusedTestOptions(node, sourceFile)))
    ) {
      return;
    }
    findings.push(
      findingAt(sourceFile, file, node.getStart(sourceFile), {
        ruleId: 'focused-test-committed',
        message:
          'A focused test (`.only`, `only: true`, `fit` or `fdescribe`) can make the runner skip other tests, so CI can pass without running the whole suite. Remove the focus before committing.',
      }),
    );
  });
  return findings;
}

function suppressionReason(commentText: string): { directive: string; hasReason: boolean } | undefined {
  const lastNewline = commentText.lastIndexOf('\n');
  const directive = commentText.startsWith('//') ? LINE_SUPPRESSION_DIRECTIVE : BLOCK_SUPPRESSION_DIRECTIVE;
  const match = directive.exec(commentText.slice(lastNewline + 1));
  if (!match) return;
  // Text after the directive counts as a reason only when it holds a word, so `-` or `*/` alone do not.
  const afterDirective = match[2].replace(/\*\/\s*$/, '');
  // Earlier lines of a block comment may already explain the suppression.
  const precedingLines = commentText.slice(0, Math.max(lastNewline, 0));
  return { directive: match[1], hasReason: WORD_CHARACTER.test(afterDirective) || WORD_CHARACTER.test(precedingLines) };
}

function commentRangesOf(sourceFile: SourceFile): ts.CommentRange[] {
  const seenPositions = new Set<number>();
  const seenComments = new Set<number>();
  const ranges: ts.CommentRange[] = [];
  walkNodes(sourceFile, (node) => {
    if (seenPositions.has(node.pos)) return;
    seenPositions.add(node.pos);
    // A directive after code on the same line (`setup(); // @ts-ignore`) is a trailing comment of the previous token.
    const found = [
      ...(ts.getLeadingCommentRanges(sourceFile.text, node.pos) ?? []),
      ...(ts.getTrailingCommentRanges(sourceFile.text, node.pos) ?? []),
    ];
    for (const range of found) {
      if (seenComments.has(range.pos)) continue;
      seenComments.add(range.pos);
      ranges.push(range);
    }
  });
  return ranges;
}

function hasInvalidTestCaseReason(sourceFile: SourceFile, file: string, position: number): boolean {
  const { line } = sourceFile.getLineAndCharacterOfPosition(position);
  if (line === 0) return false;
  const starts = sourceFile.getLineStarts();
  const lineStart = starts[line];
  if (sourceFile.text.slice(lineStart, position).trim()) return false;
  const previousLine = sourceFile.text.slice(starts[line - 1], lineStart).trimEnd();
  const reason = INVALID_TEST_CASE_REASON.exec(previousLine)?.[1];
  return Boolean(reason && WORD_CHARACTER.test(reason) && isTestFile(sourceFile, file));
}

function checkSuppressionReasons(sourceFile: SourceFile, file: string): Finding[] {
  if (!WATCHED_DIRECTIVE.test(sourceFile.text)) return [];
  const findings: Finding[] = [];
  for (const range of commentRangesOf(sourceFile)) {
    const result = suppressionReason(sourceFile.text.slice(range.pos, range.end));
    if (!result || result.hasReason) continue;
    if (result.directive === 'expect-error' && hasInvalidTestCaseReason(sourceFile, file, range.pos)) continue;
    findings.push(
      findingAt(sourceFile, file, range.pos, {
        ruleId: 'ts-suppression-without-reason',
        message: `\`@ts-${result.directive}\` silences the compiler with no explanation, so a later reader cannot tell whether the error is still real. Add the reason after the directive, or fix the type error.`,
      }),
    );
  }
  return findings;
}

function unwrapParentheses(node: Node): Node {
  return ts.isParenthesizedExpression(node) ? unwrapParentheses(node.expression) : node;
}

function isTypeAssertion(node: Node): node is ts.AsExpression | ts.TypeAssertion {
  return ts.isAsExpression(node) || ts.isTypeAssertionExpression(node);
}

function isDoubleAssertion(node: Node): boolean {
  if (!isTypeAssertion(node)) return false;
  const inner = unwrapParentheses(node.expression);
  const innerType = isTypeAssertion(inner) ? inner.type.kind : undefined;
  return innerType === ts.SyntaxKind.UnknownKeyword || innerType === ts.SyntaxKind.AnyKeyword;
}

function checkDoubleTypeAssertions(sourceFile: SourceFile, file: string): Finding[] {
  // Tests cast through `unknown` to build partial mocks, which is the accepted way to do it there.
  if (!TYPESCRIPT_FILE.test(file) || E2E_TEST_DIRECTORY.test(file) || isTestFile(sourceFile, file)) return [];
  // A comment may sit between `as` and the type, so the cheap prefilter only looks for both words.
  if (!/\bas\b|<[^>]*>/.test(sourceFile.text) || !/\b(?:unknown|any)\b/.test(sourceFile.text)) return [];
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node) => {
    if (!isDoubleAssertion(node) || targetsEnclosingTypeParameter(node)) return;
    findings.push(
      findingAt(sourceFile, file, node.getStart(sourceFile), {
        ruleId: 'double-type-assertion',
        message:
          'Casting through `unknown` or `any` to a second type turns the type checker off for this value, so a wrong shape fails at runtime instead. Narrow the value with a type guard or validate it, or fix the declared type.',
      }),
    );
  });
  return findings;
}

function checkTypeSafetyHygiene(sourceFile: SourceFile, file: string): Finding[] {
  if (isExcludedSource(file, sourceFile)) return [];
  return [
    ...checkFocusedTests(sourceFile, file),
    ...checkSuppressionReasons(sourceFile, file),
    ...checkDoubleTypeAssertions(sourceFile, file),
    ...checkTypeEscapeHatches(sourceFile, file),
  ];
}

export {
  checkTypeSafetyHygiene,
  isDirectFocusedTestModifier,
  nodeTestImportIdentity,
  requiredRunnerModuleCall,
  vitestRunnerImportIdentity,
};
export type { VitestRunnerIdentity };
