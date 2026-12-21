import { syntaxKindSet } from '../../shared/analysis/compiler.js';
// Auto-fix builder for sequential-http-in-loop. The payment idempotency key has no builder: the key
// must be a stable id of the order or attempt, which no rewrite can invent without defeating the
// purpose of the key.
import { requireReview, hasCommentBetween, ts, indentationAt, freshName, mentionsIdentifier } from './helpers.js';
import { endOfLineComments, newImportInsertion } from '../../shared/fix/import-text-edits.js';
import type {
  CallExpression,
  Expression,
  ForOfStatement,
  ImportDeclaration,
  ImportSpecifier,
  Node,
  SourceFile,
  Statement,
  VariableDeclaration,
  VariableStatement,
} from 'typescript';
import type { FixResult, SiteFixInput, TextEdit } from '../../shared/types.js';

function isLoop(node: Node): boolean {
  return ts.isForOfStatement(node) || ts.isForStatement(node) || ts.isWhileStatement(node) || ts.isDoStatement(node);
}

function nearestLoop(node: Node): Node | undefined {
  for (let current = node.parent; current && !ts.isFunctionLike(current); current = current.parent) {
    if (isLoop(current)) return current;
  }
}

// Control flow that `Promise.all` cannot carry out of the per-item callback.
function escapesIteration(node: Node): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isReturnStatement(node) || ts.isBreakStatement(node) || ts.isContinueStatement(node)) return true;
  if (ts.isYieldExpression(node)) return true;
  return !!ts.forEachChild(node, (child) => escapesIteration(child) || undefined);
}

function isPlainConstItem(loop: ForOfStatement): boolean {
  if (!ts.isVariableDeclarationList(loop.initializer)) return false;
  const [declaration] = loop.initializer.declarations;
  return Boolean(loop.initializer.flags & ts.NodeFlags.Const) && ts.isIdentifier(declaration.name);
}

