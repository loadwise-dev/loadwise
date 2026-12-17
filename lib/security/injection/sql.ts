// The SQL-text rules share one detector. The text argument is assembled here (a template, a `+`
// concatenation, or a local variable built from them) and some runtime part is neither a constant
// fragment (`analyzeFragment`), a number-like value, nor an identifier validated against an
// allowlist or closed regex; or the whole argument is request data. A part traced to the request
// makes the finding default. Assembled text with no traced part is
// contextual: it is usually an internal identifier or a placeholder list, and only a reader can
// tell.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { declaredPropertyTypeImport, importedFrom } from '../bindings.js';
import { sourceSuffix, reportTraced, methodName, calledExport, createdBy } from './shared.js';
import { libraryMessages, librarySqlMethods, libraryTextTargets } from './sql-libraries.js';
import type { SqlTextTarget } from './sql-libraries.js';
import { isMysqlFactory, isMysqlModule } from './mysql-clients.js';
import {
  hasModule,
  isBuiltInArrayReceiver,
  isPlaceholderList,
  isSequelizeInstance,
  localValues,
  maxVariableDepth,
  receiverOf,
  sequelizeModules,
  unresolvedParts,
} from './sql-fixed-text.js';
import type {
  Block,
  CallExpression,
  Expression,
  NewExpression,
  Node,
  ParameterDeclaration,
  VariableDeclaration,
} from 'typescript';
import type { LibraryCall, SecurityRuleContext, Trace } from '../../shared/types.js';

const untracedReason =
  'No request value was traced into this SQL text; confirm every runtime part is a fixed or allowlisted fragment.';
const inlinedBindingsReason =
  "A Knex builder's `toQuery()` or `toString()` inlines its bound values into this SQL text and no request value was traced into them; confirm they are fixed, or pass `toSQL()`'s sql and bindings separately.";

const prismaUnsafeMethods = new Set(['$queryRawUnsafe', '$executeRawUnsafe']);
const typeormBuilderMethods = new Set([
  'where',
  'andWhere',
  'orWhere',
  'having',
  'andHaving',
  'orHaving',
  'orderBy',
  'addOrderBy',
  'groupBy',
  'addGroupBy',
  'select',
  'addSelect',
]);
// Join methods take the joined relation first and the join condition third.
const typeormJoinMethods = new Set([
  'leftJoin',
  'leftJoinAndSelect',
  'innerJoin',
  'innerJoinAndSelect',
  'leftJoinAndMapOne',
  'leftJoinAndMapMany',
  'innerJoinAndMapOne',
  'innerJoinAndMapMany',
]);
const knexRawMethods = new Set([
  'whereRaw',
  'andWhereRaw',
  'orWhereRaw',
  'havingRaw',
  'orHavingRaw',
  'orderByRaw',
  'groupByRaw',
  'joinRaw',
  'fromRaw',
]);
const allSqlMethods = new Set([
  ...prismaUnsafeMethods,
  'raw',
  ...typeormBuilderMethods,
  ...typeormJoinMethods,
  ...knexRawMethods,
  'query',
  'execute',
  'literal',
  ...librarySqlMethods,
]);

const messages: Record<string, (suffix: string) => string> = {
  'prisma-raw-unsafe-dynamic': (suffix) =>
    `This raw Prisma query builds SQL text from a runtime value${suffix}, which allows SQL injection. Use the tagged form \`$queryRaw\`...\${value}\`\` so values are bound, and choose identifiers from a fixed allowlist.`,
  'typeorm-dynamic-query-text': (suffix) =>
    `This TypeORM query builds SQL text from a runtime value${suffix}. Write \`:name\` in the text and pass \`{ name: value }\`; pick column names and sort directions from a fixed allowlist.`,
  'knex-raw-dynamic-text': (suffix) =>
    `This Knex raw fragment builds SQL text from a runtime value${suffix}. Use \`?\` for values and \`??\` for identifiers with a bindings array.`,
  'mysql-dynamic-query-text': (suffix) =>
    `This MySQL query builds SQL text from a runtime value${suffix}. Use \`?\` placeholders with a values array; choose identifiers from a fixed allowlist.`,
  'sequelize-dynamic-query-text': (suffix) =>
    `This Sequelize query builds SQL text from a runtime value${suffix}. Use \`replacements\` or \`bind\` instead of interpolation.`,
  'drizzle-sql-raw-dynamic': (suffix) =>
    `\`sql.raw\` inserts this runtime value${suffix} into the query unescaped. Use the \`sql\` template tag for values and \`sql.identifier()\` with an allowlist for names.`,
  ...libraryMessages,
};

