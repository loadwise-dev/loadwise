import { intersects, subset, validRange } from 'semver';
import { ts } from '../../shared/analysis/compiler.js';
import { outerExpression } from '../collections/repeated.js';
import { privateNodeEntry } from '../../shared/analysis/execution-context.js';
import { isObjectAssign, unchangedConstant, writtenBindings } from '../collections/collection-bindings.js';
import { identifiersByName, symbolOf } from '../../shared/analysis/ast-const-references.js';
import { readBoundedSource } from '../../shared/system/component-source.js';
import { isProjectFunction } from './service-call-resolution.js';
import { isMongoConnect, sourceMongoCollectionDb } from './service-loop-mongo.js';
import { isMemoised } from './query-loops.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Node,
  ParameterDeclaration,
  PropertyAccessExpression,
  Statement,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

const maximumForwardingDepth = 4;
const maximumForwardedParameters = 24;
const maximumVisitedNodes = 4000;
const entryOrigins = new WeakMap<ProgramAdapter, Map<string, ReadonlySet<ParameterDeclaration>>>();

function hasLegacyMongoDriver(version: unknown): boolean {
  if (typeof version !== 'string') return false;
  // MongoDB's Node driver 3.0 changed MongoClient.connect from a Db result to a client.
  const range = validRange(version);
  return range !== null && subset(range, '2.x') && intersects(range, '2.x');
}

function stableParameter(node: Node, checker: CheckerAdapter): ParameterDeclaration | undefined {
  if (!ts.isIdentifier(node)) return;
  const symbol = checker.getSymbolAtLocation(node);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration) || declaration.dotDotDotToken) return;
  const writes = writtenBindings(declaration.parent, checker);
  if (writes.reassigned.has(symbol) || writes.mutated.has(symbol)) return;
  if (writes.passed.has(symbol)) {
    const references = identifiersByName(declaration.parent).get(node.text) ?? [];
    if (
      references.some((reference) => {
        const value = outerExpression(reference);
        const call = value.parent;
        return (
          ts.isCallExpression(call) &&
          call.arguments[0] === value &&
          symbolOf(reference, checker) === symbol &&
          isObjectAssign(call, checker)
        );
      })
    )
      return;
  }
  return declaration;
}

function isGenerator(fn: FunctionWithBody): boolean {
  return 'asteriskToken' in fn && !!fn.asteriskToken;
}

