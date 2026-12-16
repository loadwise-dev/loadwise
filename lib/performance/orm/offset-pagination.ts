// orm-deep-offset: a list query whose offset comes from request input with no upper bound, or a
// huge literal offset. The database reads and discards every skipped row, so the last pages of a
// big table cost the most.
import { ts } from '../../shared/analysis/compiler.js';
import { prismaModelName } from './prisma.js';
import { listOptionsArgument } from './orm-owners.js';
import { initializerOf, declaredInPackage, decoratorsOf, decoratorCall } from '../schema/ts-helpers.js';
import {
  effectiveProperty,
  referencesOf,
  importedMember,
  staticMemberName,
  resolveImportedBinding,
  isUnshadowedGlobal,
} from '../../shared/analysis/ast-semantics.js';
import { hasTestCaseFileName } from '../../shared/analysis/execution-context.js';
import { sqlCode } from './sql-statement-text.js';
import { enclosingRequestHandler, isRequestHandler } from '../request/request-handlers.js';
import { traceInputs, boundOf, requestInputOf } from '../request/request-inputs.js';
import { hasFunctionBody } from '../analysis/function-kinds.js';
import { libraryOffset, objectionPageSize } from './offset-pagination-libraries.js';
import { cacheWithin } from './scoped-caches.js';
import { SEQUELIZE_PACKAGES } from './sequelize-packages.js';
import type { CallExpression, Expression, Node, ParameterDeclaration, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { InputSource } from '../types/request-input.js';

const RULE_ID = 'orm-deep-offset';
// Past this many skipped rows a page is already slow on a large table.
const MAX_LITERAL_OFFSET = 10000;
const PG_PACKAGES = ['pg', '@types/pg', 'pg-pool', '@types/pg-pool'];
const PG_RECEIVERS = ['Pool', 'Client', 'ClientBase', 'PoolClient'];
const offsetsByChecker = new WeakMap<CheckerAdapter, WeakMap<FunctionWithBody, readonly Expression[]>>();
const OPTIONAL_INTEGER_CAST = String.raw`(?:\s*::\s*(?:int(?:eger|[248])?|bigint|smallint)\b)?`;
// Require a clause boundary so arithmetic on a binding cannot be mistaken for its raw value.
const SQL_OFFSET_PARAMETER = new RegExp(
  String.raw`\boffset(?:\s+\$(\d+)|\s*\(\s*\$(\d+)${OPTIONAL_INTEGER_CAST}\s*\))${OPTIONAL_INTEGER_CAST}` +
    String.raw`(?=\s*(?:$|[);]|(?:rows?|limit|fetch|for)\b))`,
  'gi',
);

// An ORM list call that takes its offset as a named option.
interface OptionSite {
  methods: ReadonlySet<string>;
  option: string;
  isOrm(access: PropertyAccessExpression, context: PerformanceRuleContext): boolean;
}

// A call chain that sets the offset through a method of the same name.
interface ChainSite {
  method: string;
  packages: readonly string[];
}

const OPTION_SITES: OptionSite[] = [
  {
    methods: new Set(['findMany', 'findFirst', 'findFirstOrThrow']),
    option: 'skip',
    isOrm: (access, context) => !!prismaModelName(access.name, context.checker),
  },
  {
    methods: new Set(['find', 'findAndCount']),
    option: 'skip',
    isOrm: (access, context) => declaredInPackage(access, context.checker, ['typeorm']),
  },
  {
    methods: new Set(['findAll', 'findAndCountAll']),
    option: 'offset',
    isOrm: (access, context) => declaredInPackage(access, context.checker, SEQUELIZE_PACKAGES),
  },
];
const CHAIN_SITES: ChainSite[] = [
  { method: 'skip', packages: ['mongoose', 'typeorm', 'mongodb'] },
  {
    method: 'offset',
    packages: ['typeorm', 'drizzle-orm', 'knex', 'kysely', 'objection', '@mikro-orm/knex', '@mikro-orm/sql'],
  },
];

function optionValue(options: Expression | undefined, name: string): Expression | undefined {
  const literal = options && ts.skipOuterExpressions(options);
  if (!literal || !ts.isObjectLiteralExpression(literal)) return;
  const property = effectiveProperty(literal, name, { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  if (ts.isPropertyAssignment(property)) return property.initializer;
}

function pgOffsetValues(
  call: CallExpression,
  access: PropertyAccessExpression,
  context: PerformanceRuleContext,
): Expression[] | undefined {
  const [first, second] = call.arguments;
  const config = first && ts.skipOuterExpressions(first);
  if (!config) return;
  const objectForm = ts.isObjectLiteralExpression(config);
  const text = objectForm ? optionValue(config, 'text') : config;
  const sql = text && ts.skipOuterExpressions(text);
  if (!sql || !ts.isStringLiteralLike(sql) || !/\boffset\b/i.test(sql.text)) return;
  const useConfigValues =
    objectForm && (!second || context.checker.getTypeAtLocation(second).getCallSignatures().length > 0);
  const values = useConfigValues ? optionValue(config, 'values') : second;
  const list = values && ts.skipOuterExpressions(values);
  if (!list || !ts.isArrayLiteralExpression(list)) return;
  if (!context.isPackageType(access.expression, PG_PACKAGES, PG_RECEIVERS)) return;
  // Only a spread up to the placeholder can change which argument is bound there.
  const spread = list.elements.findIndex(ts.isSpreadElement);
  const offsets = new Set<Expression>();
  for (const parameter of sqlCode(sql.text).matchAll(SQL_OFFSET_PARAMETER)) {
    const index = Number(parameter[1] ?? parameter[2]) - 1;
    const binding = list.elements[index];
    if (binding && (spread < 0 || index < spread) && !ts.isOmittedExpression(binding)) offsets.add(binding);
  }
  if (offsets.size) return [...offsets];
}

// A SQL statement can page both a subquery and its outer result.
function offsetValues(call: CallExpression, context: PerformanceRuleContext): Expression[] | undefined {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access)) return;
  const value = ormOffsetValue(call, access, context);
  if (value) return [value];
  if (access.name.text === 'query') return pgOffsetValues(call, access, context);
}

function ormOffsetValue(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const fromLibrary = libraryOffset(call, access, context);
  if (fromLibrary)
    return 'value' in fromLibrary ? fromLibrary.value : optionValue(fromLibrary.options, fromLibrary.option);
  const method = access.name.text;
  const chainSite = CHAIN_SITES.find((site) => site.method === method);
  if (chainSite && declaredInPackage(access, context.checker, chainSite.packages)) return call.arguments[0];
  const optionSite = OPTION_SITES.find((site) => site.methods.has(method));
  if (optionSite?.isOrm(access, context))
    return optionValue(listOptionsArgument(call, access.name, context.checker), optionSite.option);
}

function calleeText(call: CallExpression): string {
  return ts.skipOuterExpressions(call.expression).getText();
}

function statusesOf(sources: readonly InputSource[], scope: FunctionWithBody, context: PerformanceRuleContext) {
  return sources.map((source) => boundOf(source, scope, context));
}

const SKIPPED_ROWS =
  'the database reads and discards every skipped row, so deep pages get slower the bigger the table grows. Cap the page or offset (`Math.min`, a `max` on the schema field) or page with a keyset cursor (`where id > lastId order by id limit n`, or Prisma `cursor`). Ignore if the table is small by construction.';

function inputMessage(label: string): string {
  return `${label} comes from request input with no upper bound, so ${SKIPPED_ROWS}`;
}

function literalMessage(label: string, offset: number, maxOffset: number): string {
  return `${label} is ${offset}, above ${maxOffset}, so ${SKIPPED_ROWS}`;
}

function offsetLabel(access: PropertyAccessExpression): string {
  return `The offset of ${access.name.text}()`;
}

function literalOffset(value: Expression, context: PerformanceRuleContext): number | undefined {
  let raw = ts.skipOuterExpressions(value);
  if (ts.isIdentifier(raw) && ts.isShorthandPropertyAssignment(raw.parent)) {
    const target = context.checker.getShorthandAssignmentValueSymbol(raw.parent)?.valueDeclaration;
    if (!target || !ts.isVariableDeclaration(target) || !ts.isIdentifier(target.name)) return;
    raw = target.name;
  }
  const literal = ts.isIdentifier(raw) ? initializerOf(raw, context.checker) : raw;
  return literal && ts.isNumericLiteral(literal) ? Number(literal.text) : undefined;
}

function checkHandlerOffset(
  reportNode: Node,
  label: string,
  value: Expression | Expression[],
  handler: FunctionWithBody,
  context: PerformanceRuleContext,
): void {
  const input = requestInputOf(handler);
  const sources = Array.isArray(value)
    ? value.flatMap((offset) => traceInputs(offset, handler, input))
    : traceInputs(value, handler, input);
  const statuses = statusesOf(sources, handler, context);
  if (statuses.includes('unbounded')) return context.report(reportNode, RULE_ID, inputMessage(label));
  if (!statuses.includes('unknown')) return;
  const reason = 'The request value is validated by a schema whose limit on this field could not be read.';
  context.report(reportNode, RULE_ID, inputMessage(label), reason);
}

function isProjectFunction(declaration: FunctionWithBody): boolean {
  const file = declaration.getSourceFile();
  return !file.isDeclarationFile && !/[\\/]node_modules[\\/]/.test(file.fileName) && !isRequestHandler(declaration);
}

// Memoized per method, which every handler calling it would otherwise walk again.
function offsetsIn(method: FunctionWithBody, context: PerformanceRuleContext): readonly Expression[] {
  const cache = cacheWithin(offsetsByChecker, context.checker);
  const known = cache.get(method);
  if (known) return known;
  const found: Expression[] = [];
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) {
      const values = offsetValues(node, context);
      for (const value of values ?? []) found.push(value);
    }
    if (!ts.isFunctionLike(node) || node === method) ts.forEachChild(node, visit);
  })(method);
  cache.set(method, found);
  return found;
}