// Bounded fill can leave original entries in the joined text, even with a fixed replacement.
function partialFillTrace(part: Expression, context: SecurityRuleContext) {
  const value = ts.skipOuterExpressions(part);
  const list = ts.isCallExpression(value) && methodName(value) === 'join' ? receiverOf(value) : value;
  const fill = list && ts.skipOuterExpressions(list);
  if (!fill || !ts.isCallExpression(fill) || methodName(fill) !== 'fill' || fill.arguments.length < 2) return;
  const input = receiverOf(fill);
  if (input && isBuiltInArrayReceiver(fill, context)) return context.taint.trace(input, 'sql');
}

// A Knex instance: built by the `knex(...)` factory, a property typed `Knex`, or an untyped `<base>.knex`.
function isKnexInstance(receiver: Expression, context: SecurityRuleContext): boolean {
  if (createdBy(receiver, (created) => isKnexFactory(created, context), context.checker)) return true;
  const declared = declaredPropertyTypeImport(receiver, context.checker);
  return (declared?.module === 'knex' && declared.exported === 'Knex') || isUntypedKnexMember(receiver, context);
}

// What a Knex builder expression is known to carry. `arguments` are the values its calls bind, which
// `toQuery()` inlines. `fromKnex` records that some value reaching it started at Knex; `everyValueKnex`
// that every value reaching it did, which is what makes its compiled `toSQL()` text trustworthy.
interface KnexBuilderEvidence {
  arguments: Expression[];
  fromKnex: boolean;
  everyValueKnex: boolean;
}

const knexEvidenceCache = new WeakMap<Node, KnexBuilderEvidence | undefined>();
const knexMutationCache = new WeakMap<Node, Expression[]>();

// The arguments of every call chained onto a use of `declaration`, as in a standalone
// `query.where('id', id)`: Knex builders mutate in place, so such a call binds values without a
// reassignment. A `clone()` starts a separate builder, so the calls after it are not collected.
function knexMutationArguments(declaration: VariableDeclaration, context: SecurityRuleContext): Expression[] {
  const cached = knexMutationCache.get(declaration);
  if (cached) return cached;
  const symbol = context.checker.getSymbolAtLocation(declaration.name);
  const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  const collected: Expression[] = [];
  const collectChainedCalls = (reference: Node) => {
    let access = reference.parent;
    while (ts.isPropertyAccessExpression(access) && access.expression === reference) {
      const call = access.parent;
      if (!ts.isCallExpression(call) || call.expression !== access || access.name.text === 'clone') return;
      collected.push(...call.arguments);
      reference = call;
      access = call.parent;
    }
  };
  const visit = (node: Node): void => {
    if (
      ts.isIdentifier(node) &&
      node !== declaration.name &&
      symbol &&
      context.checker.getSymbolAtLocation(node) === symbol
    )
      collectChainedCalls(node);
    ts.forEachChild(node, visit);
  };
  if (scope && symbol) visit(scope);
  knexMutationCache.set(declaration, collected);
  return collected;
}