function stableMongoClient(connect: CallExpression, checker: CheckerAdapter): boolean {
  const member = connect.expression;
  if (!ts.isPropertyAccessExpression(member) || ts.isOptionalChain(connect)) return false;
  const receiver = ts.skipOuterExpressions(member.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const symbol = symbolOf(receiver, checker);
  const declaration = symbol?.declarations?.[0];
  if (!symbol || !declaration) return false;
  const source = receiver.getSourceFile();
  const references = identifiersByName(source).get(receiver.text) ?? [];
  return references.every((reference) => {
    if (reference.parent === declaration || symbolOf(reference, checker) !== symbol) return true;
    const value = outerExpression(reference);
    const access = value.parent;
    return (
      ts.isPropertyAccessExpression(access) &&
      access.expression === value &&
      access.name.text === 'connect' &&
      ts.isCallExpression(access.parent) &&
      access.parent.expression === access
    );
  });
}

function readEntrySource(entry: string, program: ProgramAdapter) {
  try {
    const text = readBoundedSource(entry, 'MongoDB package entry');
    const source = program.getSourceFile?.(entry);
    if (source?.text === text || (text.startsWith('\uFEFF') && source?.text === text.slice(1))) return source;
  } catch {
    // An unreadable, changing or oversized entry cannot provide connection evidence.
  }
}

function entryDatabaseParameters(entry: string, program: ProgramAdapter): ReadonlySet<ParameterDeclaration> {
  let byEntry = entryOrigins.get(program);
  if (!byEntry) entryOrigins.set(program, (byEntry = new Map()));
  const cached = byEntry.get(entry);
  if (cached) return cached;
  const parameters = new Set<ParameterDeclaration>();
  byEntry.set(entry, parameters);
  const source = readEntrySource(entry, program);
  if (!source) return parameters;
  const checker = program.getTypeChecker();
  let remaining = maximumVisitedNodes;

  function follow(scope: FunctionWithBody, slot: number, depth: number): void {
    if (isGenerator(scope)) return;
    const parameter = scope.parameters[slot];
    if (!parameter || stableParameter(parameter.name, checker) !== parameter || parameters.has(parameter)) return;
    if (parameters.size >= maximumForwardedParameters) return;
    parameters.add(parameter);
    if (depth === maximumForwardingDepth) return;
    function visit(node: Node): void {
      if (remaining-- <= 0 || ts.isFunctionLike(node) || ts.isClassLike(node)) return;
      if (ts.isCallExpression(node) || ts.isNewExpression(node)) {
        const args = node.arguments;
        const index = args?.findIndex((arg) => ts.isIdentifier(arg) && stableParameter(arg, checker) === parameter);
        if (index !== undefined && index >= 0 && !args?.slice(0, index).some(ts.isSpreadElement)) {
          const target = checker.getResolvedSignature(node)?.declaration;
          if (isProjectFunction(target)) follow(target, index, depth + 1);
        }
      }
      ts.forEachChild(node, visit);
    }
    visit(scope.body);
  }

  const started = new Set<FunctionWithBody>();
  function start(expression: Expression | undefined, depth: number): void {
    if (!expression || remaining-- <= 0) return;
    const value = ts.skipOuterExpressions(expression);
    if (ts.isAwaitExpression(value)) return start(value.expression, depth);
    if (isMongoConnect(value, checker)) {
      const callback = value.arguments.at(-1);
      if (stableMongoClient(value, checker) && isProjectFunction(callback)) follow(callback, 1, 0);
      return;
    }
    if (
      depth >= maximumForwardingDepth ||
      !ts.isCallExpression(value) ||
      ts.isOptionalChain(value) ||
      !ts.isIdentifier(value.expression)
    )
      return;
    const symbol = symbolOf(value.expression, checker);
    const target = checker.getResolvedSignature(value)?.declaration;
    if (!isProjectFunction(target) || isGenerator(target) || target.getSourceFile() !== source || started.has(target))
      return;
    if (
      symbol?.valueDeclaration !== target &&
      unchangedConstant(value.expression, checker)?.binding.initializer !== target
    )
      return;
    if (writtenBindings(source, checker).reassigned.has(symbol)) return;
    started.add(target);
    if (ts.isBlock(target.body)) startStatements(target.body.statements, depth + 1);
    else start(target.body, depth + 1);
  }

  function startStatements(statements: readonly Statement[], depth: number): void {
    for (const statement of statements) {
      if (remaining <= 0) break;
      if (ts.isExpressionStatement(statement) || ts.isReturnStatement(statement)) start(statement.expression, depth);
      else if (ts.isVariableStatement(statement)) {
        for (const declaration of statement.declarationList.declarations) start(declaration.initializer, depth);
      }
      if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) break;
    }
  }
  startStatements(source.statements, 0);
  return parameters;
}

function mongoRowsParameter(owner: ArrowFunction | FunctionExpression, checker: CheckerAdapter) {
  const loop = owner.parent;
  if (!ts.isCallExpression(loop) || loop.arguments[0] !== owner || !ts.isPropertyAccessExpression(loop.expression))
    return;
  if (loop.expression.name.text !== 'forEach') return;
  const rows = stableParameter(loop.expression.expression, checker);
  if (!rows || rows.parent.parameters[1] !== rows) return;
  const materialize = rows.parent.parent;
  if (!ts.isCallExpression(materialize) || materialize.arguments[0] !== rows.parent) return;
  if (!ts.isPropertyAccessExpression(materialize.expression) || materialize.expression.name.text !== 'toArray') return;
  const cursor = materialize.expression.expression;
  if (
    !ts.isCallExpression(cursor) ||
    !ts.isPropertyAccessExpression(cursor.expression) ||
    cursor.expression.name.text !== 'find'
  )
    return;
  const db = sourceMongoCollectionDb(cursor.expression.expression, checker);
  const parameter = db && stableParameter(db, checker);
  return parameter?.parent.parameters.length === 1 ? parameter : undefined;
}

function changesReceiverInArrow(node: Node): boolean | undefined {
  if ((ts.isFunctionLike(node) && !ts.isArrowFunction(node)) || ts.isClassLike(node)) return false;
  if (node.kind === ts.SyntaxKind.ThisKeyword) {
    const receiver = outerExpression(node);
    if (!ts.isPropertyAccessExpression(receiver.parent) || receiver.parent.expression !== receiver) return true;
    const property = outerExpression(receiver.parent);
    return ts.isAssignmentTarget(property) || ts.isDeleteExpression(property.parent);
  }
  return ts.forEachChild(node, changesReceiverInArrow);
}