// Only known numeric validation and metadata decorators. A custom validator,
// inherited field or transform may enforce a ceiling outside the visible body.
function lowerBoundOnly(field: Node, checker: CheckerAdapter): boolean {
  if (
    !ts.isPropertyDeclaration(field) ||
    field.parent.heritageClauses?.length ||
    field.type?.kind !== ts.SyntaxKind.NumberKeyword
  )
    return false;
  let minimum = false;
  for (const decorator of decoratorsOf(field)) {
    const call = decoratorCall(decorator);
    const binding = call && resolveImportedBinding(call.callee, checker);
    if (!call || !binding) return false;
    if (binding.module === 'class-validator') {
      if (binding.exported === 'Min') minimum = true;
      else if (binding.exported !== 'IsInt' && binding.exported !== 'IsOptional') return false;
    } else if (binding.module === 'class-transformer' && binding.exported === 'Type') {
      const [factory] = call.args;
      if (
        call.args.length !== 1 ||
        !ts.isArrowFunction(factory) ||
        !isUnshadowedGlobal(factory.body, 'Number', checker)
      )
        return false;
    } else if (
      !(binding.module === '@nestjs/swagger' && binding.exported === 'ApiPropertyOptional') &&
      !(binding.module === '@nestjs/graphql' && binding.exported === 'Field')
    )
      return false;
  }
  return minimum;
}