// The builder a Knex chain (`db('t').where('id', id)`) builds, following a local builder variable
// through its initializer, reassignments and in-place calls; undefined when no value reaching it
// starts at Knex. `resolving` holds the variables being resolved: a write such as
// `query = query.where(...)` extends that same builder, so it is not resolved again.
function knexBuilderEvidence(
  expression: Expression,
  context: SecurityRuleContext,
  resolving: Set<Node>,
): KnexBuilderEvidence | undefined {
  const returnedBuilder = projectReturnedBuilder(expression, context, resolving);
  if (returnedBuilder) return returnedBuilder;
  const collected: Expression[] = [];
  let node = ts.skipOuterExpressions(expression);
  let isKnex = false;
  while (ts.isCallExpression(node) || ts.isPropertyAccessExpression(node)) {
    if (ts.isCallExpression(node)) {
      collected.push(...node.arguments);
      isKnex ||= context.libraryCall(node)?.module === 'knex';
    } else isKnex ||= isKnexInstance(node, context);
    node = ts.skipOuterExpressions(node.expression);
  }
  const declaration = ts.isIdentifier(node) ? context.checker.getSymbolAtLocation(node)?.valueDeclaration : undefined;
  if (declaration && resolving.has(declaration))
    return { arguments: collected, fromKnex: isKnex, everyValueKnex: true };
  // A local builder variable is followed first: its initializer holds the bindings, and a typed
  // builder variable would otherwise already count as a Knex instance with none.
  const values =
    ts.isIdentifier(node) && resolving.size < maxVariableDepth ? localValues(node, context.checker) : undefined;
  if (values && declaration && ts.isVariableDeclaration(declaration)) {
    resolving.add(declaration);
    const alternatives = values.map((value) => knexBuilderEvidence(value, context, resolving));
    resolving.delete(declaration);
    // A value the variable takes from elsewhere does not clear the bindings a Knex-built value carries.
    const built = alternatives.filter((evidence): evidence is KnexBuilderEvidence => evidence !== undefined);
    if (built.some((evidence) => evidence.fromKnex))
      return {
        arguments: [
          ...collected,
          ...built.flatMap((evidence) => evidence.arguments),
          ...knexMutationArguments(declaration, context),
        ],
        fromKnex: true,
        everyValueKnex: built.length === alternatives.length && built.every((evidence) => evidence.everyValueKnex),
      };
  }
  if (isKnex || isKnexInstance(node, context) || isAnnotatedKnexBuilder(node, context))
    return { arguments: collected, fromKnex: true, everyValueKnex: true };
}

// A parameter or variable annotated `Knex.QueryBuilder` with `Knex` imported from `knex`: the
// annotation names the builder even when the package types are not installed. An initializer or a
// write can still put any value behind the annotation (`= {...} as any`), so only a binding that
// takes its value from its caller, unchanged, is trusted.
function isAnnotatedKnexBuilder(node: Expression, context: SecurityRuleContext): boolean {
  if (!ts.isIdentifier(node)) return false;
  const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (!declaration || !(ts.isParameter(declaration) || ts.isVariableDeclaration(declaration))) return false;
  if (declaration.initializer || !ts.isIdentifier(declaration.name) || isWritten(declaration, context)) return false;
  const type = declaration.type;
  if (!type || !ts.isTypeReferenceNode(type) || !ts.isQualifiedName(type.typeName)) return false;
  const { left, right } = type.typeName;
  const namespace = importedFrom(left, context.checker);
  return namespace?.module === 'knex' && namespace.exported === 'Knex' && right.text === 'QueryBuilder';
}

// Whether any assignment, destructuring or update in the binding's scope writes to it.
function isWritten(declaration: ParameterDeclaration | VariableDeclaration, context: SecurityRuleContext): boolean {
  const symbol = context.checker.getSymbolAtLocation(declaration.name);
  const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!symbol || !scope) return true;
  const writes = (node: Node): boolean =>
    (ts.isIdentifier(node) && ts.isAssignmentTarget(node) && context.checker.getSymbolAtLocation(node) === symbol) ||
    (ts.forEachChild(node, (child) => writes(child) || undefined) ?? false);
  return writes(scope);
}

// `applyFilter(knex, query).query`: a project function every return of which hands back a Knex
// builder in that property, as a filter helper returning `{ query: rootQuery }` does.
function projectReturnedBuilder(
  expression: Expression,
  context: SecurityRuleContext,
  resolving: Set<Node>,
): KnexBuilderEvidence | undefined {
  const member = ts.skipOuterExpressions(expression);
  if (!ts.isPropertyAccessExpression(member)) return;
  const call = ts.skipOuterExpressions(member.expression);
  const fn = ts.isCallExpression(call) ? projectFunctionBody(call.expression, context) : undefined;
  if (!fn || resolving.has(fn) || resolving.size >= maxVariableDepth) return;
  const builders = returnedExpressions(fn).map((returned) => returnedProperty(returned, member.name.text));
  if (!builders.length || builders.some((builder) => builder === undefined)) return;
  resolving.add(fn);
  const evidence = builders.map((builder) => builder && knexBuilderEvidence(builder, context, resolving));
  resolving.delete(fn);
  if (!evidence.every((entry) => entry?.fromKnex && entry.everyValueKnex)) return;
  return { arguments: evidence.flatMap((entry) => entry?.arguments ?? []), fromKnex: true, everyValueKnex: true };
}

