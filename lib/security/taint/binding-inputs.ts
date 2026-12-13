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

interface BindingWrite {
  assignment: BinaryExpression;
  field?: string;
}

function* assignmentTargets(assignment: BinaryExpression, checker: CheckerAdapter): Generator<[Node, string?]> {
  if (ts.isIdentifier(assignment.left)) {
    const declaration = checker.getSymbolAtLocation(assignment.left)?.valueDeclaration;
    if (declaration) yield [declaration];
    return;
  }
  if (!ts.isObjectLiteralExpression(assignment.left)) return;
  for (const property of assignment.left.properties) {
    const field = staticPropertyName(property.name);
    const symbol = ts.isShorthandPropertyAssignment(property)
      ? checker.getShorthandAssignmentValueSymbol(property)
      : ts.isPropertyAssignment(property) && ts.isIdentifier(property.initializer)
        ? checker.getSymbolAtLocation(property.initializer)
        : undefined;
    if (symbol?.valueDeclaration && field !== undefined) yield [symbol.valueDeclaration, field];
  }
}

const writesByChecker = new WeakMap<CheckerAdapter, WeakMap<Node, Map<Node, BindingWrite[]>>>();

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

// Index direct object destructuring writes in this block once. A sibling branch, callback or
// later statement cannot establish the value used at this site.
function bindingWritesBefore(declaration: Declaration, use: Node, checker: CheckerAdapter) {
  const block = ts.findAncestor(use, (node) => ts.isBlock(node) || ts.isSourceFile(node));
  if (!block) return;
  let scopes = writesByChecker.get(checker);
  if (!scopes) writesByChecker.set(checker, (scopes = new WeakMap()));
  let writes = scopes.get(block);
  if (!writes) {
    writes = new Map();
    for (const statement of block.statements) {
      if (!ts.isExpressionStatement(statement)) continue;
      const assignment = ts.skipOuterExpressions(statement.expression);
      if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) continue;
      for (const [target, field] of assignmentTargets(assignment, checker)) {
        const entries = writes.get(target) ?? [];
        entries.push({ assignment, field });
        writes.set(target, entries);
      }
    }
    scopes.set(block, writes);
  }
  const initialization = bindingInitialization(declaration, use, block);
  const start = initialization && !initialization.possible ? initialization.end : -1;
  const preceding = (writes.get(declaration) ?? []).filter(
    ({ assignment }) => assignment.pos >= start && assignment.end <= use.pos,
  );
  const last = preceding.at(-1);
  if (!last) return;
  const owner = ts.findAncestor(use, ts.isFunctionLike);
  // A plain `let id = …; id = parseInt(id, 10);` takes the value of its last `=` statement before
  // the use in the same function. A callback beside the write may run after a later write, so other
  // plain variable uses, and any variable also written from another function, keep the engine's
  // existing variable analysis.
  const overwritesVariable =
    ts.isVariableDeclaration(declaration) &&
    ts.findAncestor(last.assignment, ts.isFunctionLike) === owner &&
    !writtenOutside(declaration, owner, checker);
  if (!(ts.isBindingElement(declaration) || overwritesVariable || preceding.some((write) => write.field !== undefined)))
    return;
  // A conditional or compound write after the last definite value can still supply input.
  const possible = assignmentsTo(declaration, block, checker).filter(
    (assignment) =>
      assignment.pos >= last.assignment.end &&
      assignment.end <= use.pos &&
      ts.findAncestor(assignment, ts.isFunctionLike) === owner,
  );
  const inputs: (BindingWrite | BindingElement | VariableDeclaration)[] = [
    last,
    ...possible.map((assignment): BindingWrite => ({ assignment })),
  ];
  if (
    initialization?.possible &&
    last.assignment.end < initialization.end &&
    (ts.isBindingElement(declaration) || ts.isVariableDeclaration(declaration))
  )
    inputs.push(declaration);
  return { inputs, last: last.assignment };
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
  const first = fields.values().next().value;
  return (
    first && {
      ...first,
      steps: [...first.steps, ...result.steps.slice(result.objectSteps)],
      objectFields: fields,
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
