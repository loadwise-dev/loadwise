import { intersects, subset, validRange } from 'semver';
import { ts } from '../engine/compiler.js';
import { outerExpression } from '../collections/repeated.js';
import { privateNodeEntry } from '../../shared/analysis/execution-context.js';
import { writtenBindings } from '../collections/collection-bindings.js';
import { isProjectFunction } from './service-call-resolution.js';
import { isMongoConnect, sourceMongoCollectionDb } from './service-loop-mongo.js';
import { immutableReceiver } from './service-loop-source.js';
import type {
  ArrowFunction,
  CallExpression,
  FunctionDeclaration,
  FunctionExpression,
  Node,
  ParameterDeclaration,
  PropertyAccessExpression,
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
  if (!writes.reassigned.has(symbol) && !writes.mutated.has(symbol)) return declaration;
}

function entryDatabaseParameters(entry: string, program: ProgramAdapter): ReadonlySet<ParameterDeclaration> {
  let byEntry = entryOrigins.get(program);
  if (!byEntry) entryOrigins.set(program, (byEntry = new Map()));
  const cached = byEntry.get(entry);
  if (cached) return cached;
  const parameters = new Set<ParameterDeclaration>();
  byEntry.set(entry, parameters);
  const source = program.getSourceFile?.(entry);
  if (!source) return parameters;
  const checker = program.getTypeChecker();
  let remaining = maximumVisitedNodes;

  function follow(scope: FunctionWithBody, slot: number, depth: number): void {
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

  for (const statement of source.statements) {
    if (!ts.isExpressionStatement(statement) || !isMongoConnect(statement.expression, checker)) continue;
    const callback = statement.expression.arguments.at(-1);
    if (isProjectFunction(callback)) follow(callback, 1, 0);
  }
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
  return db && stableParameter(db, checker);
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
      if (parent.name.text !== method) return false;
      if (assigned || assignment.parent.parent !== ctor.body || !isProjectFunction(assignment.right)) return true;
      assigned = assignment.right;
    }
    if (ts.isReturnStatement(node) && node.expression) {
      if (!ts.isNewExpression(node.expression) || checker.getResolvedSignature(node.expression)?.declaration !== ctor)
        return true;
    }
    return ts.forEachChild(node, unsafe);
  }
  if (!unsafe(ctor.body)) return assigned;
}

// The read must be on this exact constructed DAO, which receives the same DB as the cursor.
function constructorRead(call: CallExpression, db: ParameterDeclaration, checker: CheckerAdapter) {
  if (!ts.isPropertyAccessExpression(call.expression)) return;
  const receiver = immutableReceiver(call.expression.expression, checker);
  if (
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
      if (source && stableParameter(source, checker) === parameter) return node.expression;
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