// The block body of the project function a callee names, followed through an import.
function projectFunctionBody(callee: Expression, context: SecurityRuleContext): Block | undefined {
  const name = ts.skipOuterExpressions(callee);
  if (!ts.isIdentifier(name)) return;
  let symbol = context.checker.getSymbolAtLocation(name);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) symbol = context.checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || declaration.getSourceFile().isDeclarationFile) return;
  return ts.isFunctionDeclaration(declaration) && !declaration.asteriskToken ? declaration.body : undefined;
}

// The values a function body returns, skipping the returns of functions nested inside it.
function returnedExpressions(body: Block): (Expression | undefined)[] {
  const values: (Expression | undefined)[] = [];
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node) || ts.isClassLike(node)) return;
    if (ts.isReturnStatement(node)) values.push(node.expression);
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(body, visit);
  return values;
}

// `query` in `return { query: rootQuery, hasJoins }`; undefined for any other returned shape, including
// a literal whose spread or dynamic key could supply another `query`. A second static key such as
// `['query']` or `'query'` makes the match ambiguous.
function returnedProperty(returned: Expression | undefined, name: string): Expression | undefined {
  const value = returned && ts.skipOuterExpressions(returned);
  if (!value || !ts.isObjectLiteralExpression(value)) return;
  const canHideName = value.properties.some(
    (property) =>
      ts.isSpreadAssignment(property) ||
      (property.name && ts.isComputedPropertyName(property.name) && staticPropertyName(property.name) === undefined),
  );
  if (canHideName) return;
  const matches = value.properties.filter((property) => property.name && staticPropertyName(property.name) === name);
  const [property] = matches;
  return matches.length === 1 && ts.isPropertyAssignment(property) ? property.initializer : undefined;
}

// The evidence for one builder expression, computed once: the tracer and the contextual reason both
// ask for the same builder.
function knexBuilder(expression: Expression, context: SecurityRuleContext): KnexBuilderEvidence | undefined {
  if (knexEvidenceCache.has(expression)) return knexEvidenceCache.get(expression);
  const evidence = knexBuilderEvidence(expression, context, new Set());
  const result = evidence && { ...evidence, arguments: [...new Set(evidence.arguments)] };
  knexEvidenceCache.set(expression, result);
  return result;
}

// `builder.toQuery()` and `builder.toString()` inline the builder's bound values into SQL text, so a
// request value bound with `where('id', value)` reaches the raw text unparameterized.
// The values a Knex builder inlines here, or undefined when the part is not `toQuery()` / `toString()`
// on a Knex builder.
function inlinedBuilderArguments(part: Expression, context: SecurityRuleContext): Expression[] | undefined {
  const value = ts.skipOuterExpressions(part);
  if (!ts.isCallExpression(value) || value.arguments.length) return;
  const method = methodName(value);
  if (method !== 'toQuery' && method !== 'toString') return;
  const builder = receiverOf(value);
  return builder && knexBuilder(builder, context)?.arguments;
}

// `builder.toSQL()` on a Knex builder, the call that compiles it into placeholder text, read directly
// or through a `const compiled = builder.toSQL()` binding. Every value that can reach the builder must
// start at Knex: a single foreign value could supply its own `toSQL()`.
function compiledKnexBuilder(node: Expression | undefined, context: SecurityRuleContext, depth = 0): boolean {
  const value = node && ts.skipOuterExpressions(node);
  if (value && ts.isIdentifier(value) && depth < maxVariableDepth) {
    const declaration = context.checker.getSymbolAtLocation(value)?.valueDeclaration;
    const isStable =
      declaration && ts.isVariableDeclaration(declaration) && hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const);
    return !!isStable && compiledKnexBuilder(declaration.initializer, context, depth + 1);
  }
  if (!value || !ts.isCallExpression(value) || value.arguments.length || methodName(value) !== 'toSQL') return false;
  const builder = receiverOf(value);
  return builder !== undefined && knexBuilder(builder, context)?.everyValueKnex === true;
}

