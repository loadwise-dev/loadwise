// A Knex builder stored in a `const` and awaited or returned later in the same block:
// `const q = db('invoice'); if (status) q.where('status', status); return await q;`.
import { ts } from '../../shared/analysis/compiler.js';
import { outermostExpression, referencesOf } from '../../shared/analysis/ast-semantics.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { isKnexMethod, readQuery } from './knex-query.js';
import type { CallExpression, Identifier, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { Step } from './knex-query.js';

const cloneStep = 'clone';
// Knex's `modify` hands the builder to other code. Any other reference to the stored builder, such as
// a helper argument, a callback or a `&&` operand, can widen it in the same unknown way.
const handedOffStep = 'modify';

// Read a chain from its receiver outward so an alias can be followed without rescanning the block.
function builderUse(identifier: Identifier, checker: CheckerAdapter) {
  const steps: Step[] = [];
  let current = outermostExpression(identifier);
  while (ts.isPropertyAccessExpression(current.parent) && current.parent.expression === current) {
    const access = current.parent;
    const call = access.parent;
    if (
      !ts.isCallExpression(call) ||
      call.expression !== access ||
      ts.isOptionalChain(call) ||
      !isKnexMethod(access.name, checker)
    )
      return;
    steps.push({ name: access.name.text, call });
    current = outermostExpression(call);
  }
  const parent = current.parent;
  if (ts.isAwaitExpression(parent) || ts.isReturnStatement(parent)) return { steps, executed: true };
  if (ts.isExpressionStatement(parent)) return { steps, executed: false };
  if (
    ts.isVariableDeclaration(parent) &&
    parent.initializer === current &&
    ts.isIdentifier(parent.name) &&
    ts.isVariableDeclarationList(parent.parent) &&
    hasBitFlag(parent.parent.flags, ts.NodeFlags.Const)
  )
    return { steps, executed: false, alias: parent.name };
}

function executionPath(reference: Identifier, block: Node) {
  let conditional = false;
  for (let child: Node = reference; child !== block; child = child.parent) {
    const parent = child.parent;
    if (ts.isFunctionLike(parent)) return 'callback';
    if (ts.isIfStatement(parent) && child !== parent.expression) {
      const condition = ts.skipOuterExpressions(parent.expression);
      if (condition.kind === ts.SyntaxKind.TrueKeyword && child === parent.elseStatement) return 'unreachable';
      if (condition.kind === ts.SyntaxKind.FalseKeyword && child === parent.thenStatement) return 'unreachable';
      if (condition.kind !== ts.SyntaxKind.TrueKeyword && condition.kind !== ts.SyntaxKind.FalseKeyword)
        conditional = true;
    }
    if (ts.isIterationStatement(parent, false) || ts.isTryStatement(parent) || ts.isCaseBlock(parent))
      conditional = true;
  }
  return conditional ? 'conditional' : 'direct';
}

// `q.clone()` copies the builder without changing it.
function clonedFrom(identifier: Identifier) {
  const access = identifier.parent;
  return (
    ts.isPropertyAccessExpression(access) &&
    access.expression === identifier &&
    access.name.text === cloneStep &&
    ts.isCallExpression(access.parent) &&
    access.parent.expression === access
  );
}

// `const q = <call>;` as the only declaration of a statement directly inside a block.
function storedDeclaration(call: CallExpression) {
  const node = outermostExpression(call);
  const declaration = node.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== node || !ts.isIdentifier(declaration.name))
    return;
  const list = declaration.parent;
  const statement = list.parent;
  if (
    !ts.isVariableDeclarationList(list) ||
    list.declarations.length !== 1 ||
    !hasBitFlag(list.flags, ts.NodeFlags.Const)
  )
    return;
  if (!ts.isVariableStatement(statement)) return;
  const block = statement.parent;
  if (ts.isBlock(block) || ts.isSourceFile(block)) return { name: declaration.name, statement, block };
}

function builderUses(name: Identifier, statement: Node, block: Node, checker: CheckerAdapter) {
  const uses = [];
  const aliases = new Set([name]);
  for (const alias of aliases) {
    for (const reference of referencesOf(alias, block, checker)) {
      if (reference.pos < statement.end) continue;
      const path = executionPath(reference, block);
      if (path === 'unreachable') continue;
      const use = path === 'callback' ? undefined : builderUse(reference, checker);
      if (!use && clonedFrom(reference)) continue;
      if (use?.alias) aliases.add(use.alias);
      uses.push({ alias, reference, path, use });
    }
  }
  return uses.sort((left, right) => left.reference.pos - right.reference.pos);
}

// Record each execution before applying subsequent mutations. Conditional narrowing is evidence
// only for the execution attached to that chain.
export function* storedBuilderSteps(
  call: CallExpression,
  checker: CheckerAdapter,
  narrowingSteps: ReadonlySet<string>,
): Generator<Step[]> {
  const stored = storedDeclaration(call);
  if (!stored || !readQuery(call, checker)) return;
  const { name, statement, block } = stored;
  const builders = new Map<Identifier, Step[]>([[name, []]]);
  for (const { alias, path, use } of builderUses(name, statement, block, checker)) {
    const steps = builders.get(alias);
    if (!steps) continue;
    if (!use) {
      steps.push({ name: handedOffStep, call });
      continue;
    }
    if (use.executed) yield [...steps, ...use.steps];
    // Only mutations before the first clone affect the original. Other aliases share the same history.
    const clone = use.steps.findIndex((step) => step.name === cloneStep);
    if (use.alias) builders.set(use.alias, clone < 0 ? steps : [...steps, ...use.steps]);
    const mutations = clone < 0 ? use.steps : use.steps.slice(0, clone);
    for (const step of mutations) {
      if (path === 'direct') steps.push(step);
      else if (!narrowingSteps.has(step.name)) steps.push({ ...step, conditional: true });
    }
  }
}
