import { ts } from '../../shared/analysis/compiler.js';
import { declaredInPackage, initializerOf, stringValue } from '../schema/ts-helpers.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter, ProgramAdapter } from '../../shared/types.js';

interface ModelOverrideContext {
  targetsModel: (expression: Expression) => boolean;
  targetsPrototype: (expression: Expression) => boolean;
  targetsModelOptions: (expression: Expression) => boolean;
  methods: ReadonlySet<string>;
  checker: CheckerAdapter;
}

function writesModelConfiguration(call: CallExpression, context: ModelOverrideContext): boolean {
  const { targetsModel, targetsPrototype, targetsModelOptions, methods, checker } = context;
  const callee = unwrapExpression(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return false;
  const method = staticMemberName(callee);
  if ((method === 'addHook' || method === 'addScope') && targetsModel(callee.expression)) return true;
  const [target, value] = call.arguments;
  if (!target || !value) return false;
  const object = isUnshadowedGlobal(callee.expression, 'Object', checker);
  const reflect = isUnshadowedGlobal(callee.expression, 'Reflect', checker);
  if (method === 'setPrototypeOf' && (object || reflect))
    return targetsModel(target) || targetsPrototype(target) || targetsModelOptions(target);
  if ((method === 'defineProperty' && (object || reflect)) || (method === 'set' && reflect)) {
    const name = stringValue(value);
    return (
      targetsPrototype(target) ||
      targetsModelOptions(target) ||
      (targetsModel(target) && (name === undefined || name === 'options' || methods.has(name)))
    );
  }
  if ((method !== 'assign' && method !== 'defineProperties') || !object) return false;
  return (
    targetsPrototype(target) ||
    targetsModelOptions(target) ||
    (targetsModel(target) &&
      call.arguments.slice(1).some((source) => {
        const properties = unwrapExpression(source);
        return (
          !ts.isObjectLiteralExpression(properties) ||
          effectiveProperty(properties, 'options') !== undefined ||
          [...methods].some((name) => effectiveProperty(properties, name))
        );
      }))
  );
}

export function constAliasRoot(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  let current = unwrapExpression(expression);
  const visited = new Set<Expression>();
  while (ts.isIdentifier(current)) {
    if (visited.has(current)) return;
    visited.add(current);
    const initializer = constInitializer(current, checker);
    if (!initializer) return current;
    current = initializer;
  }
  return current;
}

const modelOverrides = new WeakMap<ProgramAdapter, WeakMap<Node, Map<string, boolean>>>();

export function hasRuntimeModelOverrides(
  model: Expression,
  checker: CheckerAdapter,
  program: ProgramAdapter,
  packages: readonly string[],
  methods: ReadonlySet<string>,
): boolean {
  const definition = initializerOf(model, checker);
  if (!definition) return false;
  const cache = modelOverrides.get(program) ?? new WeakMap<Node, Map<string, boolean>>();
  modelOverrides.set(program, cache);
  const byMethod = cache.get(definition) ?? new Map<string, boolean>();
  cache.set(definition, byMethod);
  const key = [...methods].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)).join(',');
  const prior = byMethod.get(key);
  if (prior !== undefined) return prior;
  const declarations = new Set<Node>([definition]);
  let declared = definition;
  while (ts.isClassDeclaration(declared)) {
    const parent = declared.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0];
    const ancestor = parent && initializerOf(parent.expression, checker);
    if (!ancestor || declarations.has(ancestor)) break;
    declarations.add(ancestor);
    declared = ancestor;
  }
  const targetsModel = (expression: Expression): boolean => {
    const unwrapped = unwrapExpression(expression);
    const target = unwrapped && initializerOf(unwrapped, checker);
    return Boolean(target && declarations.has(target)) || declaredInPackage(unwrapped ?? expression, checker, packages);
  };
  const targetsPrototype = (owner: Expression): boolean => {
    const prototype = constAliasRoot(owner, checker);
    if (
      !prototype ||
      (!ts.isPropertyAccessExpression(prototype) && !ts.isElementAccessExpression(prototype)) ||
      staticMemberName(prototype) !== 'prototype'
    )
      return false;
    return targetsModel(prototype.expression);
  };
  const overridesStatic = (owner: Expression, method: string | undefined) =>
    targetsModel(owner) && (method === undefined || methods.has(method));
  const targetsModelOptions = (expression: Expression): boolean => {
    const options = constAliasRoot(expression, checker);
    return (
      !!options &&
      (ts.isPropertyAccessExpression(options) || ts.isElementAccessExpression(options)) &&
      staticMemberName(options) === 'options' &&
      targetsModel(options.expression)
    );
  };
  const context: ModelOverrideContext = {
    targetsModel,
    targetsPrototype,
    targetsModelOptions,
    methods,
    checker,
  };
  const overrides = (node: Node): true | undefined => {
    if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      const member = unwrapExpression(node.left);
      if (
        (ts.isPropertyAccessExpression(member) || ts.isElementAccessExpression(member)) &&
        (targetsPrototype(member.expression) ||
          targetsModelOptions(member.expression) ||
          (staticMemberName(member) === 'options' && targetsModel(member.expression)) ||
          overridesStatic(member.expression, staticMemberName(member)))
      )
        return true;
    }
    if (ts.isCallExpression(node) && writesModelConfiguration(node, context)) return true;
    return ts.forEachChild(node, overrides);
  };
  const sources = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? [];
  const found = sources.some((file) => !file.isDeclarationFile && overrides(file));
  byMethod.set(key, found);
  return found;
}