// `const { sql } = builder.toSQL()` or `builder.toSQL().sql`: Knex compiles the builder into text with
// `?` placeholders and returns the bound values separately, so the text itself holds no request value.
function isCompiledBuilderSql(part: Expression, context: SecurityRuleContext): boolean {
  const value = ts.skipOuterExpressions(part);
  if (ts.isPropertyAccessExpression(value))
    return value.name.text === 'sql' && compiledKnexBuilder(value.expression, context);
  if (!ts.isIdentifier(value)) return false;
  const declaration = context.checker.getSymbolAtLocation(value)?.valueDeclaration;
  if (!declaration || !ts.isBindingElement(declaration) || !ts.isObjectBindingPattern(declaration.parent)) return false;
  const key = declaration.propertyName ?? declaration.name;
  const variable = declaration.parent.parent;
  return (
    ts.isIdentifier(key) &&
    key.text === 'sql' &&
    ts.isVariableDeclaration(variable) &&
    hasBitFlag(variable.parent.flags, ts.NodeFlags.Const) &&
    compiledKnexBuilder(variable.initializer, context)
  );
}

function inlinedBindingTrace(part: Expression, context: SecurityRuleContext): Trace | undefined {
  for (const argument of inlinedBuilderArguments(part, context) ?? []) {
    if (ts.isSpreadElement(argument)) continue;
    const trace = context.taint.trace(argument, 'sql');
    if (trace) return trace;
  }
}

function partTrace(part: Expression, context: SecurityRuleContext): Trace | undefined {
  return context.taint.trace(part, 'sql') ?? partialFillTrace(part, context) ?? inlinedBindingTrace(part, context);
}

// { trace } when the SQL text argument is dynamic (trace undefined when no part reaches the
// request), else undefined. `inlinesBindings` marks untraced text that holds a Knex builder's
// inlined values, which the reviewer should check rather than the literal fragments.
function dynamicText(
  argument: Expression,
  call: CallExpression,
  context: SecurityRuleContext,
): { trace: Trace | undefined; inlinesBindings?: boolean } | undefined {
  const assembledParts = unresolvedParts(argument, call, context);
  if (assembledParts === undefined) {
    if (isCompiledBuilderSql(argument, context)) return;
    const trace = partTrace(argument, context);
    if (trace) return { trace };
    return inlinedBuilderArguments(argument, context) ? { trace: undefined, inlinesBindings: true } : undefined;
  }
  const parts = assembledParts.filter((part) => !isCompiledBuilderSql(part, context));
  if (!parts.length) return;
  for (const part of parts) {
    const trace = partTrace(part, context);
    if (trace) return { trace };
  }
  return { trace: undefined, inlinesBindings: parts.some((part) => inlinedBuilderArguments(part, context)) };
}

function checkText(
  argument: Expression | undefined,
  call: CallExpression,
  ruleId: string,
  context: SecurityRuleContext,
) {
  checkTarget({ ruleId, text: argument }, call, context);
}

function checkTarget(
  { ruleId, text: argument, tracedOnly }: SqlTextTarget,
  call: CallExpression,
  context: SecurityRuleContext,
) {
  if (!argument || ts.isSpreadElement(argument)) return;
  const dynamic = dynamicText(argument, call, context);
  if (!dynamic || (tracedOnly && !dynamic.trace)) return;
  const { trace, inlinesBindings } = dynamic;
  reportTraced(
    context,
    argument,
    ruleId,
    messages[ruleId](sourceSuffix(trace)),
    trace,
    trace ? undefined : inlinesBindings ? inlinedBindingsReason : untracedReason,
  );
}

function prismaText(call: CallExpression, method: string): Expression | undefined {
  if (prismaUnsafeMethods.has(method)) return call.arguments[0];
  const receiverExpression = receiverOf(call);
  const receiver = receiverExpression && ts.skipOuterExpressions(receiverExpression);
  if (method === 'raw' && receiver && ts.isIdentifier(receiver) && receiver.text === 'Prisma') return call.arguments[0];
}