// Keep parallel requests in small batches even when callers supply a long iterable.
const requestBatchSize = 8;
// `Array.from` keeps the rewrite valid for any iterable the loop could walk, not only arrays.
function sequentialHttpFix({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  const loop = nearestLoop(node);
  if (!loop || !ts.isForOfStatement(loop) || loop.awaitModifier || !isPlainConstItem(loop)) return;
  if (!ts.isBlock(loop.statement) || escapesIteration(loop.statement)) return;
  if (hasCommentBetween(sourceFile.text, loop.getStart(sourceFile), loop.end)) return;
  if (!ts.isVariableDeclarationList(loop.initializer)) return;
  const itemName = loop.initializer.declarations[0].name.getText(sourceFile);
  const collection = loop.expression.getText(sourceFile);
  const body = loop.statement.getText(sourceFile);
  const items = freshName(sourceFile, 'requestItems');
  const offset = freshName(sourceFile, 'requestOffset');
  if (!items || !offset) return;
  const indent = indentationAt(sourceFile.text, loop.getStart(sourceFile));
  const newline = sourceFile.text.includes('\r\n') ? '\r\n' : '\n';
  return {
    edits: [
      {
        start: loop.getStart(sourceFile),
        end: loop.end,
        text: [
          '{',
          `  const ${items} = Array.from(${collection});`,
          `  for (let ${offset} = 0; ${offset} < ${items}.length; ${offset} += ${requestBatchSize}) {`,
          `    await Promise.all(${items}.slice(${offset}, ${offset} + ${requestBatchSize}).map(async (${itemName}) => ${body}));`,
          '  }',
          '}',
        ].join(newline + indent),
      },
    ],
    note: `Runs up to ${requestBatchSize} requests concurrently. Verify the service rate limits and the cost of materializing the iterable.`,
  };
}

const COMPRESSION_MODULES = new Set(['compression', 'shrink-ray-current', '@fastify/compress']);

function moduleSpecifier(node: CallExpression): string | undefined {
  if (!ts.isIdentifier(node.expression) || node.expression.text !== 'require' || node.arguments.length !== 1) return;
  const [argument] = node.arguments;
  return ts.isStringLiteralLike(argument) ? argument.text : undefined;
}

function isDefaultImport(item: ImportSpecifier): boolean {
  return item.propertyName?.text === 'default' || (!item.propertyName && item.name.text === 'default');
}

// Adds the value bindings an import of a compression module creates and returns the callable one, if any.
function collectImportBindings(statement: ImportDeclaration, bindings: Set<string>): string | undefined {
  if (!ts.isStringLiteralLike(statement.moduleSpecifier)) return;
  if (!COMPRESSION_MODULES.has(statement.moduleSpecifier.text)) return;
  const clause = statement.importClause;
  if (!clause || clause.isTypeOnly) return;
  const isCompression = statement.moduleSpecifier.text === 'compression';
  let callable: string | undefined;
  if (clause.name) {
    bindings.add(clause.name.text);
    if (isCompression) callable = clause.name.text;
  }
  if (clause.namedBindings && ts.isNamespaceImport(clause.namedBindings)) {
    bindings.add(clause.namedBindings.name.text);
    return callable;
  }
  if (!clause.namedBindings || !ts.isNamedImports(clause.namedBindings)) return callable;
  for (const item of clause.namedBindings.elements) {
    if (item.isTypeOnly) continue;
    bindings.add(item.name.text);
    if (isCompression && isDefaultImport(item)) callable ??= item.name.text;
  }
  return callable;
}

// Adds the bindings a require of a compression module creates and returns the callable one, if any.
function collectRequireBindings(
  statement: VariableStatement,
  appStart: number,
  bindings: Set<string>,
): string | undefined {
  let callable: string | undefined;
  for (const declaration of statement.declarationList.declarations) {
    const init = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
    const required = init && ts.isCallExpression(init) ? moduleSpecifier(init) : undefined;
    if (!required || !COMPRESSION_MODULES.has(required) || !ts.isIdentifier(declaration.name)) continue;
    bindings.add(declaration.name.text);
    // A const/let require is not hoisted, so it is reusable only when declared before the app is created.
    if (required === 'compression' && statement.end <= appStart) callable ??= declaration.name.text;
  }
  return callable;
}

function collectCompressionBindings(
  sourceFile: SourceFile,
  appStart: number,
): {
  bindings: Set<string>;
  callableDefault?: string;
} {
  const bindings = new Set<string>();
  let callableDefault: string | undefined;
  for (const statement of sourceFile.statements) {
    // Collect before `??=` so a later statement is never skipped once a callable default is found.
    let callable: string | undefined;
    if (ts.isImportDeclaration(statement)) callable = collectImportBindings(statement, bindings);
    else if (ts.isVariableStatement(statement)) callable = collectRequireBindings(statement, appStart, bindings);
    callableDefault ??= callable;
  }
  return { bindings, callableDefault };
}

function hasConfiguredCompression(sourceFile: SourceFile, bindings: ReadonlySet<string>): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (ts.isCallExpression(node)) {
      const callee = ts.skipOuterExpressions(node.expression);
      const required = moduleSpecifier(node);
      if (required && COMPRESSION_MODULES.has(required) && !ts.isVariableDeclaration(node.parent)) {
        found = true;
        return;
      }
      if (ts.isIdentifier(callee) && bindings.has(callee.text)) {
        found = true;
        return;
      }
      if (
        ts.isPropertyAccessExpression(callee) &&
        callee.name.text === 'use' &&
        node.arguments.some((argument) => {
          const inner = ts.skipOuterExpressions(argument);
          return ts.isIdentifier(inner) && bindings.has(inner.text);
        })
      ) {
        found = true;
        return;
      }
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  return found;
}

function addExpressImportNames(statement: ImportDeclaration, names: Set<string>): void {
  if (!ts.isStringLiteralLike(statement.moduleSpecifier) || statement.moduleSpecifier.text !== 'express') return;
  const clause = statement.importClause;
  if (clause?.name) names.add(clause.name.text);
  if (clause?.namedBindings && ts.isNamespaceImport(clause.namedBindings)) names.add(clause.namedBindings.name.text);
}

// Adds the names bound to a require of express and reports whether a variable named express is declared.
function addExpressRequireNames(statement: VariableStatement, names: Set<string>): boolean {
  let declaredLocally = false;
  for (const declaration of statement.declarationList.declarations) {
    if (!ts.isIdentifier(declaration.name)) continue;
    if (declaration.name.text === 'express') declaredLocally = true;
    const init = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
    if (init && ts.isCallExpression(init) && moduleSpecifier(init) === 'express') names.add(declaration.name.text);
  }
  return declaredLocally;
}

function expressFactoryNames(sourceFile: SourceFile): Set<string> {
  const names = new Set<string>();
  let declaredLocally = false;
  for (const statement of sourceFile.statements) {
    if (ts.isImportDeclaration(statement)) addExpressImportNames(statement, names);
    else if (ts.isVariableStatement(statement)) declaredLocally ||= addExpressRequireNames(statement, names);
    else if (ts.isFunctionDeclaration(statement) && statement.name?.text === 'express') declaredLocally = true;
  }
  if (!names.size && !declaredLocally) names.add('express');
  return names;
}

function isExpressFactoryCall(expression: Expression, factories: ReadonlySet<string>): boolean {
  const call = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(call)) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return factories.has(callee.text);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'default' &&
    ts.isIdentifier(callee.expression) &&
    factories.has(callee.expression.text)
  );
}

