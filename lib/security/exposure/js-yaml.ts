import { major, valid } from 'semver';
import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty, staticMemberName, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom, stripExpression } from '../bindings.js';
import { calledExport, fieldWritesOf, initializerOf, positionalArguments } from '../injection/shared.js';
import { assignmentsTo, fieldWritesTo } from '../taint/guards.js';
import { objectLiteralOf } from './literals.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  Program,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'js-yaml-unsafe-schema';
const loaders = new Set(['load', 'loadAll', 'safeLoad', 'safeLoadAll']);
const versions = new WeakMap<SecurityRuleContext, number | undefined>();
const schemaApiMajor = 4;
const optionAliasIndexes = new WeakMap<SecurityRuleContext, Map<Node, Node[]>>();

function resolvedMajor(context: SecurityRuleContext): number | undefined {
  const { sourceFile } = context;
  const program: ProgramAdapter & Partial<Pick<Program, 'getResolvedModule' | 'getModeForUsageLocation'>> =
    context.program;
  if (!program.getResolvedModule || !program.getModeForUsageLocation) return;
  let version: number | undefined;
  // Reuse the compiler cache. Dependency ranges, @types packages and unavailable resolution do not
  // establish the installed loader version. Without it, judge the call as js-yaml 4: then only an
  // explicit `DEFAULT_SCHEMA.extend(jsTypes.all)` schema reports, an API that exists only in 4.
  for (const specifier of sourceFile.imports ?? []) {
    if (specifier.text !== 'js-yaml') continue;
    const mode = program.getModeForUsageLocation(sourceFile, specifier);
    const id = program.getResolvedModule(sourceFile, specifier.text, mode)?.resolvedModule?.packageId;
    if (id?.name !== 'js-yaml' || !valid(id.version)) return schemaApiMajor;
    const resolvedVersion = major(id.version);
    if (version !== undefined && version !== resolvedVersion) return schemaApiMajor;
    version = resolvedVersion;
  }
  return version;
}

function installedMajor(context: SecurityRuleContext): number | undefined {
  if (!versions.has(context)) {
    const enabled = context.policy?.isRuleEnabled?.(ruleId, context.sourceFile.fileName) !== false;
    versions.set(context, enabled ? resolvedMajor(context) : undefined);
  }
  return versions.get(context);
}

function importedMember(
  expression: Expression | undefined,
  module: string,
  context: SecurityRuleContext,
): string | undefined {
  const value = stripExpression(expression);
  if (!value || referenceWasWritten(value, context)) return;
  if (ts.isIdentifier(value)) {
    const binding = importedFrom(value, context.checker);
    return binding?.module === module ? binding.exported : undefined;
  }
  if (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)) {
    const binding = importedFrom(stripExpression(value.expression), context.checker);
    return binding?.module === module ? staticMemberName(value) : undefined;
  }
}

function enablesConstructors(schema: Expression, version: number, context: SecurityRuleContext): boolean {
  const original = stripExpression(schema);
  const value = (ts.isIdentifier(original) && initializerOf(original, context.checker)) || original;
  if (version === 3) return importedMember(value, 'js-yaml', context) === 'DEFAULT_FULL_SCHEMA';
  if (version !== 4 || !ts.isCallExpression(value)) return false;
  const callee = stripExpression(value.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'extend' &&
    ['DEFAULT_SCHEMA', 'JSON_SCHEMA', 'CORE_SCHEMA', 'FAILSAFE_SCHEMA'].includes(
      importedMember(callee.expression, 'js-yaml', context) ?? '',
    ) &&
    !!value.arguments[0] &&
    ['all', 'function'].includes(importedMember(value.arguments[0], 'js-yaml-js-types', context) ?? '')
  );
}

function optionsArgument(
  args: readonly Expression[],
  name: string,
  context: SecurityRuleContext,
): Expression | undefined {
  const second = stripExpression(args[1]);
  if (!name.endsWith('All')) return second;
  if (args[2]) return stripExpression(args[2]);
  return objectLiteralOf(second, context.checker) ? second : undefined;
}

function hasUnknownPrototype(options: ObjectLiteralExpression): boolean {
  return options.properties.some(
    (property) =>
      ts.isPropertyAssignment(property) &&
      !ts.isComputedPropertyName(property.name) &&
      staticPropertyName(property.name) === '__proto__' &&
      stripExpression(property.initializer).kind !== ts.SyntaxKind.NullKeyword,
  );
}

function bindingOf(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  const symbol = checker.getSymbolAtLocation(identifier);
  return symbol?.valueDeclaration ?? symbol?.declarations?.[0];
}

function mayPrecede(other: Node, use: Node): boolean {
  if (other.end <= use.pos || ts.findAncestor(other, ts.isFunctionLike) !== ts.findAncestor(use, ts.isFunctionLike))
    return true;
  // A write later in the loop can reach the use on a subsequent iteration.
  for (let parent = use.parent; parent && !ts.isFunctionLike(parent); parent = parent.parent) {
    if (ts.isIterationStatement(parent, false) && parent.pos <= other.pos && other.end <= parent.end) return true;
  }
  return false;
}