// Other ORMs (Strapi, MikroORM) also name a method `createQueryBuilder`: the call must resolve to
// TypeORM, or, when its receiver's type is unknown, the file must import TypeORM.
function isTypeormBuilderCall(call: CallExpression, context: SecurityRuleContext) {
  const library = context.libraryCall(call);
  if (library?.module) return library.module === 'typeorm';
  return call
    .getSourceFile()
    .statements.some(
      (statement) =>
        ts.isImportDeclaration(statement) &&
        ts.isStringLiteral(statement.moduleSpecifier) &&
        statement.moduleSpecifier.text === 'typeorm',
    );
}

// The builder comes from TypeORM's `createQueryBuilder(...)` in the same chain, or through a local
// `const qb = ...`.
function isQueryBuilderChain(expression: Expression, context: SecurityRuleContext, depth = 0): boolean {
  let node = ts.skipOuterExpressions(expression);
  while (node && (ts.isCallExpression(node) || ts.isPropertyAccessExpression(node))) {
    if (ts.isCallExpression(node) && methodName(node) === 'createQueryBuilder')
      return isTypeormBuilderCall(node, context);
    node = ts.skipOuterExpressions(node.expression);
  }
  if (!node || !ts.isIdentifier(node) || depth >= maxVariableDepth) return false;
  const declaration = context.checker.getSymbolAtLocation(node)?.valueDeclaration;
  return (
    !!declaration &&
    ts.isVariableDeclaration(declaration) &&
    !!declaration.initializer &&
    isQueryBuilderChain(declaration.initializer, context, depth + 1)
  );
}

function typeormTexts(
  call: CallExpression,
  method: string,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): (Expression | undefined)[] {
  if (method === 'query' && library?.module === 'typeorm') return [call.arguments[0]];
  const isBuilder = typeormBuilderMethods.has(method);
  if (!isBuilder && !typeormJoinMethods.has(method)) return [];
  const receiver = receiverOf(call);
  const fromBuilder =
    (library?.module === 'typeorm' && (library.exported ?? '').endsWith('QueryBuilder')) ||
    (receiver !== undefined && isQueryBuilderChain(receiver, context));
  if (!fromBuilder) return [];
  if (!isBuilder) return [call.arguments[0], call.arguments[2]];
  const [first] = call.arguments;
  const firstNode = first && ts.skipOuterExpressions(first);
  return firstNode && ts.isArrayLiteralExpression(firstNode) ? [...firstNode.elements] : [first];
}

function isKnexFactory(created: CallExpression | NewExpression, context: SecurityRuleContext) {
  return ts.isCallExpression(created) && context.libraryCall(created)?.module === 'knex';
}

// The native compiler does not carry a statement's JSDoc into `(target = function)`, so a `@param` tag on such a
// function cannot be ruled out there; both engines treat its parameters as annotated.
function isParenthesizedAssignmentValue(fn: Node): boolean {
  const assignment = fn.parent;
  return (
    ts.isBinaryExpression(assignment) &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    assignment.right === fn &&
    ts.isParenthesizedExpression(assignment.parent)
  );
}

// A destructured binding takes its type from the annotation on the enclosing parameter or variable.
function isAnnotated(declaration: Node): boolean {
  let owner: Node = declaration;
  while (ts.isBindingElement(owner) || ts.isObjectBindingPattern(owner) || ts.isArrayBindingPattern(owner))
    owner = owner.parent;
  // An assignment declaration such as `this.db = db` carries its JSDoc on the enclosing statement, where these
  // checks cannot see it; treat it as annotated so an explicit tag is never reported.
  if (!ts.isParameter(owner) && !ts.isVariableDeclaration(owner) && !ts.isPropertyDeclaration(owner)) return true;
  if (ts.isParameter(owner) && isParenthesizedAssignmentValue(owner.parent)) return true;
  if ('type' in owner && owner.type) return true;
  // In JavaScript the annotation is a JSDoc `@type` or `@param {T}` tag, which `owner.type` never holds.
  return (
    !!ts.getJSDocType(owner) ||
    (ts.isParameter(owner) && ts.getJSDocParameterTags(owner).some((tag) => tag.typeExpression))
  );
}

