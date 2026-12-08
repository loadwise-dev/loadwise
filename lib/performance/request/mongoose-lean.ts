import { ts } from '../engine/compiler.js';
import { outsideWrappers } from '../query-loops/query-results.js';
import { declaredInPackage, symbolDeclarations } from '../schema/ts-helpers.js';
import {
  constInitializer,
  staticMemberName,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { bindingUses, mayWriteLimit } from './http-options-writes.js';
import type {
  CallExpression,
  ElementAccessExpression,
  Expression,
  Node,
  PropertyAccessExpression,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

const MONGOOSE_PACKAGES = ['mongoose'];
const MONGOOSE_FIND_METHODS = new Set(['find', 'findOne', 'findById']);
const LEAN_OPTION = 'lean';
const MAX_OPTIONS_DEPTH = 8;
const MONGOOSE_QUERY_MODIFIERS = new Set([
  'select',
  'sort',
  'limit',
  'skip',
  'where',
  'populate',
  'session',
  'exec',
  'lean',
  'collation',
  'hint',
  'maxTimeMS',
  'read',
  'batchSize',
  'setOptions',
]);
const SAFE_ARRAY_METHODS = new Set([
  'map',
  'filter',
  'slice',
  'forEach',
  'find',
  'some',
  'every',
  'reduce',
  'reduceRight',
  'flatMap',
  'concat',
  'includes',
  'indexOf',
  'at',
  'join',
  'entries',
  'keys',
  'values',
]);
const SERIALIZATION_METHODS = new Set(['json', 'send', 'jsonp']);
const RESPONSE_RECEIVERS = /^(?:res|response|reply|ctx|c|NextResponse|Response)$/;

function hasMongooseImport(sourceFile: SourceFile): boolean {
  return sourceFile.statements.some(
    (stmt) =>
      ts.isImportDeclaration(stmt) &&
      ts.isStringLiteral(stmt.moduleSpecifier) &&
      stmt.moduleSpecifier.text === 'mongoose',
  );
}

function isModelRead(
  call: CallExpression,
  callee: PropertyAccessExpression,
  sourceFile: SourceFile,
  checker: CheckerAdapter,
  declarations?: readonly Node[],
): boolean {
  if (!MONGOOSE_FIND_METHODS.has(callee.name.text)) return false;
  if (declaredInPackage(callee, checker, MONGOOSE_PACKAGES)) return true;
  if ((declarations ?? symbolDeclarations(callee, checker)).length !== 0 || !hasMongooseImport(sourceFile))
    return false;
  const firstArg = call.arguments[0];
  if (firstArg && (ts.isArrowFunction(firstArg) || ts.isFunctionExpression(firstArg))) return false;
  return true;
}

function leanEnabled(expression: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = unwrapExpression(expression);
  if (depth < MAX_OPTIONS_DEPTH && ts.isIdentifier(value)) {
    const initializer = constInitializer(value, checker);
    return initializer !== undefined && leanEnabled(initializer, checker, depth + 1);
  }
  return value.kind === ts.SyntaxKind.TrueKeyword || ts.isObjectLiteralExpression(value);
}

// Undefined means no override. Unknown writes, spreads or values cannot establish lean mode.
function readLeanOption(expression: Expression | undefined, checker: CheckerAdapter, depth = 0): boolean | undefined {
  if (!expression) return;
  if (depth >= MAX_OPTIONS_DEPTH) return false;
  let options = unwrapExpression(expression);
  if (ts.isIdentifier(options)) {
    const literal = constInitializer(options, checker);
    if (
      !literal ||
      !ts.isObjectLiteralExpression(literal) ||
      mayWriteLimit(literal, options, [LEAN_OPTION], [LEAN_OPTION], checker)
    ) {
      return false;
    }
    options = literal;
  }
  if (!ts.isObjectLiteralExpression(options)) return false;
  for (const property of options.properties.toReversed()) {
    if (ts.isSpreadAssignment(property)) {
      const spreadLean = readLeanOption(property.expression, checker, depth + 1);
      if (spreadLean !== undefined) return spreadLean;
      continue;
    }
    const name = staticPropertyName(property.name);
    if (name === undefined && property.name && ts.isComputedPropertyName(property.name)) return false;
    if (name === LEAN_OPTION) return ts.isPropertyAssignment(property) && leanEnabled(property.initializer, checker);
  }
}

function unwrapQueryChain(
  call: CallExpression,
  checker: CheckerAdapter,
  modelRead = true,
): { outer: Node; hasLean: boolean } {
  let current: Node = call;
  // The second model argument is projection, even for an object with a field named "lean".
  let hasLean = modelRead && readLeanOption(call.arguments[2], checker) === true;
  while (current.parent) {
    if (!ts.isPropertyAccessExpression(current.parent) || current.parent.expression !== current) break;
    const nextCall = current.parent.parent;
    if (!nextCall || !ts.isCallExpression(nextCall) || nextCall.expression !== current.parent) break;
    const method = current.parent.name.text;
    if (method === LEAN_OPTION) hasLean = !nextCall.arguments[0] || leanEnabled(nextCall.arguments[0], checker);
    if (method === 'setOptions') hasLean = readLeanOption(nextCall.arguments[0], checker) ?? hasLean;
    if (!MONGOOSE_QUERY_MODIFIERS.has(method)) break;
    current = nextCall;
  }
  let outer: Node = current;
  while (outer.parent && (ts.isAwaitExpression(outer.parent) || ts.isParenthesizedExpression(outer.parent))) {
    outer = outer.parent;
  }
  return { outer, hasLean };
}

function initializedVariable(initializer: Node) {
  const parent = initializer.parent;
  return parent && ts.isVariableDeclaration(parent) && parent.initializer === initializer ? parent : undefined;
}

// A repository method is distinct from a model. Report a wrapper only when its implementation
// shows a hydrated model document that it immediately uses as a plain object.
function convertsReadDocument(outer: Node, checker: CheckerAdapter): boolean {
  const declaration = initializedVariable(outer);
  if (!declaration) return false;
  const converted = (value: Node): boolean => {
    const document = initializedVariable(value);
    if (!document) return false;
    const uses = bindingUses(document, checker);
    const isToObjectCall = (use: Node): boolean => {
      const reference = outsideWrappers(use);
      const member = reference.parent;
      return (
        (ts.isPropertyAccessExpression(member) || ts.isElementAccessExpression(member)) &&
        member.expression === reference &&
        staticMemberName(member) === 'toObject' &&
        ts.isCallExpression(member.parent) &&
        member.parent.expression === member
      );
    };
    // A null check before toObject() (`if (!doc) return null;`) leaves the document unused otherwise.
    const isNullCheck = (use: Node): boolean => {
      const reference = outsideWrappers(use);
      return isSafeTruthinessCheck(reference, reference.parent);
    };
    return uses.some(isToObjectCall) && uses.every((use) => isToObjectCall(use) || isNullCheck(use));
  };
  if (ts.isAwaitExpression(unwrapExpression(outer))) return converted(outer);
  return bindingUses(declaration, checker).some((use) => {
    const awaited = use.parent;
    return ts.isAwaitExpression(awaited) && awaited.expression === use && converted(awaited);
  });
}

function hasHydratingRepositoryRead(declarations: readonly Node[], checker: CheckerAdapter): boolean {
  const implementation = declarations.find((node) => ts.isMethodDeclaration(node) && node.body);
  if (!implementation || !ts.isMethodDeclaration(implementation) || !implementation.body) return false;
  const sourceFile = implementation.getSourceFile();
  function findRead(node: Node): true | undefined {
    if (ts.isFunctionLike(node)) return;
    if (ts.isCallExpression(node)) {
      const callee = unwrapExpression(node.expression);
      if (ts.isPropertyAccessExpression(callee) && isModelRead(node, callee, sourceFile, checker)) {
        const { outer, hasLean } = unwrapQueryChain(node, checker);
        if (!hasLean && convertsReadDocument(outer, checker)) return true;
      }
    }
    return ts.forEachChild(node, findRead);
  }
  return ts.forEachChild(implementation.body, findRead) === true;
}

function isJsonSerializationCall(node: Node, argNode: Node): boolean {
  if (!ts.isCallExpression(node) || !node.arguments.some((arg) => arg === argNode)) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  if (ts.isIdentifier(callee.expression) && callee.expression.text === 'JSON' && callee.name.text === 'stringify') {
    return true;
  }
  return (
    SERIALIZATION_METHODS.has(callee.name.text) &&
    ts.isIdentifier(callee.expression) &&
    RESPONSE_RECEIVERS.test(callee.expression.text)
  );
}

function isDirectReadReturnOrSerialize(outer: Node): boolean {
  const parent = outer.parent;
  if (!parent) return false;
  if (ts.isReturnStatement(parent) && parent.expression === outer) return true;
  if (ts.isArrowFunction(parent) && parent.body === outer) return true;
  if (ts.isExpression(outer) && isJsonSerializationCall(parent, outer)) return true;
  return false;
}

function hasSchemaVirtuals(sourceFile: SourceFile): boolean {
  let found = false;
  function visit(node: Node): void {
    if (found) return;
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === 'virtual'
    ) {
      found = true;
      return;
    }
    if (
      ts.isPropertyAssignment(node) &&
      staticPropertyName(node.name) === 'virtuals' &&
      unwrapExpression(node.initializer).kind === ts.SyntaxKind.TrueKeyword
    ) {
      found = true;
      return;
    }
    ts.forEachChild(node, visit);
  }
  visit(sourceFile);
  return found;
}

// Queues the project declarations that identifiers under `node` name, skipping files already checked.
function queueReferencedDeclarations(
  node: Node,
  checker: CheckerAdapter,
  checkedFiles: ReadonlySet<SourceFile>,
  queue: Node[],
): void {
  if (ts.isIdentifier(node)) {
    for (const target of symbolDeclarations(node, checker)) {
      const targetFile = target.getSourceFile();
      if (!targetFile.isDeclarationFile && !checkedFiles.has(targetFile)) {
        queue.push(target);
      }
    }
    return;
  }
  ts.forEachChild(node, (child) => queueReferencedDeclarations(child, checker, checkedFiles, queue));
}

function modelUsesVirtuals(callee: PropertyAccessExpression, sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  if (hasSchemaVirtuals(sourceFile)) return true;
  const checkedFiles = new Set<SourceFile>([sourceFile]);
  const declarations = symbolDeclarations(callee.expression, checker);
  const queue = [...declarations];
  while (queue.length > 0) {
    const declaration = queue.pop();
    if (!declaration) continue;
    const file = declaration.getSourceFile();
    if (file.isDeclarationFile) continue;
    if (!checkedFiles.has(file)) {
      checkedFiles.add(file);
      if (hasSchemaVirtuals(file)) return true;
    }
    if (ts.isVariableDeclaration(declaration) && declaration.initializer) {
      queueReferencedDeclarations(declaration.initializer, checker, checkedFiles, queue);
    }
  }
  return false;
}

function isSafeTruthinessCheck(result: Node, parent: Node | undefined): boolean {
  if (!parent) return false;
  if (ts.isIfStatement(parent) && parent.expression === result) return true;
  if (ts.isConditionalExpression(parent) && parent.condition === result) return true;
  if (ts.isPrefixUnaryExpression(parent) && parent.operator === ts.SyntaxKind.ExclamationToken) return true;
  if (ts.isBinaryExpression(parent)) {
    const op = parent.operatorToken.kind;
    if (op === ts.SyntaxKind.AmpersandAmpersandToken && parent.left === result) return true;
    if (
      op === ts.SyntaxKind.EqualsEqualsToken ||
      op === ts.SyntaxKind.ExclamationEqualsToken ||
      op === ts.SyntaxKind.EqualsEqualsEqualsToken ||
      op === ts.SyntaxKind.ExclamationEqualsEqualsToken
    ) {
      const other = parent.left === result ? parent.right : parent.left;
      const unwrapped = ts.skipOuterExpressions(other);
      return (
        unwrapped.kind === ts.SyntaxKind.NullKeyword || (ts.isIdentifier(unwrapped) && unwrapped.text === 'undefined')
      );
    }
  }
  return false;
}

function callbackUsesSafeElementReads(callback: Expression, checker: CheckerAdapter): boolean {
  const fn = ts.skipOuterExpressions(callback);
  if (!ts.isArrowFunction(fn) && !ts.isFunctionExpression(fn)) return false;
  const firstParam = fn.parameters[0];
  if (!firstParam || !ts.isIdentifier(firstParam.name)) return false;
  for (const use of bindingUses(firstParam, checker)) {
    const result = outsideWrappers(use);
    const parent = result.parent;
    if (ts.isAssignmentTarget(result)) return false;
    if (
      (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) &&
      parent.expression === result
    ) {
      const member = outsideWrappers(parent);
      const consumer = member.parent;
      if (
        ts.isAssignmentTarget(member) ||
        ts.isDeleteExpression(consumer) ||
        (ts.isCallExpression(consumer) && consumer.expression === member)
      ) {
        return false;
      }
      continue;
    }
    if (!isSafeTruthinessCheck(result, parent)) return false;
  }
  return true;
}

function isUnsafeArrayCallResult(call: CallExpression): boolean {
  const callResult = outsideWrappers(call);
  const callParent = callResult.parent;
  const isMemberChain =
    (ts.isPropertyAccessExpression(callParent) || ts.isElementAccessExpression(callParent)) &&
    callParent.expression === callResult;
  if (!isMemberChain) {
    return (
      ts.isVariableDeclaration(callParent) ||
      ts.isAssignmentTarget(callResult) ||
      (ts.isCallExpression(callParent) && !isJsonSerializationCall(callParent, callResult))
    );
  }
  const nextMember = outsideWrappers(callParent);
  const nextConsumer = nextMember.parent;
  return (
    ts.isAssignmentTarget(nextMember) ||
    ts.isDeleteExpression(nextConsumer) ||
    (ts.isCallExpression(nextConsumer) && nextConsumer.expression === nextMember)
  );
}

function isMemberAccessOn(
  node: Node,
  expression: Expression,
): node is PropertyAccessExpression | ElementAccessExpression {
  return (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) && node.expression === expression;
}

function isSafeMemberUse(
  memberAccess: PropertyAccessExpression | ElementAccessExpression,
  isArrayRead: boolean,
  checker: CheckerAdapter,
): boolean {
  const member = outsideWrappers(memberAccess);
  const consumer = member.parent;
  const method = staticMemberName(memberAccess);
  if (ts.isAssignmentTarget(member) || ts.isDeleteExpression(consumer)) return false;
  if (isArrayRead && ts.isElementAccessExpression(memberAccess) && isMemberAccessOn(consumer, member)) {
    // An indexed element is a Document, so follow its member uses (e.g. users[0]?.validate()).
    return isSafeMemberUse(consumer, false, checker);
  }
  if (!ts.isCallExpression(consumer) || consumer.expression !== member) return true;
  if (!isArrayRead || method === undefined || !SAFE_ARRAY_METHODS.has(method)) return false;
  const [callback] = consumer.arguments;
  if (callback && !callbackUsesSafeElementReads(callback, checker)) return false;
  return !isUnsafeArrayCallResult(consumer);
}

function isVariableReturnedOrSerialized(
  declaration: VariableDeclaration,
  checker: CheckerAdapter,
  isArrayRead: boolean,
): boolean {
  let returnedOrSerialized = false;
  for (const use of bindingUses(declaration, checker)) {
    const result = outsideWrappers(use);
    const parent = result.parent;
    if (ts.isAssignmentTarget(result)) return false;
    if (
      (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) &&
      parent.expression === result
    ) {
      if (!isSafeMemberUse(parent, isArrayRead, checker)) return false;
      continue;
    }
    if ((ts.isReturnStatement(parent) && parent.expression === result) || isJsonSerializationCall(parent, result)) {
      returnedOrSerialized = true;
      continue;
    }
    if (!isSafeTruthinessCheck(result, parent)) return false;
  }
  return returnedOrSerialized;
}

function checkMongooseMissingLean(call: CallExpression, sourceFile: SourceFile, context: PerformanceRuleContext): void {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  if (!MONGOOSE_FIND_METHODS.has(callee.name.text)) return;
  const { checker } = context;
  const declarations = symbolDeclarations(callee, checker);
  const modelRead = isModelRead(call, callee, sourceFile, checker, declarations);
  if (!modelRead && (!hasMongooseImport(sourceFile) || !hasHydratingRepositoryRead(declarations, checker))) return;
  if (modelUsesVirtuals(callee, sourceFile, checker)) return;
  const { outer, hasLean } = unwrapQueryChain(call, checker, modelRead);
  if (hasLean) return;
  const isArrayRead = callee.name.text === 'find';
  const declaration = initializedVariable(outer);
  if (
    isDirectReadReturnOrSerialize(outer) ||
    (declaration && isVariableReturnedOrSerialized(declaration, checker, isArrayRead))
  ) {
    context.report(
      call,
      'mongoose-missing-lean',
      'Mongoose read query is returned or serialized without .lean(), paying full Document hydration overhead.',
    );
  }
}

export {
  checkMongooseMissingLean,
  initializedVariable,
  isJsonSerializationCall,
  isSafeMemberUse,
  isSafeTruthinessCheck,
  isDirectReadReturnOrSerialize,
  isVariableReturnedOrSerialized,
  queueReferencedDeclarations,
};
