import { ts } from '../../shared/analysis/compiler.js';
import { mayChangeBefore, unchangedConstant, writtenBindings } from '../collections/collection-bindings.js';
import { isRecord } from '../../shared/system/is-record.js';
import { findRepeatOwner, outerExpression } from '../collections/repeated.js';
import { referencesOf, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { insideCatch, sourceManifest } from './service-call-resolution.js';
import type {
  CallExpression,
  ClassLikeDeclaration,
  ConstructorDeclaration,
  Expression,
  ForOfStatement,
  Node,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { RepeatOwner } from '../types/repeat-owner.js';

const shrinkingMethods = new Set(['pop', 'shift', 'splice']);

function privateField(node: Expression): string | undefined {
  if (
    ts.isPropertyAccessExpression(node) &&
    node.expression.kind === ts.SyntaxKind.ThisKeyword &&
    ts.isPrivateIdentifier(node.name)
  )
    return node.name.text;
}

// Some Bookshelf plugins expose findAll and findOne through constructor-injected model classes.
// Only accept an explicit model annotation for the actual constructor input, on both sides.
function documentedModels(ctor: ConstructorDeclaration): Set<string> {
  const fields = new Set<string>();
  const leading = ctor.getSourceFile().text.slice(ctor.pos, ctor.getStart()).trim();
  const start = leading.lastIndexOf('/**');
  if (start < 0 || !leading.endsWith('*/')) return fields;
  const comment = leading.slice(start, -2);
  if (comment.includes('*/')) return fields;
  for (const tag of comment.split(/\r?\n/)) {
    const match = /^\s*\*\s*@param\s+\{object\}\s+(\w+\.\w+)\s+(?:-\s+)?bookshelf\s+model\s*$/i.exec(tag);
    if (match) fields.add(match[1]);
  }
  return fields;
}

function injectedModelFields(ctor: ConstructorDeclaration, checker: CheckerAdapter): Map<string, Node> {
  const fields = new Map<string, Node>();
  const dependencies = ctor.parameters[0]?.name;
  if (!ctor.body || !dependencies || !ts.isIdentifier(dependencies)) return fields;
  const symbol = checker.getSymbolAtLocation(dependencies);
  if (
    !symbol ||
    mayChangeBefore(symbol, ctor, ctor.end, checker) ||
    writtenBindings(ctor, checker).aliases.has(dependencies.text)
  )
    return fields;
  const models = documentedModels(ctor);
  for (const statement of ctor.body.statements) {
    if (!ts.isExpressionStatement(statement)) continue;
    const assignment = statement.expression;
    if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) continue;
    const field = privateField(assignment.left);
    const value = assignment.right;
    if (
      field &&
      ts.isPropertyAccessExpression(value) &&
      ts.isIdentifier(value.expression) &&
      value.expression.text === dependencies.text &&
      models.has(`${dependencies.text}.${value.name.text}`)
    )
      fields.set(field, assignment.left);
  }
  return fields;
}

// An exposed, reassigned or monkey-patched receiver cannot establish model provenance.
function stableModels(cls: ClassLikeDeclaration, reads: string[], checker: CheckerAdapter): boolean {
  const ctor = cls.members.find(ts.isConstructorDeclaration);
  if (!ctor) return false;
  const fields = injectedModelFields(ctor, checker);
  if (!reads.every((field) => fields.has(field))) return false;
  function invalidUse(node: Node): boolean | undefined {
    if (ts.isPrivateIdentifier(node) && reads.includes(node.text)) {
      const access = node.parent;
      if (ts.isPropertyDeclaration(access)) return access.initializer ? true : undefined;
      if (access === fields.get(node.text)) return;
      const method = access.parent;
      if (
        !ts.isPropertyAccessExpression(method) ||
        !ts.isCallExpression(method.parent) ||
        method.parent.expression !== method
      )
        return true;
    }
    return ts.forEachChild(node, invalidUse);
  }
  return !invalidUse(cls);
}

function usesRowField(call: CallExpression, loop: ForOfStatement, checker: CheckerAdapter): boolean {
  const selector = call.arguments[0];
  if (!selector || !ts.isObjectLiteralExpression(selector) || selector.properties.length !== 1) return false;
  const property = selector.properties[0];
  if (
    !ts.isPropertyAssignment(property) ||
    ts.isComputedPropertyName(property.name) ||
    property.name.text === '__proto__'
  )
    return false;
  const get = property.initializer;
  if (
    !ts.isCallExpression(get) ||
    !ts.isPropertyAccessExpression(get.expression) ||
    get.expression.name.text !== 'get' ||
    get.arguments.length !== 1 ||
    !ts.isStringLiteralLike(get.arguments[0])
  )
    return false;
  const row = get.expression.expression;
  return (
    ts.isIdentifier(row) &&
    ts.isVariableDeclarationList(loop.initializer) &&
    !!(loop.initializer.flags & ts.NodeFlags.Const) &&
    checker.getSymbolAtLocation(row)?.valueDeclaration === loop.initializer.declarations[0]
  );
}

function bookshelfRowRead(call: CallExpression, owner: RepeatOwner, checker: CheckerAdapter): boolean {
  if (
    !ts.isForOfStatement(owner) ||
    !ts.isAwaitExpression(call.parent) ||
    !ts.isPropertyAccessExpression(call.expression)
  )
    return false;
  const target = privateField(call.expression.expression);
  const rows = owner.expression;
  if (
    !target ||
    !ts.isPropertyAccessExpression(rows) ||
    rows.name.text !== 'models' ||
    !ts.isIdentifier(rows.expression)
  )
    return false;
  const collection = unchangedConstant(rows.expression, checker);
  const query = collection?.binding.initializer;
  if (!query || !ts.isAwaitExpression(query) || !ts.isCallExpression(query.expression)) return false;
  const access = query.expression.expression;
  if (!ts.isPropertyAccessExpression(access) || access.name.text !== 'findAll') return false;
  const source = privateField(access.expression);
  const method = ts.findAncestor(call, ts.isFunctionLike);
  if (
    !source ||
    !method ||
    method !== collection.scope ||
    !ts.isMethodDeclaration(method) ||
    !ts.isClassLike(method.parent)
  )
    return false;
  if (!usesRowField(call, owner, checker) || !stableModels(method.parent, [source, target], checker)) return false;
  // A constant collection can still expose its models for mutation before iteration.
  for (const reference of referencesOf(rows.expression, method, checker)) {
    if (reference.pos >= owner.pos) continue;
    const member = outerExpression(reference).parent;
    if (staticMemberName(member) !== 'models') continue;
    const use = outerExpression(member).parent;
    const name = staticMemberName(use);
    if (!name || shrinkingMethods.has(name) || ts.isAssignmentTarget(use)) return false;
  }
  const dependencies = sourceManifest(call.getSourceFile())?.dependencies;
  return (
    isRecord(dependencies) && typeof dependencies.bookshelf === 'string' && dependencies.bookshelf.trim().length > 0
  );
}

export function bookshelfReadLoop(call: CallExpression, checker: CheckerAdapter): RepeatOwner | undefined {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || access.name.text !== 'findOne' || !privateField(access.expression))
    return;
  const owner = findRepeatOwner(call, checker);
  if (owner && !insideCatch(call, owner) && bookshelfRowRead(call, owner, checker)) return owner;
}