const assignmentOperators = syntaxKindSet(() => [
  ts.SyntaxKind.EqualsToken,
  ts.SyntaxKind.PlusEqualsToken,
  ts.SyntaxKind.MinusEqualsToken,
  ts.SyntaxKind.AsteriskEqualsToken,
  ts.SyntaxKind.SlashEqualsToken,
  ts.SyntaxKind.AmpersandAmpersandEqualsToken,
  ts.SyntaxKind.BarBarEqualsToken,
  ts.SyntaxKind.QuestionQuestionEqualsToken,
]);

function isNameDeclaration(node: Node, name: string): boolean {
  if (ts.isVariableDeclaration(node) || ts.isParameter(node) || ts.isFunctionDeclaration(node)) {
    return node.name !== undefined && ts.isIdentifier(node.name) && node.name.text === name;
  }
  if (ts.isBindingElement(node)) return ts.isIdentifier(node.name) && node.name.text === name;
  return false;
}

function containsIdentifierNamed(node: Node, name: string): boolean {
  if (ts.isIdentifier(node)) return node.text === name;
  return ts.forEachChild(node, (child) => containsIdentifierNamed(child, name) || undefined) ?? false;
}

// A destructuring target such as `[app] = [...]` or `({ app } = ...)` rebinds the name too.
function destructuresName(target: Node, name: string): boolean {
  if (!ts.isArrayLiteralExpression(target) && !ts.isObjectLiteralExpression(target)) return false;
  return containsIdentifierNamed(target, name);
}