// Native may not infer members assigned by a function-style JS constructor. Read a single
// direct assignment only when construction cannot replace or expose its receiver.
function assignedConstructorMethod(
  ctor: FunctionDeclaration,
  method: string,
  checker: CheckerAdapter,
): FunctionWithBody | undefined {
  if (!ctor.body) return;
  let assigned: FunctionWithBody | undefined;
  function unsafe(node: Node): boolean | undefined {
    const parent = node.parent;
    if (ts.isFunctionLike(node)) return ts.isArrowFunction(node) && changesReceiverInArrow(node);
    if (node.kind === ts.SyntaxKind.ThisKeyword) {
      if (
        ts.isBinaryExpression(parent) &&
        parent.operatorToken.kind === ts.SyntaxKind.InstanceOfKeyword &&
        parent.left === node
      )
        return false;
      if (!ts.isPropertyAccessExpression(parent) || !ts.isBinaryExpression(parent.parent)) return true;
      const assignment = parent.parent;
      if (assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken || assignment.left !== parent) return true;
      if (parent.name.text !== method) return;
      if (
        assigned ||
        assignment.parent.parent !== ctor.body ||
        !isProjectFunction(assignment.right) ||
        isGenerator(assignment.right)
      )
        return true;
      if (changesReceiverInArrow(assignment.right.body)) return true;
      assigned = assignment.right;
    }
    if (ts.isReturnStatement(node) && node.expression) {
      const replacement = node.expression;
      if (
        !ts.isNewExpression(replacement) ||
        checker.getResolvedSignature(replacement)?.declaration !== ctor ||
        replacement.arguments?.length !== 1 ||
        stableParameter(replacement.arguments[0], checker) !== ctor.parameters[0]
      )
        return true;
    }
    return ts.forEachChild(node, unsafe);
  }
  if (!unsafe(ctor.body)) return assigned;
}

function constructedDao(access: PropertyAccessExpression, checker: CheckerAdapter): Expression | undefined {
  const receiver = ts.skipOuterExpressions(access.expression);
  if (!ts.isIdentifier(receiver)) return receiver;
  const binding = unchangedConstant(receiver, checker);
  if (!binding) return;
  const symbol = symbolOf(receiver, checker);
  const references = identifiersByName(binding.scope).get(receiver.text) ?? [];
  for (const reference of references) {
    if (reference === binding.binding.name || symbolOf(reference, checker) !== symbol) continue;
    const value = outerExpression(reference);
    const member = value.parent;
    if (
      !ts.isPropertyAccessExpression(member) ||
      member.expression !== value ||
      member.name.text !== access.name.text ||
      !ts.isCallExpression(member.parent) ||
      member.parent.expression !== member
    )
      return;
  }
  return ts.skipOuterExpressions(binding.binding.initializer);
}

// The read must be on this exact constructed DAO, which receives the same DB as the cursor.
function constructorRead(call: CallExpression, db: ParameterDeclaration, checker: CheckerAdapter) {
  if (!ts.isPropertyAccessExpression(call.expression)) return;
  const receiver = constructedDao(call.expression, checker);
  if (
    !receiver ||
    !ts.isNewExpression(receiver) ||
    receiver.arguments?.length !== 1 ||
    stableParameter(receiver.arguments[0], checker) !== db
  )
    return;
  const ctor = checker.getResolvedSignature(receiver)?.declaration;
  if (!ctor || !ts.isFunctionDeclaration(ctor)) return;
  const declaration = assignedConstructorMethod(ctor, call.expression.name.text, checker);
  if (!declaration) return;
  const parameter = ctor.parameters[0];

  function read(node: Node): PropertyAccessExpression | undefined {
    if (ts.isFunctionLike(node) || ts.isCatchClause(node)) return;
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === 'findOne'
    ) {
      const source = sourceMongoCollectionDb(node.expression.expression, checker);
      if (source && stableParameter(source, checker) === parameter && !isMemoised(node, checker))
        return node.expression;
    }
    return ts.forEachChild(node, read);
  }
  const operation = read(declaration.body);
  if (operation) return { declaration, operation };
}

function legacyMongoServiceLoop(call: CallExpression, program: ProgramAdapter) {
  if (!/\.[cm]?js$/i.test(call.getSourceFile().fileName) || !ts.isPropertyAccessExpression(call.expression)) return;
  const owner = ts.findAncestor(call, ts.isFunctionLike);
  if (!owner || (!ts.isArrowFunction(owner) && !ts.isFunctionExpression(owner))) return;
  if (ts.isFunctionExpression(owner) && owner.asteriskToken) return;
  const checker = program.getTypeChecker();
  const db = mongoRowsParameter(owner, checker);
  if (!db) return;
  const witness = constructorRead(call, db, checker);
  if (!witness) return;
  const entry = privateNodeEntry(call.getSourceFile().fileName);
  if (entry && hasLegacyMongoDriver(entry.dependencies.mongodb) && entryDatabaseParameters(entry.file, program).has(db))
    return { owner, ...witness };
}

export { legacyMongoServiceLoop };