// `<base>.knex.raw(...)` where nothing types `<base>`: an untyped (implicit `any`) dependency such as
// a destructured plain-JS constructor parameter. An explicit annotation, even `any`, keeps it quiet.
function isUntypedKnexMember(receiver: Expression | undefined, context: SecurityRuleContext): boolean {
  // Only parentheses are peeled: an assertion or `!` on the receiver types it explicitly.
  const member = receiver && ts.skipParentheses(receiver, true);
  if (!member || !ts.isPropertyAccessExpression(member) || ts.isOptionalChain(member) || member.name.text !== 'knex')
    return false;
  // Only parentheses are peeled: a type assertion on the base types it explicitly.
  const base = ts.skipParentheses(member.expression, true);
  if (!(context.checker.getTypeAtLocation(base).flags & ts.TypeFlags.Any)) return false;
  if (!ts.isIdentifier(base) && !ts.isPropertyAccessExpression(base)) return false; // no symbol: its annotation cannot be checked
  const baseName = ts.isPropertyAccessExpression(base) ? base.name : base;
  const declarations = context.checker.getSymbolAtLocation(baseName)?.declarations ?? [];
  return declarations.length > 0 && declarations.every((declaration) => !isAnnotated(declaration));
}

function knexText(
  call: CallExpression,
  method: string,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): Expression | undefined {
  if (knexRawMethods.has(method)) return call.arguments[0];
  if (method !== 'raw') return;
  const receiver = receiverOf(call);
  if (library?.module === 'knex' || createdBy(receiver, (created) => isKnexFactory(created, context), context.checker))
    return call.arguments[0];
  if (library?.module) return;
  const declared = declaredPropertyTypeImport(receiver, context.checker);
  if (declared?.module === 'knex' && declared.exported === 'Knex') return call.arguments[0];
  if (isUntypedKnexMember(receiver, context)) return call.arguments[0];
}

function mysqlText(
  call: CallExpression,
  method: string,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): Expression | undefined {
  if (method !== 'query' && method !== 'execute') return;
  const recognised =
    isMysqlModule(library?.module) ||
    createdBy(receiverOf(call), (created) => isMysqlFactory(created, context.libraryCall), context.checker);
  return recognised ? call.arguments[0] : undefined;
}

function sequelizeText(
  call: CallExpression,
  method: string,
  library: LibraryCall | undefined,
  context: SecurityRuleContext,
): Expression | undefined {
  if (method === 'query' && isSequelizeInstance(receiverOf(call), library, context)) return call.arguments[0];
  if (calledExport(library) === 'literal' && hasModule(sequelizeModules, library?.module)) return call.arguments[0];
  const receiverExpression = method === 'literal' ? receiverOf(call) : undefined;
  const receiver = receiverExpression && ts.skipOuterExpressions(receiverExpression);
  if (receiver && ts.isIdentifier(receiver) && /^[sS]equelize$/.test(receiver.text)) return call.arguments[0];
}

function drizzleText(call: CallExpression, method: string, library: LibraryCall | undefined): Expression | undefined {
  if (method === 'raw' && library?.exported === 'sql' && library.module?.startsWith('drizzle-orm'))
    return call.arguments[0];
}

function check(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length) return;
  const method = methodName(call);
  if (method !== undefined && !allSqlMethods.has(method)) return;
  const library = context.libraryCall(call);
  const prisma = method && prismaText(call, method);
  if (prisma) return checkText(prisma, call, 'prisma-raw-unsafe-dynamic', context);
  if (!method && calledExport(library) === 'literal' && hasModule(sequelizeModules, library?.module))
    return checkText(call.arguments[0], call, 'sequelize-dynamic-query-text', context);
  const targets = libraryTextTargets(call, method, library, context);
  if (targets.length) {
    for (const target of targets) checkTarget(target, call, context);
    return;
  }
  if (!method) return;
  const drizzle = drizzleText(call, method, library);
  if (drizzle) return checkText(drizzle, call, 'drizzle-sql-raw-dynamic', context);
  const knex = knexText(call, method, library, context);
  if (knex) return checkText(knex, call, 'knex-raw-dynamic-text', context);
  const typeorm = typeormTexts(call, method, library, context);
  if (typeorm.length) {
    for (const text of typeorm) checkText(text, call, 'typeorm-dynamic-query-text', context);
    return;
  }
  const mysql = mysqlText(call, method, library, context);
  if (mysql) return checkText(mysql, call, 'mysql-dynamic-query-text', context);
  const sequelize = sequelizeText(call, method, library, context);
  if (sequelize) checkText(sequelize, call, 'sequelize-dynamic-query-text', context);
}

export { check, isPlaceholderList };
