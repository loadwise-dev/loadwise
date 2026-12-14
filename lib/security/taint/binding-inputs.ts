import { effectiveProperty, isUnshadowedGlobal, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { assignmentsTo } from './guards.js';
import { ts } from '../../shared/analysis/compiler.js';
import type {
  BinaryExpression,
  BindingElement,
  BindingPattern,
  CallExpression,
  Declaration,
  Expression,
  NewExpression,
  Node,
  ParameterDeclaration,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, TaintResult } from '../../shared/types.js';

/** A call, or a `new` expression whose argument list may be omitted (`new Box`). */
type ArgumentList = Pick<CallExpression | NewExpression, 'arguments'>;

function usesUndefined(value: Expression, checker: CheckerAdapter) {
  const node = ts.skipOuterExpressions(value);
  return ts.isVoidExpression(node) || isUnshadowedGlobal(node, 'undefined', checker);
}

function parameterInput(
  parameter: ParameterDeclaration,
  argument: Expression | undefined,
  call: ArgumentList,
  checker: CheckerAdapter,
) {
  const omitted = !argument || usesUndefined(argument, checker);
  return omitted && !call.arguments?.some(ts.isSpreadElement) ? parameter.initializer : argument;
}

// Only select the default when the literal itself establishes that the field is absent or undefined.
function selectedBindingDefault(element: BindingElement, checker: CheckerAdapter) {
  if (!element.initializer || !ts.isObjectBindingPattern(element.parent)) return;
  const declaration = element.parent.parent;
  if (!ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  const object = ts.skipOuterExpressions(declaration.initializer);
  const key = element.propertyName ?? element.name;
  if (ts.isObjectBindingPattern(key) || ts.isArrayBindingPattern(key) || !ts.isObjectLiteralExpression(object)) return;
  const name = staticPropertyName(key);
  if (!name) return;
  const property = effectiveProperty(object, name, { guardSpreadGetters: true });
  if (property === 'unknown') return;
  if (property)
    return ts.isPropertyAssignment(property) && usesUndefined(property.initializer, checker)
      ? element.initializer
      : undefined;
  if (
    name in Object.prototype ||
    object.properties.some((entry) => ts.isPropertyAssignment(entry) && staticPropertyName(entry.name) === '__proto__')
  )
    return;
  return element.initializer;
}

export interface BindingWrite {
  assignment: BinaryExpression;
  path: BindingSegment[];
}

function* assignmentTargets(
  expression: Expression,
  checker: CheckerAdapter,
  path: BindingSegment[] = [],
): Generator<[Node, BindingSegment[]]> {
  const target = ts.skipOuterExpressions(expression);
  if (ts.isIdentifier(target)) {
    const symbol = ts.isShorthandPropertyAssignment(target.parent)
      ? checker.getShorthandAssignmentValueSymbol(target.parent)
      : checker.getSymbolAtLocation(target);
    if (symbol?.valueDeclaration) yield [symbol.valueDeclaration, path];
    return;
  }
  if (ts.isBinaryExpression(target) && target.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return yield* assignmentTargets(target.left, checker, path);
  if (ts.isArrayLiteralExpression(target)) {
    for (const [index, element] of target.elements.entries()) {
      if (ts.isSpreadElement(element)) yield* assignmentTargets(element.expression, checker, [...path, index]);
      else yield* assignmentTargets(element, checker, [...path, String(index)]);
    }
    return;
  }
  if (!ts.isObjectLiteralExpression(target)) return;
  const omitted = new Set<string>();
  for (const property of target.properties) {
    const field = staticPropertyName(property.name);
    if (field !== undefined) omitted.add(field);
    if (ts.isSpreadAssignment(property)) yield* assignmentTargets(property.expression, checker, [...path, omitted]);
    if (ts.isShorthandPropertyAssignment(property)) yield* assignmentTargets(property.name, checker, [...path, field]);
    if (ts.isPropertyAssignment(property)) yield* assignmentTargets(property.initializer, checker, [...path, field]);
  }
}

const writesByChecker = new WeakMap<CheckerAdapter, WeakMap<Node, Map<Node, BindingWrite[]>>>();

// Select literal elements before array taint is merged across siblings.
export function assignmentInput({ assignment, path }: BindingWrite) {
  let value = ts.skipOuterExpressions(assignment.right);
  let index = 0;
  for (const name of path) {
    if (typeof name !== 'string') break;
    if (ts.isArrayLiteralExpression(value) && /^\d+$/.test(name)) {
      const position = Number(name);
      if (!value.elements[position] || value.elements.slice(0, position + 1).some(ts.isSpreadElement)) break;
      value = ts.skipOuterExpressions(value.elements[position]);
    } else if (ts.isObjectLiteralExpression(value)) {
      const property = effectiveProperty(value, name, { guardSpreadGetters: true });
      if (!property || property === 'unknown' || !ts.isPropertyAssignment(property)) break;
      value = ts.skipOuterExpressions(property.initializer);
    } else break;
    index++;
  }
  return { value, names: path.slice(index) };
}

function jumpBefore(body: Node, initializer: Node): boolean {
  function scan(node: Node): boolean | undefined {
    if (node.pos >= initializer.pos || ts.isFunctionLike(node)) return;
    if (ts.isBreakStatement(node) || ts.isContinueStatement(node)) return true;
    return ts.forEachChild(node, scan);
  }
  return !!scan(body);
}

function branchExecution(parent: Node, child: Node, initializer: Node) {
  if (ts.isForStatement(parent) && parent.initializer === child) return true;
  // A prior break/continue can skip even the first iteration's initializer.
  if (ts.isDoStatement(parent)) return jumpBefore(child, initializer) ? undefined : true;
  if (ts.isWhileStatement(parent) || ts.isForStatement(parent)) {
    const test = ts.isWhileStatement(parent) ? parent.expression : parent.condition;
    const kind = test && ts.skipOuterExpressions(test).kind;
    if (kind === ts.SyntaxKind.FalseKeyword) return false;
    if (!test || kind === ts.SyntaxKind.TrueKeyword) return jumpBefore(child, initializer) ? undefined : true;
    return;
  }
  if (!ts.isIfStatement(parent)) return;
  const condition = ts.skipOuterExpressions(parent.expression).kind;
  if (condition === ts.SyntaxKind.TrueKeyword) return parent.thenStatement === child;
  if (condition === ts.SyntaxKind.FalseKeyword) return parent.elseStatement === child;
}

// Whether a hoisted declaration's initializer actually supersedes a write in this block.
function bindingInitialization(declaration: Declaration, use: Node, block: Node) {
  let binding = declaration;
  while (ts.isBindingElement(binding)) binding = binding.parent.parent;
  if (!ts.isVariableDeclaration(binding) || binding.end > use.pos) return;
  const container = binding.parent.parent;
  const loop = ts.isForOfStatement(container) || ts.isForInStatement(container) ? container : undefined;
  // The iterated expression is read before the loop binds anything.
  if (loop ? use.pos < loop.statement.pos : !binding.initializer) return;
  const statement = loop || ts.isVariableStatement(container) ? container : binding.parent;
  // A loop that iterates nothing leaves the earlier value for a use after it.
  let possible = !!loop && use.pos >= loop.end;
  for (let child: Node = statement; child.parent !== block; child = child.parent) {
    const parent = child.parent;
    if (!parent || ts.isFunctionLike(parent)) return;
    if (ts.isBlock(parent)) continue;
    const executes = branchExecution(parent, child, statement);
    if (executes === false) return;
    if (executes) continue;
    possible = true;
  }
  return { end: binding.end, possible };
}

// Whether a callback or another function writes the variable; such a write can run between the
// last plain overwrite and the use.
function writtenOutside(declaration: VariableDeclaration, owner: Node | undefined, checker: CheckerAdapter) {
  const scope = ts.findAncestor(declaration, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!scope) return true;
  return assignmentsTo(declaration, scope, checker).some(
    (assignment) => ts.findAncestor(assignment, ts.isFunctionLike) !== owner,
  );
}

function assignmentStatements(block: Node, checker: CheckerAdapter) {
  let scopes = writesByChecker.get(checker);
  if (!scopes) writesByChecker.set(checker, (scopes = new WeakMap()));
  const cached = scopes.get(block);
  if (cached) return cached;
  const writes = new Map<Node, BindingWrite[]>();
  (function visit(statement: Node): void {
    if (ts.isFunctionLike(statement)) return;
    if (ts.isExpressionStatement(statement)) {
      const assignment = ts.skipOuterExpressions(statement.expression);
      if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
      for (const [target, path] of assignmentTargets(assignment.left, checker)) {
        const entries = writes.get(target) ?? [];
        entries.push({ assignment, path });
        writes.set(target, entries);
      }
      return;
    }
    ts.forEachChild(statement, visit);
  })(block);
  scopes.set(block, writes);
  return writes;
}

// A nested write may supply the value after a branch but cannot erase the original value.
function reachesUse(assignment: BinaryExpression, use: Node, block: Node) {
  for (let child: Node = assignment; child !== block; child = child.parent) {
    const parent = child.parent;
    if (ts.isIfStatement(parent) && parent.pos <= use.pos && use.end <= parent.end && child.end <= use.pos)
      return false;
    if (branchExecution(parent, child, assignment) === false) return false;
  }
  return true;
}

function bindingWritesBefore(declaration: BindingElement | VariableDeclaration, use: Node, checker: CheckerAdapter) {
  const block = ts.findAncestor(
    use,
    (node) => ts.isSourceFile(node) || (ts.isBlock(node) && ts.isFunctionLike(node.parent)),
  );
  if (!block) return;
  const writes = assignmentStatements(block, checker);
  const initialization = bindingInitialization(declaration, use, block);
  const start = initialization && !initialization.possible ? initialization.end : -1;
  const preceding = (writes.get(declaration) ?? []).filter(
    ({ assignment }) => assignment.pos >= start && assignment.end <= use.pos && reachesUse(assignment, use, block),
  );
  const last = preceding.findLast(({ assignment }) => {
    const parent = ts.findAncestor(assignment, ts.isExpressionStatement)?.parent;
    return parent && (ts.isBlock(parent) || ts.isSourceFile(parent)) && parent.pos <= use.pos && use.end <= parent.end;
  });
  if (!last && !preceding.some((write) => write.path.length)) return;
  const owner = ts.findAncestor(use, ts.isFunctionLike);
  // A plain `let id = …; id = parseInt(id, 10);` takes the value of its last `=` statement before
  // the use in the same function. A callback beside the write may run after a later write, so other
  // plain variable uses, and any variable also written from another function, keep the engine's
  // existing variable analysis.
  const overwritesVariable =
    ts.isVariableDeclaration(declaration) && last && !writtenOutside(declaration, owner, checker);
  if (!(ts.isBindingElement(declaration) || overwritesVariable || preceding.some((write) => write.path.length))) return;
  // A conditional or compound write after the last definite value can still supply input.
  const possible = assignmentsTo(declaration, block, checker).filter(
    (assignment) =>
      assignment.pos >= (last?.assignment.end ?? start) &&
      assignment.end <= use.pos &&
      ts.findAncestor(assignment, ts.isFunctionLike) === owner,
  );
  const inputs: (BindingWrite | BindingElement | VariableDeclaration)[] = [
    last ?? declaration,
    ...preceding.filter((write) => write.path.length && (!last || write.assignment.pos >= last.assignment.end)),
    ...possible.map((assignment): BindingWrite => ({ assignment, path: [] })),
  ];
  if (initialization?.possible && last && last.assignment.end < initialization.end) inputs.push(declaration);
  return { inputs, last: last?.assignment };
}

// Whether a field write changes the value bound by `last`. A function nested beside the use may run
// between them; a write in a function around the use is ordered by `last` itself.
function writesAfter(assignment: BinaryExpression, last: BinaryExpression, use: Node) {
  const writer = ts.findAncestor(assignment, ts.isFunctionLike);
  if (writer === ts.findAncestor(use, ts.isFunctionLike))
    return assignment.pos >= last.end && assignment.end <= use.pos;
  return !!writer && !ts.findAncestor(use, (node) => node === writer);
}

type RestSelector = number | Set<string>;
type BindingSegment = string | RestSelector | undefined;

function bindingKey(element: BindingElement) {
  const property = element.propertyName ?? element.name;
  return ts.isObjectBindingPattern(property) || ts.isArrayBindingPattern(property)
    ? undefined
    : staticPropertyName(property);
}

function bindingPath(element: BindingElement) {
  const names: BindingSegment[] = [];
  let current: BindingElement | ParameterDeclaration | VariableDeclaration = element;
  while (ts.isBindingElement(current)) {
    const pattern: BindingPattern = current.parent;
    if (ts.isArrayBindingPattern(pattern)) {
      const index = pattern.elements.indexOf(current);
      names.unshift(current.dotDotDotToken ? index : String(index));
    } else {
      const excluded =
        current.dotDotDotToken && pattern.elements.filter((item) => !item.dotDotDotToken).map(bindingKey);
      names.unshift(excluded ? new Set(excluded.filter((name) => name !== undefined)) : bindingKey(current));
    }
    current = pattern.parent;
  }
  return { names, current };
}

function restProjection(result: TaintResult, selector: RestSelector) {
  if (!result.objectFields) return result;
  const fields = new Map<string, TaintResult>();
  for (const [name, field] of result.objectFields) {
    if (typeof selector === 'number') {
      if (/^\d+$/.test(name) && Number(name) >= selector) fields.set(String(Number(name) - selector), field);
    } else if (!selector.has(name)) fields.set(name, field);
  }
  const unknownObjectField = result.unknownObjectField;
  const first = fields.values().next().value ?? unknownObjectField;
  const cleanObjectFields = new Set<string>();
  if (typeof selector !== 'number') {
    for (const name of selector) cleanObjectFields.add(name);
    for (const name of result.cleanObjectFields ?? []) cleanObjectFields.add(name);
  }
  return (
    first && {
      ...first,
      steps: [...first.steps, ...result.steps.slice(result.objectSteps)],
      objectFields: fields,
      unknownObjectField,
      cleanObjectFields,
      objectSteps: first.steps.length,
    }
  );
}

function argumentsRecord(fields: Map<string, TaintResult>) {
  const first = fields.values().next().value;
  return first && { ...first, objectFields: fields, objectSteps: first.steps.length };
}

function collectRestArguments(
  call: ArgumentList,
  index: number,
  fields: Map<string, TaintResult>,
  trace: (item: Expression) => TaintResult | undefined,
) {
  const list = call.arguments ?? [];
  if (list.slice(0, index).some(ts.isSpreadElement)) return;
  for (const [offset, item] of list.slice(index).entries()) {
    if (ts.isSpreadElement(item)) break;
    const field = trace(item);
    if (field) fields.set(String(offset), field);
  }
}

export {
  argumentsRecord,
  bindingPath,
  bindingWritesBefore,
  collectRestArguments,
  restProjection,
  selectedBindingDefault,
  parameterInput,
  writesAfter,
};