function findUnambiguousAppCreation(
  sourceFile: SourceFile,
  listenCall: CallExpression,
  appName: string,
): { statement: Statement; statements: readonly Statement[]; index: number } | undefined {
  const declarations: VariableDeclaration[] = [];
  let hasOtherDeclaration = false;
  let hasReassignment = false;
  (function visit(node: Node): void {
    if (hasOtherDeclaration || hasReassignment) return;
    if (isNameDeclaration(node, appName)) {
      if (ts.isVariableDeclaration(node)) declarations.push(node);
      else hasOtherDeclaration = true;
    }
    if (
      ts.isBinaryExpression(node) &&
      assignmentOperators.has(node.operatorToken.kind) &&
      ((ts.isIdentifier(ts.skipOuterExpressions(node.left)) &&
        ts.skipOuterExpressions(node.left).getText(sourceFile) === appName) ||
        destructuresName(ts.skipOuterExpressions(node.left), appName))
    ) {
      hasReassignment = true;
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  if (hasOtherDeclaration || hasReassignment || declarations.length !== 1) return;
  const [declaration] = declarations;
  if (!declaration.initializer || !isExpressFactoryCall(declaration.initializer, expressFactoryNames(sourceFile)))
    return;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list)) return;
  const statement = list.parent;
  if (!ts.isVariableStatement(statement)) return;
  const container = statement.parent;
  if (!ts.isSourceFile(container) && !ts.isBlock(container)) return;
  // Creation must sit in an ancestor block of `listen()` and strictly precede it.
  if (statement.pos > listenCall.pos || statement.end > listenCall.getStart(sourceFile)) return;
  let inContainer = false;
  for (let current: Node | undefined = listenCall; current; current = current.parent) {
    if (current === container) {
      inContainer = true;
      break;
    }
  }
  if (!inContainer) return;
  const index = container.statements.indexOf(statement);
  if (index < 0) return;
  for (let i = 0; i < index; i++) {
    if (mentionsIdentifier(container.statements[i], appName)) return;
  }
  const declarationIndex = list.declarations.indexOf(declaration);
  for (let i = declarationIndex + 1; i < list.declarations.length; i++) {
    if (mentionsIdentifier(list.declarations[i], appName)) return;
  }
  return { statement, statements: container.statements, index };
}

function importEdit(
  sourceFile: SourceFile,
  text: string,
  bindingName: string,
  eol: string,
  appStatement: Statement,
): TextEdit {
  const imports = sourceFile.statements.filter(ts.isImportDeclaration);
  const importLine = `import ${bindingName} from 'compression';`;
  if (imports.length) return newImportInsertion(text, sourceFile, imports, [importLine]);
  const appStart = appStatement.getStart(sourceFile);
  const allRequires = sourceFile.statements.filter(
    (statement) =>
      ts.isVariableStatement(statement) &&
      statement.declarationList.declarations.some((declaration) => {
        const init = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
        return init && ts.isCallExpression(init) && moduleSpecifier(init) !== undefined;
      }),
  );
  // The declaration must precede the middleware, which is inserted right after the app creation.
  const requires = allRequires.filter((statement) => statement.end <= appStart);
  if (
    !requires.length &&
    (allRequires.length || /\.c[jt]s$/i.test(sourceFile.fileName) || /\brequire\s*\(/.test(text))
  ) {
    const indent = indentationAt(text, appStart);
    return { start: appStart, end: appStart, text: `const ${bindingName} = require('compression');${eol}${indent}` };
  }
  if (requires.length) {
    const lastRequire = requires[requires.length - 1];
    const indent = indentationAt(text, lastRequire.getStart(sourceFile));
    const end = endOfLineComments(text, lastRequire.end);
    return {
      start: end,
      end,
      text: `${eol}${indent}const ${bindingName} = require('compression');`,
    };
  }
  return newImportInsertion(text, sourceFile, imports, [importLine]);
}

function expressMissingCompressionFix({ node, sourceFile, text }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile || text === undefined) return;
  const listenCall = ts.findAncestor(
    node,
    (candidate) =>
      ts.isCallExpression(candidate) &&
      ts.isPropertyAccessExpression(candidate.expression) &&
      candidate.expression.name.text === 'listen',
  );
  if (!listenCall || !ts.isCallExpression(listenCall) || !ts.isPropertyAccessExpression(listenCall.expression)) return;
  const receiver = ts.skipOuterExpressions(listenCall.expression.expression);
  if (!ts.isIdentifier(receiver)) return;
  const appName = receiver.text;
  const creation = findUnambiguousAppCreation(sourceFile, listenCall, appName);
  if (!creation) return;
  const compressionState = collectCompressionBindings(sourceFile, creation.statement.getStart(sourceFile));
  // A later CommonJS binding cannot be moved before app creation or safely redeclared.
  if (compressionState.bindings.size && !compressionState.callableDefault) return;
  if (hasConfiguredCompression(sourceFile, compressionState.bindings)) return;
  const compressionName = compressionState.callableDefault ?? freshName(sourceFile, 'compression');
  if (!compressionName) return;
  const eol = text.includes('\r\n') ? '\r\n' : '\n';
  const { statement, statements, index } = creation;
  const indent = indentationAt(text, statement.getStart(sourceFile));
  const lineBreak = text.indexOf('\n', statement.end);
  const nextStart = statements[index + 1]?.getStart(sourceFile);
  const insertOnNextLine = lineBreak !== -1 && (nextStart === undefined || lineBreak < nextStart);
  const separator = text[statement.end - 1] === ';' ? ' ' : '; ';
  const edits: TextEdit[] = [
    insertOnNextLine
      ? { start: lineBreak + 1, end: lineBreak + 1, text: `${indent}${appName}.use(${compressionName}());${eol}` }
      : { start: statement.end, end: statement.end, text: `${separator}${appName}.use(${compressionName}());` },
  ];
  if (!compressionState.callableDefault) {
    edits.push(importEdit(sourceFile, text, compressionName, eol, statement));
  }
  return {
    edits,
    note: 'Adds `compression()` middleware after Express app creation; verify `compression` is installed and not already handled by a reverse proxy.',
  };
}

export default {
  'sequential-http-in-loop': requireReview(
    'Confirm the requests are independent, their results are not collected in loop order, and the API tolerates concurrent calls.',
    sequentialHttpFix,
  ),
  'express-missing-compression': requireReview(
    'Ensure `compression` is installed (`npm i compression`) and not duplicated behind a compressing reverse proxy.',
    expressMissingCompressionFix,
  ),
};