function writeTarget(node: Node): Expression | undefined {
  if (ts.isBinaryExpression(node) && ts.isAssignmentOperator(node.operatorToken.kind))
    return ts.skipOuterExpressions(node.left);
  if (
    (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
    (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
  )
    return ts.skipOuterExpressions(node.operand);
}

// Read-only tracing and authentication interceptors must not hide uncapped offsets.
function writesQuery(interceptor: Expression, checker: CheckerAdapter): boolean {
  const value = initializerOf(interceptor, checker) ?? interceptor;
  const implementation = ts.isNewExpression(value) ? initializerOf(value.expression, checker) : value;
  function queryObject(target: Expression): boolean {
    if (staticMemberName(target) === 'query') return true;
    if (!ts.isIdentifier(target)) return false;
    const declaration = checker.getSymbolAtLocation(target)?.valueDeclaration;
    if (declaration && ts.isBindingElement(declaration)) {
      const key = declaration.propertyName ?? declaration.name;
      return ts.isIdentifier(key) && key.text === 'query';
    }
    const initializer = declaration && ts.isVariableDeclaration(declaration) && declaration.initializer;
    return !!initializer && staticMemberName(initializer) === 'query';
  }
  function requestObject(target: Expression): boolean {
    const declaration = ts.isIdentifier(target) && checker.getSymbolAtLocation(target)?.valueDeclaration;
    const value = declaration && ts.isVariableDeclaration(declaration) ? declaration.initializer : target;
    return !!value && ts.isCallExpression(value) && staticMemberName(value.expression) === 'getRequest';
  }
  function assignsQuery(call: CallExpression): boolean {
    const callee = call.expression;
    if (
      (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) ||
      staticMemberName(callee) !== 'assign' ||
      !isUnshadowedGlobal(callee.expression, 'Object', checker) ||
      call.arguments.length < 2
    )
      return false;
    const target = ts.skipOuterExpressions(call.arguments[0]);
    return (
      queryObject(target) ||
      (requestObject(target) && call.arguments.slice(1).some((source) => !!optionValue(source, 'query')))
    );
  }
  function visit(node: Node): boolean {
    if (ts.isCallExpression(node) && assignsQuery(node)) return true;
    const target = writeTarget(node);
    if (
      target &&
      (staticMemberName(target) === 'query' ||
        ((ts.isPropertyAccessExpression(target) || ts.isElementAccessExpression(target)) &&
          queryObject(target.expression)))
    )
      return true;
    return !!ts.forEachChild(node, visit);
  }
  return !!implementation && visit(implementation);
}

const globalQueryTransforms = new WeakMap<PerformanceRuleContext['program'], boolean>();

// A global pipe may clamp or replace the query before it reaches the handler.
function hasGlobalQueryTransform({ program, checker }: PerformanceRuleContext): boolean {
  const cached = globalQueryTransforms.get(program);
  if (cached !== undefined) return cached;
  function validationPipe(pipe: Expression, useClass = false): boolean {
    const value = ts.skipOuterExpressions(pipe);
    const target = useClass ? value : ts.isNewExpression(value) && value.expression;
    const binding = target && importedMember(target, checker);
    return !!binding && binding.module === '@nestjs/common' && binding.exported === 'ValidationPipe';
  }
  function transformsQuery(provider: Expression): boolean {
    const entry = initializerOf(provider, checker) ?? provider;
    if (!ts.isObjectLiteralExpression(entry)) return false;
    const token = optionValue(entry, 'provide');
    if (!token) return false;
    const binding = importedMember(token, checker);
    const name = binding?.module === '@nestjs/core' ? binding.exported : ts.isStringLiteralLike(token) && token.text;
    const implementation = optionValue(entry, 'useClass');
    const instance = optionValue(entry, 'useValue');
    if (name === 'APP_PIPE')
      return implementation ? !validationPipe(implementation, true) : !instance || !validationPipe(instance);
    const interceptor = implementation ?? instance;
    return name === 'APP_INTERCEPTOR' && !!interceptor && writesQuery(interceptor, checker);
  }
  function moduleTransformsQuery(call: CallExpression): boolean {
    const binding = importedMember(call.expression, checker);
    if (binding?.module !== '@nestjs/common' || binding.exported !== 'Module') return false;
    const providers = optionValue(call.arguments[0], 'providers');
    const list = providers && (initializerOf(providers, checker) ?? providers);
    return !!list && ts.isArrayLiteralExpression(list) && list.elements.some(transformsQuery);
  }
  function visit(node: Node): boolean {
    if (ts.isCallExpression(node)) {
      const method = staticMemberName(node.expression);
      if (method === 'useGlobalPipes' && node.arguments.some((pipe) => !validationPipe(pipe))) return true;
      if (method === 'useGlobalInterceptors' && node.arguments.some((value) => writesQuery(value, checker)))
        return true;
      if (ts.isDecorator(node.parent) && moduleTransformsQuery(node)) return true;
    }
    return !!ts.forEachChild(node, visit);
  }
  const files = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  const result = files.some(
    (file) =>
      !file.isDeclarationFile &&
      !/[\\/]node_modules[\\/]/i.test(file.fileName) &&
      !hasTestCaseFileName(file.fileName) &&
      (file.text.includes('useGlobalPipes') ||
        file.text.includes('useGlobalInterceptors') ||
        file.text.includes('providers')) &&
      visit(file),
  );
  globalQueryTransforms.set(program, result);
  return result;
}

function directQueryOffset(
  argument: Expression,
  value: Expression,
  parameter: ParameterDeclaration,
  handler: FunctionWithBody,
  checker: CheckerAdapter,
): boolean {
  const method = parameter.parent;
  if (
    !hasFunctionBody(method) ||
    !ts.isIdentifier(argument) ||
    !ts.isIdentifier(parameter.name) ||
    parameter.initializer ||
    parameter.dotDotDotToken
  )
    return false;
  const input = checker.getSymbolAtLocation(argument)?.valueDeclaration;
  if (
    !input ||
    !ts.isParameter(input) ||
    input.parent !== handler ||
    !ts.isIdentifier(input.name) ||
    referencesOf(input.name, handler.body, checker).length !== 1
  )
    return false;
  const decorators = decoratorsOf(input);
  const query = decorators.length === 1 && decoratorCall(decorators[0]);
  const binding = query && resolveImportedBinding(query.callee, checker);
  if (!query || !binding || binding.module !== '@nestjs/common' || binding.exported !== 'Query') return false;
  if (
    [handler, handler.parent].some((owner) =>
      decoratorsOf(owner).some((decorator) => {
        const call = decorator.expression;
        if (!ts.isCallExpression(call)) return false;
        const binding = importedMember(call.expression, checker);
        if (binding?.module !== '@nestjs/common')
          return ts.isIdentifier(call.expression) && call.expression.text === 'UsePipes';
        return (
          binding.exported === 'UsePipes' ||
          (binding.exported === 'UseInterceptors' && call.arguments.some((value) => writesQuery(value, checker)))
        );
      }),
    )
  )
    return false;
  const uses = referencesOf(parameter.name, method.body, checker);
  if (query.args.length === 2 && ts.isStringLiteralLike(query.args[0])) {
    const argumentPipe = ts.skipOuterExpressions(query.args[1]);
    const pipe = importedMember(ts.isNewExpression(argumentPipe) ? argumentPipe.expression : argumentPipe, checker);
    return (
      pipe?.module === '@nestjs/common' && pipe.exported === 'ParseIntPipe' && uses.length === 1 && uses[0] === value
    );
  }
  if (
    query.args.length ||
    !ts.isPropertyAccessExpression(value) ||
    !ts.isIdentifier(value.expression) ||
    !uses.includes(value.expression)
  )
    return false;
  const property = checker.getPropertyOfType(checker.getTypeAtLocation(argument), value.name.text)?.valueDeclaration;
  if (
    !property ||
    property !== checker.getSymbolAtLocation(value.name)?.valueDeclaration ||
    !lowerBoundOnly(property, checker)
  )
    return false;
  // Allow the other pagination field in the same options object, never a call
  // that could mutate, validate or replace the incoming DTO.
  return uses.every((ref) => {
    if (ref === value.expression) return true;
    const access = ref.parent;
    return (
      ts.isPropertyAccessExpression(access) &&
      access.expression === ref &&
      access.name.text !== value.name.text &&
      ts.isPropertyAssignment(access.parent) &&
      access.parent.initializer === access &&
      access.parent.parent === value.parent.parent
    );
  });
}

// One hop: a service method that pages by an offset taken from its parameters, called with request
// input.
function checkOneHop(call: CallExpression, handler: FunctionWithBody, context: PerformanceRuleContext): void {
  const method = context.checker.getResolvedSignature(call)?.declaration;
  if (!method || !hasFunctionBody(method) || !isProjectFunction(method)) return;
  const parameterInput = (parameter: ParameterDeclaration): { parameterIndex: number; schema?: Expression } => ({
    parameterIndex: method.parameters.indexOf(parameter),
  });
  for (const value of offsetsIn(method, context)) {
    const methodSources = traceInputs(value, method, parameterInput);
    const open = methodSources.filter((source) => boundOf(source, method, context) !== 'bounded');
    for (const source of open) {
      // `traceInputs` keeps what `parameterInput` returned beside each source.
      if (!('parameterIndex' in source) || typeof source.parameterIndex !== 'number') continue;
      const argument = call.arguments[source.parameterIndex];
      if (!argument) continue;
      const requestSources = traceInputs(argument, handler, requestInputOf(handler)).map((input) => ({
        ...input,
        name: source.name,
      }));
      if (!statusesOf(requestSources, handler, context).includes('unbounded')) continue;
      const message = `The offset applied by ${calleeText(call)}() comes from request input without a visible upper bound along this call path. Check whether upstream middleware, guards or transforms enforce a maximum. Without a cap, ${SKIPPED_ROWS}`;
      if (
        !call.arguments.slice(0, source.parameterIndex).some(ts.isSpreadElement) &&
        directQueryOffset(argument, value, method.parameters[source.parameterIndex], handler, context.checker) &&
        !hasGlobalQueryTransform(context)
      )
        return context.report(call, RULE_ID, message);
      const reason =
        'The offset is applied in a service method this request handler calls, so a limit applied inside it or by the caller could not be ruled out.';
      return context.report(call, RULE_ID, message, reason);
    }
  }
}

function check(call: CallExpression, context: PerformanceRuleContext): void {
  const access = call.expression;
  const values = offsetValues(call, context);
  const handler = enclosingRequestHandler(call);
  if (!values || !ts.isPropertyAccessExpression(access)) return handler && checkOneHop(call, handler, context);
  for (const value of values) {
    const literal = literalOffset(value, context);
    if (literal === undefined) continue;
    const page = access.name.text === 'page';
    const size = page ? objectionPageSize(call, access, context) : undefined;
    if (page && !size) continue;
    const literalSize = size ? literalOffset(size, context) : 1;
    if (literalSize === undefined) {
      if (size && handler && literal > 0)
        return checkHandlerOffset(access.name, offsetLabel(access), size, handler, context);
      continue;
    }
    const offset = literal * literalSize;
    const configuredMax = context.ruleOptions?.(RULE_ID)?.maxOffset;
    const maxOffset = typeof configuredMax === 'number' ? configuredMax : MAX_LITERAL_OFFSET;
    if (offset > maxOffset)
      return context.report(access.name, RULE_ID, literalMessage(offsetLabel(access), offset, maxOffset));
  }
  if (handler) checkHandlerOffset(access.name, offsetLabel(access), values, handler, context);
}

export { check, checkHandlerOffset };