function bindingWasAssigned(declaration: Node, use: Node, context: SecurityRuleContext): boolean {
  return assignmentsTo(declaration, context.sourceFile, context.checker).some((assignment) =>
    mayPrecede(assignment, use),
  );
}

function referenceWasWritten(reference: Expression, context: SecurityRuleContext): boolean {
  if (ts.isIdentifier(reference)) {
    const declaration = bindingOf(reference, context.checker);
    return declaration !== undefined && bindingWasAssigned(declaration, reference, context);
  }
  if (!ts.isPropertyAccessExpression(reference) && !ts.isElementAccessExpression(reference)) return false;
  const receiver = stripExpression(reference.expression);
  if (!ts.isIdentifier(receiver)) return false;
  const declaration = bindingOf(receiver, context.checker);
  if (!declaration) return false;
  const member = staticMemberName(reference);
  return (
    bindingWasAssigned(declaration, reference, context) ||
    fieldWritesTo(declaration, context.sourceFile, context.checker).some(
      ({ path: fields, assignment }) =>
        fields.length === 1 && (fields[0] === member || fields[0] === undefined) && mayPrecede(assignment, reference),
    )
  );
}

function optionAliases(context: SecurityRuleContext): Map<Node, Node[]> {
  const cached = optionAliasIndexes.get(context);
  if (cached) return cached;
  const aliases = new Map<Node, Node[]>();
  // When the object gains another binding, its literal initializer no longer proves its schema.
  function visit(node: Node): void {
    const value = ts.isVariableDeclaration(node)
      ? node.initializer
      : ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken
        ? node.right
        : undefined;
    const reference = stripExpression(value);
    const declaration = reference && ts.isIdentifier(reference) ? bindingOf(reference, context.checker) : undefined;
    if (declaration) {
      const uses = aliases.get(declaration) ?? [];
      uses.push(node);
      aliases.set(declaration, uses);
    }
    ts.forEachChild(node, visit);
  }
  visit(context.sourceFile);
  optionAliasIndexes.set(context, aliases);
  return aliases;
}

function uncertainOptions(option: Identifier, call: CallExpression, context: SecurityRuleContext): boolean {
  if (fieldWritesOf(option, context.checker).length) return true;
  const declaration = bindingOf(option, context.checker);
  return Boolean(
    declaration &&
    optionAliases(context)
      .get(declaration)
      ?.some((alias) => mayPrecede(alias, call)),
  );
}

function schemaOption(
  call: CallExpression,
  name: string,
  context: SecurityRuleContext,
): ObjectLiteralElementLike | 'unknown' | undefined {
  const args = positionalArguments(call.arguments);
  if (args.some((node) => ts.isSpreadElement(node))) return 'unknown';
  const option = optionsArgument(args, name, context);
  // A dynamic second argument to loadAll may be an iterator or options. It cannot prove a default.
  const second = stripExpression(args[1]);
  if (!option && second && !ts.isArrowFunction(second) && !ts.isFunctionExpression(second)) return 'unknown';
  if (!option) return;
  const options = objectLiteralOf(option, context.checker);
  if (!options) return 'unknown';
  if (ts.isIdentifier(option) && uncertainOptions(option, call, context)) return 'unknown';
  const schema = effectiveProperty(options, 'schema', { guardSpreadGetters: true });
  if (!schema && hasUnknownPrototype(options)) return 'unknown';
  return schema;
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const callee = stripExpression(call.expression);
  if (ts.isPropertyAccessExpression(callee) && !loaders.has(callee.name.text)) return;
  const version = installedMajor(context);
  if (version !== 3 && version !== 4) return;
  const binding = context.libraryCall(call);
  const name = calledExport(binding);
  if (binding?.module !== 'js-yaml' || !name || !loaders.has(name)) return;
  if (version === 4 && name.startsWith('safe')) return;
  if (referenceWasWritten(callee, context)) return;
  const schema = schemaOption(call, name, context);
  if (schema === 'unknown') return;
  const value =
    schema &&
    (ts.isPropertyAssignment(schema)
      ? schema.initializer
      : ts.isShorthandPropertyAssignment(schema)
        ? initializerOf(schema.name, context.checker)
        : undefined);
  const unsafe = schema
    ? value && enablesConstructors(value, version, context)
    : version === 3 && (name === 'load' || name === 'loadAll');
  if (!unsafe) return;
  context.report(
    call,
    ruleId,
    'This resolved js-yaml loader enables JavaScript-specific construction. Review the required input schema and keep data-only formats at untrusted boundaries.',
    'The source schema is visible. Whether the input is externally controlled requires review.',
  );
}

export { check };
