// Request-input tracing shared by the page-size and offset rules: walks a computed value back to
// the request fields it reads and decides whether a cap is visible.
import { ts } from '../engine/compiler.js';
import { initializerOf, propertyName, resolvedSymbol, symbolDeclarations } from '../schema/ts-helpers.js';
import { isFunctionLikeDeclaration, parameterName } from './request-handlers.js';
import { mayChangeBefore, writtenBindings } from '../collections/collection-bindings.js';
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import {
  effectiveProperty,
  referencesOf,
  resolveImportedBinding,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { bindingScopeOf } from '../../security/lexical-declaration.js';
import { inputPath, isInputRead, inputKey, isFrameworkRequestInput } from './request-input-frameworks.js';
import type {
  BinaryExpression,
  BindingElement,
  BindingName,
  BindingPattern,
  CallExpression,
  Expression,
  Identifier,
  Node,
  OmittedExpression,
  ParameterDeclaration,
  PropertyAccessExpression,
  Statement,
  VariableDeclaration,
} from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';
import type { InputSource, InputSourceOf } from '../types/request-input.js';

/** Whether a schema text caps a field, and whether the schema names the field at all. */
interface SchemaFieldInfo {
  capped: boolean;
  named: boolean;
}

type BoundStatus = 'bounded' | 'unbounded' | 'unknown';

const MAX_ALIAS_DEPTH = 4;
const MAX_SCHEMA_DEPTH = 3;
const MAX_TRPC_INITIALIZER_STEPS = 2;
// A comparison against a literal this small is a lower-bound check such as `page < 1`.
const LOWER_BOUND_LITERAL = 1;
const REQUEST_PARAMETER_DECORATORS = new Set(['Query', 'Body', 'Param']);
const REQUEST_INPUT_MEMBERS = new Set(['query', 'body', 'params']);
const TRPC_INPUT = 'input';
const REQUEST_PARAMETER = /^req(?:uest)?$/;
const VALIDATOR_METHODS = new Set(['parse', 'safeParse', 'parseAsync', 'safeParseAsync', 'validate', 'validateSync']);
const VALUE_PRESERVING_FUNCTIONS = new Set(['Number', 'parseInt', 'parseFloat']);
const VALUE_PRESERVING_MATH = new Set(['max', 'floor', 'ceil', 'round', 'trunc', 'abs']);
const CLAMP_NAME = /clamp|Math\.min/i;
// Validation text that caps a numeric field: zod, joi, yup and class-validator.
const MAX_CONSTRAINT = /\.(?:max|lte|lt|maximum|less)\(|@Max\(|\.between\(|@Clamp/;
function isArithmeticOperator(kind: number): boolean {
  return (
    kind === ts.SyntaxKind.PlusToken ||
    kind === ts.SyntaxKind.MinusToken ||
    kind === ts.SyntaxKind.AsteriskToken ||
    kind === ts.SyntaxKind.SlashToken ||
    kind === ts.SyntaxKind.PercentToken ||
    kind === ts.SyntaxKind.BarBarToken ||
    kind === ts.SyntaxKind.QuestionQuestionToken ||
    kind === ts.SyntaxKind.AmpersandAmpersandToken
  );
}
function isUpperBoundOperator(kind: number): boolean {
  return kind === ts.SyntaxKind.GreaterThanToken || kind === ts.SyntaxKind.GreaterThanEqualsToken;
}
function isLowerBoundOperator(kind: number): boolean {
  return kind === ts.SyntaxKind.LessThanToken || kind === ts.SyntaxKind.LessThanEqualsToken;
}

function chainRoot(node: Node) {
  let current = ts.skipOuterExpressions(node);
  while (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)) {
    current = ts.skipOuterExpressions(current.expression);
  }
  return current;
}

function leafName(node: Node): string | undefined {
  const value = ts.skipOuterExpressions(node);
  if (ts.isPropertyAccessExpression(value)) return value.name.text;
  if (ts.isElementAccessExpression(value) && ts.isStringLiteralLike(value.argumentExpression)) {
    return value.argumentExpression.text;
  }
  if (ts.isIdentifier(value)) return value.text;
}

function bindingFieldName(element: BindingElement): string | undefined {
  const name = element.propertyName ?? element.name;
  return ts.isIdentifier(name) ? name.text : undefined;
}

function declaredNames(name: BindingName): Identifier[] {
  if (ts.isIdentifier(name)) return [name];
  const elements: readonly (BindingElement | OmittedExpression)[] = name.elements;
  return elements.flatMap((element) => (ts.isOmittedExpression(element) ? [] : declaredNames(element.name)));
}

function parameterDeclaring(scope: FunctionWithBody, identifier: Identifier): ParameterDeclaration | undefined {
  if (bindingScopeOf(identifier) !== scope) return undefined;
  return scope.parameters.find((parameter) =>
    declaredNames(parameter.name).some((name) => name.text === identifier.text),
  );
}

function localDeclarations(scope: FunctionWithBody, target: Identifier): VariableDeclaration[] {
  const ownerScope = bindingScopeOf(target);
  if (!ownerScope) return [];
  const found: VariableDeclaration[] = [];
  (function visit(node: Node): void {
    if (
      ts.isVariableDeclaration(node) &&
      declaredNames(node.name).some(
        (declared) => declared.text === target.text && bindingScopeOf(declared) === ownerScope,
      )
    ) {
      found.push(node);
    }
    if (node === scope.body || !ts.isFunctionLike(node)) ts.forEachChild(node, visit);
  })(scope.body);
  return found;
}

function bindingElementFor(declaration: VariableDeclaration, name: string): BindingElement | undefined {
  if (ts.isIdentifier(declaration.name)) return;
  return (function find(pattern: BindingPattern): BindingElement | undefined {
    const elements: readonly (BindingElement | OmittedExpression)[] = pattern.elements;
    for (const element of elements) {
      if (ts.isOmittedExpression(element)) continue;
      if (ts.isIdentifier(element.name) && element.name.text === name) return element;
      const nested = ts.isIdentifier(element.name) ? undefined : find(element.name);
      if (nested) return nested;
    }
  })(declaration.name);
}

// A variable that is reassigned through a clamp is bounded wherever it is read.
function isClampedByReassignment(scope: FunctionWithBody, name: string): boolean {
  let clamped = false;
  (function visit(node: Node): void {
    const isAssignment =
      ts.isBinaryExpression(node) &&
      node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isIdentifier(node.left);
    if (isAssignment && node.left.text === name && CLAMP_NAME.test(node.right.getText())) clamped = true;
    ts.forEachChild(node, visit);
  })(scope.body);
  return clamped;
}

// Walks the value an offset is computed from back to the function inputs it reads.
// `sourceOf(parameter, node)` says whether reading `node` off that parameter counts as an input;
// Math.min and clamp calls cut the walk, since what they wrap is bounded.
function traceInputs<Extra extends object = object>(
  value: Node,
  scope: FunctionWithBody,
  sourceOf: InputSourceOf<Extra>,
): (InputSource & Extra)[] {
  const sources: (InputSource & Extra)[] = [];
  function visitReference(
    node: Node,
    depth: number,
    fieldName?: string,
    schema?: Expression,
    tracedNodes: readonly Node[] = [],
  ): void {
    const chain = chainRoot(node);
    const root = ts.isIdentifier(chain) ? chain : inputPath(node)?.root;
    if (!root) return;
    const name = fieldName ?? leafName(node) ?? inputKey(node);
    const nextNodes = [...tracedNodes, node];
    const parameter = parameterDeclaring(scope, root);
    if (parameter) {
      const source = sourceOf(parameter, node);
      if (source) sources.push({ ...source, name, tracedNodes: nextNodes, node, schema: schema ?? source.schema });
      return;
    }
    if (depth >= MAX_ALIAS_DEPTH || isClampedByReassignment(scope, root.text)) return;
    for (const declaration of localDeclarations(scope, root)) {
      if (!declaration.initializer) continue;
      const element = bindingElementFor(declaration, root.text);
      visit(declaration.initializer, depth + 1, element ? bindingFieldName(element) : name, schema, nextNodes);
    }
  }
  function visitCall(
    node: CallExpression,
    depth: number,
    fieldName?: string,
    schema?: Expression,
    tracedNodes: readonly Node[] = [],
  ): void {
    const callee = ts.skipOuterExpressions(node.expression);
    const text = callee.getText();
    if (CLAMP_NAME.test(text)) return;
    const isValidator = ts.isPropertyAccessExpression(callee) && VALIDATOR_METHODS.has(callee.name.text);
    const preservesValue =
      VALUE_PRESERVING_FUNCTIONS.has(text) ||
      (ts.isPropertyAccessExpression(callee) &&
        callee.expression.getText() === 'Math' &&
        VALUE_PRESERVING_MATH.has(callee.name.text));
    if (!isValidator && !preservesValue) return;
    const argumentSchema = isValidator ? callee.expression : schema;
    for (const argument of node.arguments) visit(argument, depth, fieldName, argumentSchema, tracedNodes);
  }
  function visit(
    node: Node,
    depth: number,
    fieldName?: string,
    schema?: Expression,
    tracedNodes: readonly Node[] = [],
  ): void {
    const current = ts.skipOuterExpressions(node);
    const isReference =
      ts.isIdentifier(current) || ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current);
    if (isReference || isInputRead(current)) {
      visitReference(current, depth, fieldName, schema, tracedNodes);
    } else if (ts.isAwaitExpression(current)) {
      visit(current.expression, depth, fieldName, schema, tracedNodes);
    } else if (ts.isCallExpression(current)) {
      visitCall(current, depth, fieldName, schema, tracedNodes);
    } else if (ts.isBinaryExpression(current) && isArithmeticOperator(current.operatorToken.kind)) {
      visit(current.left, depth, fieldName, schema, tracedNodes);
      visit(current.right, depth, fieldName, schema, tracedNodes);
    } else if (ts.isPrefixUnaryExpression(current)) {
      visit(current.operand, depth, fieldName, schema, tracedNodes);
    } else if (ts.isConditionalExpression(current)) {
      visit(current.whenTrue, depth, fieldName, schema, tracedNodes);
      visit(current.whenFalse, depth, fieldName, schema, tracedNodes);
    }
  }
  visit(value, 0);
  return sources;
}

function isLowerBoundLiteral(node: Node): boolean {
  const value = ts.skipOuterExpressions(node);
  return ts.isNumericLiteral(value) && Number(value.text) <= LOWER_BOUND_LITERAL;
}

function isUpperBoundLiteral(node: Node): boolean {
  const value = ts.skipOuterExpressions(node);
  return ts.isNumericLiteral(value) && Number(value.text) > LOWER_BOUND_LITERAL;
}

function terminatesBranch(statement: Statement): boolean {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  if (!ts.isBlock(statement) || !statement.statements.length) return false;
  const last = statement.statements.at(-1);
  return !!last && (ts.isReturnStatement(last) || ts.isThrowStatement(last));
}

function isAllowlistBound(call: CallExpression): boolean {
  const parent = call.parent;
  if (ts.isConditionalExpression(parent) && parent.condition === call) return true;
  if (
    ts.isPrefixUnaryExpression(parent) &&
    parent.operator === ts.SyntaxKind.ExclamationToken &&
    ts.isIfStatement(parent.parent) &&
    parent.parent.expression === parent
  ) {
    return terminatesBranch(parent.parent.thenStatement);
  }
  if (ts.isIfStatement(parent) && parent.expression === call && parent.elseStatement) {
    return terminatesBranch(parent.elseStatement);
  }
  return false;
}

type CheckerSymbol = NonNullable<ReturnType<PerformanceRuleContext['checker']['getSymbolAtLocation']>>;

interface TracedSubjectMatcher {
  localNames: Set<string>;
  localSymbols: Set<CheckerSymbol>;
  memberTexts: Set<string>;
  memberSymbols: Set<CheckerSymbol>;
}

function buildSubjectMatcher(source: InputSource, context: PerformanceRuleContext): TracedSubjectMatcher {
  const localNames = new Set<string>();
  const localSymbols = new Set<CheckerSymbol>();
  const memberTexts = new Set<string>();
  const memberSymbols = new Set<CheckerSymbol>();
  for (const node of source.tracedNodes ?? [source.node]) {
    const current = ts.skipOuterExpressions(node);
    if (ts.isIdentifier(current)) {
      localNames.add(current.text);
      const symbol = context.checker.getSymbolAtLocation(current);
      if (symbol) localSymbols.add(symbol);
      continue;
    }
    if (!ts.isPropertyAccessExpression(current) && !ts.isElementAccessExpression(current)) continue;
    memberTexts.add(current.getText());
    if (!ts.isPropertyAccessExpression(current)) continue;
    const symbol = context.checker.getSymbolAtLocation(current.name);
    if (symbol) memberSymbols.add(symbol);
  }
  return { localNames, localSymbols, memberTexts, memberSymbols };
}

function matchesTracedSubject(node: Node, matcher: TracedSubjectMatcher, context: PerformanceRuleContext): boolean {
  const subject = ts.skipOuterExpressions(node);
  if (ts.isIdentifier(subject)) {
    const symbol = context.checker.getSymbolAtLocation(subject);
    return symbol ? matcher.localSymbols.has(symbol) : matcher.localNames.has(subject.text);
  }
  if (ts.isPropertyAccessExpression(subject)) {
    if (matcher.memberTexts.has(subject.getText())) return true;
    const symbol = context.checker.getSymbolAtLocation(subject.name);
    return !!symbol && matcher.memberSymbols.has(symbol);
  }
  return ts.isElementAccessExpression(subject) && matcher.memberTexts.has(subject.getText());
}

function isNumericAllowlistCheck(node: Node, matcher: TracedSubjectMatcher, context: PerformanceRuleContext): boolean {
  if (!ts.isCallExpression(node) || node.arguments.length !== 1) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'includes') return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (!ts.isArrayLiteralExpression(receiver) || !receiver.elements.length) return false;
  if (!receiver.elements.every((el) => ts.isNumericLiteral(ts.skipOuterExpressions(el)))) return false;
  return isAllowlistBound(node) && matchesTracedSubject(node.arguments[0], matcher, context);
}

function hasUpperBoundComparison(
  node: BinaryExpression,
  matcher: TracedSubjectMatcher,
  context: PerformanceRuleContext,
): boolean {
  const operator = node.operatorToken.kind;
  if (isUpperBoundOperator(operator)) {
    return (
      (matchesTracedSubject(node.left, matcher, context) && !isLowerBoundLiteral(node.right)) ||
      (matchesTracedSubject(node.right, matcher, context) && isUpperBoundLiteral(node.left))
    );
  }
  if (isLowerBoundOperator(operator)) {
    return (
      (matchesTracedSubject(node.right, matcher, context) && !isLowerBoundLiteral(node.left)) ||
      (matchesTracedSubject(node.left, matcher, context) && isUpperBoundLiteral(node.right))
    );
  }
  return false;
}

// `if (page > MAX_PAGE) ...`, `page <= 100`, or `[10, 25, 50].includes(page) ? page : 10`:
// the traced field is compared against an upper limit or allowlist.
function isComparedToUpperLimit(
  scope: FunctionWithBody,
  source: InputSource,
  context: PerformanceRuleContext,
): boolean {
  const matcher = buildSubjectMatcher(source, context);
  if (!matcher.localNames.size && !matcher.memberTexts.size) return false;
  let compared = false;
  (function visit(node: Node): void {
    if (compared) return;
    if (ts.isBinaryExpression(node) && hasUpperBoundComparison(node, matcher, context)) compared = true;
    else if (isNumericAllowlistCheck(node, matcher, context)) compared = true;
    if (node === scope.body || !ts.isFunctionLike(node)) ts.forEachChild(node, visit);
  })(scope.body);
  return compared;
}

function declaresMaxFor(root: Node, name: string | undefined): SchemaFieldInfo {
  let capped = false;
  let named = false;
  (function visit(node: Node): void {
    const isField =
      (ts.isPropertyAssignment(node) || ts.isPropertyDeclaration(node) || ts.isPropertySignature(node)) &&
      propertyName(node) === name;
    if (isField) {
      named = true;
      if (MAX_CONSTRAINT.test(node.getText())) capped = true;
    }
    ts.forEachChild(node, visit);
  })(root);
  return { capped, named };
}

// A schema named by a reference is read from its declaration; an inline schema is read as written.
function schemaDeclarations(schema: Expression, context: PerformanceRuleContext): readonly Node[] {
  const value = ts.skipOuterExpressions(schema);
  if (!ts.isIdentifier(value) && !ts.isPropertyAccessExpression(value)) return [value];
  return symbolDeclarations(value, context.checker);
}

// The declaration of a schema and of the schemas it is built from, such as `base.extend({ ... })`.
function schemaFields(
  schema: Expression,
  name: string | undefined,
  context: PerformanceRuleContext,
  depth: number,
): SchemaFieldInfo[] {
  const fields: SchemaFieldInfo[] = [];
  for (const declaration of schemaDeclarations(schema, context)) {
    fields.push(declaresMaxFor(declaration, name));
    const base =
      ts.isVariableDeclaration(declaration) && declaration.initializer && leftmostReference(declaration.initializer);
    if (base && depth < MAX_SCHEMA_DEPTH) fields.push(...schemaFields(base, name, context, depth + 1));
  }
  return fields;
}

function leftmostReference(expression: Expression): Identifier | undefined {
  let current = ts.skipOuterExpressions(expression);
  while (ts.isCallExpression(current) || ts.isPropertyAccessExpression(current)) {
    current = ts.skipOuterExpressions(current.expression);
  }
  return ts.isIdentifier(current) ? current : undefined;
}

// 'bounded' when a limit is visible, 'unknown' when the input is validated by a schema this scan
// cannot read, otherwise 'unbounded'.
function boundOf(source: InputSource, scope: FunctionWithBody, context: PerformanceRuleContext): BoundStatus {
  if (isComparedToUpperLimit(scope, source, context)) return 'bounded';
  if (declaresMaxFor(source.node.getSourceFile(), source.name).capped) return 'bounded';
  if (ts.isPropertyAccessExpression(source.node)) {
    const declarations = context.checker.getSymbolAtLocation(source.node.name)?.declarations ?? [];
    if (declarations.some((declaration) => MAX_CONSTRAINT.test(declaration.getText()))) return 'bounded';
  }
  if (!source.schema) return 'unbounded';
  const fields = schemaFields(source.schema, source.name, context, 0);
  if (fields.some((field) => field.capped)) return 'bounded';
  return fields.some((field) => field.named) ? 'unbounded' : 'unknown';
}

function hasRequestDecorator(parameter: ParameterDeclaration): boolean {
  return !!parameter.modifiers?.some(
    (modifier) =>
      ts.isDecorator(modifier) &&
      ts.isCallExpression(modifier.expression) &&
      ts.isIdentifier(modifier.expression.expression) &&
      REQUEST_PARAMETER_DECORATORS.has(modifier.expression.expression.text),
  );
}

// `procedure.input(schema).query(({ input }) => ...)`: the schema that validates the resolver's
// input.
function trpcInputSchema(handler: FunctionWithBody): Expression | undefined {
  let node: Expression | undefined = ts.isCallExpression(handler.parent) ? handler.parent.expression : undefined;
  while (node) {
    if (
      ts.isCallExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      node.expression.name.text === 'input'
    ) {
      return node.arguments[0];
    }
    if (!ts.isCallExpression(node) && !ts.isPropertyAccessExpression(node)) return;
    node = node.expression;
  }
}

function memberCall(value: Node | undefined, name: string) {
  if (!value || !ts.isCallExpression(value) || ts.isOptionalChain(value)) return;
  const member = value.expression;
  if (!ts.isPropertyAccessExpression(member) || member.name.text !== name) return;
  return { receiver: member.expression, args: value.arguments };
}

function trpcMiddlewarePreservesInput(
  expression: Expression,
  receiver: Expression,
  context: PerformanceRuleContext,
): boolean {
  const { checker } = context;
  const value = ts.isIdentifier(expression) ? initializerOf(expression, checker) : expression;
  const factory = memberCall(value, 'middleware');
  if (
    factory &&
    (factory.args.length !== 1 ||
      !resolvedSymbol(receiver, checker) ||
      resolvedSymbol(factory.receiver, checker) !== resolvedSymbol(receiver, checker))
  )
    return false;
  const handler = factory?.args[0] ?? value;
  if (!handler || !isFunctionLikeDeclaration(handler) || !handler.body || handler.parameters.length !== 1) return false;
  const parameter = handler.parameters[0].name;
  if (ts.isIdentifier(parameter)) {
    if (ts.isBlock(handler.body)) return false;
    const call = memberCall(handler.body, 'next');
    return (
      !!call && call.args.length === 0 && resolvedSymbol(call.receiver, checker) === resolvedSymbol(parameter, checker)
    );
  }
  if (!ts.isObjectBindingPattern(parameter)) return false;
  const next = parameter.elements.find((element) => bindingFieldName(element) === 'next');
  if (
    !next ||
    !ts.isIdentifier(next.name) ||
    parameter.elements.some(
      (element) =>
        element.dotDotDotToken ||
        element.initializer ||
        !ts.isIdentifier(element.name) ||
        !['ctx', 'next', 'path', 'type', 'signal'].includes(bindingFieldName(element) ?? ''),
    )
  )
    return false;
  const currentContext = parameter.elements.find((element) => bindingFieldName(element) === 'ctx');
  if (
    currentContext &&
    ts.isIdentifier(currentContext.name) &&
    referencesOf(currentContext.name, handler.body, checker).some((reference) => {
      const parent = reference.parent;
      if (ts.isSpreadAssignment(parent)) return false;
      return (
        !ts.isPropertyAccessExpression(parent) ||
        parent.expression !== reference ||
        /^(req|request)$/.test(parent.name.text)
      );
    })
  )
    return false;
  const calls = referencesOf(next.name, handler.body, checker);
  return (
    calls.length > 0 &&
    calls.every((reference) => {
      const call = reference.parent;
      if (!ts.isCallExpression(call) || call.expression !== reference || call.arguments.length > 1) return false;
      const options = call.arguments[0];
      return (
        !options ||
        (ts.isObjectLiteralExpression(options) &&
          options.properties.every((option) => ts.isPropertyAssignment(option) && propertyName(option) === 'ctx'))
      );
    })
  );
}

function isTrpcProcedure(value: Expression, context: PerformanceRuleContext): boolean {
  const { checker } = context;
  const binding = ts.isIdentifier(value) && resolvedSymbol(value, checker)?.valueDeclaration;
  const initial =
    binding && ts.isVariableDeclaration(binding) && isConstDeclaration(binding)
      ? unwrapExpression(binding.initializer)
      : undefined;
  const procedure =
    initial && ts.isPropertyAccessExpression(initial) && initial.name.text === 'procedure'
      ? initial
      : ts.isIdentifier(value)
        ? initializerOf(value, checker)
        : value;
  const middleware = memberCall(procedure, 'use');
  const base = middleware?.receiver ?? procedure;
  if (!base || !ts.isPropertyAccessExpression(base) || base.name.text !== 'procedure') return false;
  if (
    middleware &&
    (middleware.args.length !== 1 || !trpcMiddlewarePreservesInput(middleware.args[0], base.expression, context))
  )
    return false;
  const instance = ts.isIdentifier(base.expression) ? initializerOf(base.expression, checker) : base.expression;
  let initializer = memberCall(instance, 'create')?.receiver;
  for (let step = 0; initializer && step < MAX_TRPC_INITIALIZER_STEPS; step++) {
    const builder = memberCall(initializer, 'context') ?? memberCall(initializer, 'meta');
    if (!builder) break;
    initializer = builder.receiver;
  }
  const factory = initializer && resolveImportedBinding(initializer, checker);
  return factory?.module === '@trpc/server' && factory.exported === 'initTRPC';
}

function zodArgument(value: Node | undefined, name: string, context: PerformanceRuleContext): Expression | undefined {
  const member = memberCall(value, name);
  if (!member || member.args.length !== 1) return;
  const factory = resolveImportedBinding(member.receiver, context.checker);
  if (factory?.module === 'zod' && factory.exported === 'z') return member.args[0];
}

function hasTrpcLengthGuard(collection: Identifier, handler: Node, context: PerformanceRuleContext): boolean {
  const binding = resolvedSymbol(collection, context.checker);
  const lengthOfCollection = (node: Expression) => {
    const value = unwrapExpression(node);
    return (
      ts.isPropertyAccessExpression(value) &&
      value.name.text === 'length' &&
      resolvedSymbol(value.expression, context.checker) === binding
    );
  };
  const finiteLiteral = (node: Expression) => {
    const value = unwrapExpression(node);
    return ts.isNumericLiteral(value) && Number.isFinite(Number(value.text));
  };
  for (let current: Node = collection; current !== handler && current.parent; current = current.parent) {
    const block = current.parent;
    if (ts.isFunctionLike(block)) break;
    if (!ts.isBlock(block)) continue;
    for (const prior of block.statements) {
      if (prior === current) break;
      if (!ts.isIfStatement(prior) || !terminatesBranch(prior.thenStatement)) continue;
      const condition = unwrapExpression(prior.expression);
      if (!ts.isBinaryExpression(condition)) continue;
      const kind = condition.operatorToken.kind;
      if (
        (isUpperBoundOperator(kind) && lengthOfCollection(condition.left) && finiteLiteral(condition.right)) ||
        (isLowerBoundOperator(kind) && finiteLiteral(condition.left) && lengthOfCollection(condition.right))
      )
        return true;
    }
  }
  return false;
}

// Source-only tRPC projects can lose their inferred handler input type. Recover only a direct
// destructured field of an imported or inline Zod object whose array is written without a bound.
function isUnboundedTrpcArray(collection: Expression, context: PerformanceRuleContext): boolean {
  const { checker } = context;
  if (!ts.isIdentifier(collection)) return false;
  const collectionBinding = resolvedSymbol(collection, checker);
  const field = collectionBinding?.valueDeclaration;
  if (!field || !ts.isBindingElement(field) || field.dotDotDotToken || field.initializer) return false;
  const fieldName = bindingFieldName(field);
  const local = field.parent.parent;
  if (!fieldName || !ts.isObjectBindingPattern(field.parent) || !ts.isVariableDeclaration(local)) return false;
  if (!isConstDeclaration(local)) return false;
  const input = unwrapExpression(local.initializer);
  if (!input || !ts.isIdentifier(input)) return false;
  const inputBinding = resolvedSymbol(input, checker);
  const origin = inputBinding?.valueDeclaration;
  if (!origin || !ts.isBindingElement(origin) || origin.dotDotDotToken || origin.initializer) return false;
  if (bindingFieldName(origin) !== TRPC_INPUT || !ts.isObjectBindingPattern(origin.parent)) return false;
  const parameter = origin.parent.parent;
  const handler = parameter.parent;
  if (!ts.isParameter(parameter) || !isFunctionLikeDeclaration(handler) || handler.parameters[0] !== parameter)
    return false;
  const resolver = memberCall(handler.parent, 'mutation') ?? memberCall(handler.parent, 'query');
  if (!resolver || resolver.args.length !== 1 || resolver.args[0] !== handler) return false;
  const inputCall = memberCall(memberCall(resolver.receiver, 'output')?.receiver ?? resolver.receiver, TRPC_INPUT);
  if (!inputCall || inputCall.args.length !== 1 || !isTrpcProcedure(inputCall.receiver, context)) return false;
  const schema = unwrapExpression(inputCall.args[0]);
  const definition = ts.isIdentifier(schema) ? initializerOf(schema, checker) : schema;
  const shape = zodArgument(definition, 'object', context);
  if (!shape || !ts.isObjectLiteralExpression(shape)) return false;
  const property = effectiveProperty(shape, fieldName, { guardSpreadGetters: true });
  return (
    !!property &&
    property !== 'unknown' &&
    ts.isPropertyAssignment(property) &&
    zodArgument(property.initializer, 'array', context) !== undefined &&
    !hasTrpcLengthGuard(collection, handler, context) &&
    !writtenBindings(handler, checker).aliases.has(collection.text) &&
    !mayChangeBefore(inputBinding, handler, collection.pos, checker) &&
    !mayChangeBefore(collectionBinding, handler, collection.pos, checker)
  );
}

function isTrpcInput(handler: FunctionWithBody, parameter: ParameterDeclaration, node: Node): boolean {
  const pattern = parameter === handler.parameters[0] && parameter.name;
  const root = chainRoot(node);
  if (!pattern || !ts.isObjectBindingPattern(pattern) || !ts.isIdentifier(root) || root.text !== TRPC_INPUT)
    return false;
  return pattern.elements.some((element) => ts.isIdentifier(element.name) && element.name.text === TRPC_INPUT);
}

function requestInputOf(handler: FunctionWithBody): InputSourceOf {
  return (parameter, node) => {
    if (hasRequestDecorator(parameter)) return {};
    if (isTrpcInput(handler, parameter, node)) return { schema: trpcInputSchema(handler) };
    if (isFrameworkRequestInput(handler, parameter, node)) return {};
    const isRequestObject =
      parameter === handler.parameters[0] && REQUEST_PARAMETER.test(parameterName(parameter) ?? '');
    if (!isRequestObject) return;
    const member = ts.skipOuterExpressions(node);
    const firstSegment = ts.isPropertyAccessExpression(member) && memberAfterRoot(member);
    if (firstSegment && REQUEST_INPUT_MEMBERS.has(firstSegment)) return {};
  };
}

// `req.query.page` -> 'query'.
function memberAfterRoot(access: PropertyAccessExpression): string {
  let current = access;
  while (ts.isPropertyAccessExpression(current.expression)) current = current.expression;
  return current.name.text;
}

export { traceInputs, boundOf, requestInputOf, chainRoot, leafName, isUnboundedTrpcArray };
