import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { isStandardArrayCall } from './repeated.js';
import { clientHookContext, clientSourcePattern, isTestSource } from '../analysis/review-context.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { allProjectCallers, callersOf, inspectCaller } from '../../shared/analysis/hot-path-graph.js';
import {
  constantListLimit,
  fallbackOperators,
  finiteDomainLimit,
  isConstAssertion,
  listsProperties,
  maxBoundDepth,
  mayChange,
  resolvedSymbol,
  sameIdentifier,
  smallLiteralLimit,
  syncCallback,
  typeParts,
  unchangedConstant,
  writtenBindings,
} from './collection-bindings.js';
import { arraySizeBound, enumeratedArgument, isLiteralList } from './collection-bounds.js';
import { enumeratesConstantTable, selectsDeclaredFields } from './table-reduce.js';
import { metadataReduceReason } from './metadata-reduce.js';
import { localProjectionReason } from './local-projection-reduce.js';
import { configurationReduceReason } from './configuration-reduce.js';
import { updatesExistingField } from './existing-field-reduce.js';
import { styleProjection } from './style-projection.js';
import {
  fieldRead,
  projectsKeys,
  projectsObject,
  projectsConflictPaths,
  projectsMetadata,
} from './field-projection.js';
import {
  addsAnotherItem,
  addsDynamicKey,
  copiesNestedArray,
  growingConcat,
  objectAssignCopy,
} from './collection-copy.js';
import type {
  CallExpression,
  ComputedPropertyName,
  Expression,
  Identifier,
  Node,
  ObjectLiteralElementLike,
  ParameterDeclaration,
  Statement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter, TypeAdapter } from '../../shared/types.js';
import type { CallbackFunction } from '../types/collections.js';
import type { MethodCall } from '../types/method-call.js';

const smallInputReason =
  'Reduces over a small fixed collection, so the accumulator copy stays bounded; assess only if the input can grow.';
const testSourceReason = 'Runs in a test source rather than a request path.';
const decoratorArgumentReason =
  'Reduces over the arguments a developer wrote at the decorator use site, so the accumulator copy stays bounded; assess only if callers pass long lists.';
const genericObjectReason =
  'Reduces over the keys of a generic object whose shape each caller fixes, such as one form or config value, so it holds the handful of keys that caller declares; assess only if callers pass dictionaries keyed by stored data.';
const finiteKeyReason =
  'Every key the accumulator gains comes from a finite literal or enum type, so the copied object stays bounded by that type; assess only if the copy per step matters.';
const repeatedKeyReason =
  'The reducer can write only a small fixed set of keys. Repeated writes replace previous values, so the copied object stays bounded.';
const closedAccumulatorReason =
  'The accumulator is typed as an object with a fixed set of named keys and no index signature, so the copied object stays bounded by that type; assess only if the copy per step matters.';
const schemaPropertiesReason =
  'Reduces over the properties of one JSON Schema object, which the schema author declares by hand, so the accumulator copy stays bounded; assess only if schemas are generated from stored data.';
const enumListReason =
  'Combines entries from a lookup table selected by a finite set of keys. Check whether the input can repeat keys at scale.';
const moduleLoadReason =
  'Runs once when the module loads, not per request, so the accumulator copy is paid at startup; assess only if the input grows with data.';
const uiReduceReason =
  'Runs in a JSX component module over UI state rather than on a server request path. Review in a front-end context if the list can grow large.';
const shortCallerListsReason =
  'Every call to this function in the project passes a short array literal here, so the accumulator copy stays bounded; assess only if a new caller passes stored data.';
const handWrittenListReason =
  'Reduces over a constant list written out by hand in source, so the accumulator copy stays bounded by that list; assess only if the list is later generated from data.';
const jsonSchemaMembers = ['type', 'properties', 'required'];
// The longest array literal a caller can pass and still count as a short, hand-written list.
const maxCallerListLength = 16;

function usesIterationParameter(
  expression: Expression,
  parameters: readonly ParameterDeclaration[],
  checker: CheckerAdapter,
): boolean {
  function visit(node: Node): true | undefined {
    if (ts.isIdentifier(node)) {
      const binding = checker.getSymbolAtLocation(node)?.valueDeclaration;
      if (binding) {
        const parameter = ts.isBindingElement(binding) ? ts.findAncestor(binding, ts.isParameter) : binding;
        if (parameters.some((candidate) => candidate === parameter)) return true;
      }
    }
    return ts.forEachChild(node, visit);
  }
  return visit(expression) === true;
}

function hasSmallObjectEnumeration(input: Node, checker: CheckerAdapter): boolean {
  const argument = enumeratedArgument(input, checker);
  const literal = argument && ts.skipOuterExpressions(argument);
  return (
    !!literal &&
    ts.isObjectLiteralExpression(literal) &&
    literal.properties.length <= constantListLimit &&
    literal.properties.every(
      (property) =>
        ts.isShorthandPropertyAssignment(property) ||
        (ts.isPropertyAssignment(property) && !ts.isComputedPropertyName(property.name)),
    )
  );
}

// A reduce over a short unchanged constant list copies a bounded accumulator.
function hasSmallFixedInput(input: Node, checker: CheckerAdapter, limit = constantListLimit): boolean {
  if (!ts.isIdentifier(input)) return false;
  const constant = unchangedConstant(input, checker);
  if (!constant || writtenBindings(constant.scope, checker).aliases.has(input.text)) return false;
  const list = ts.skipOuterExpressions(constant.binding.initializer);
  return ts.isArrayLiteralExpression(list) && list.elements.length <= limit && !list.elements.some(ts.isSpreadElement);
}

// Object.keys/values/entries of a value whose declared interface or type literal lists few named
// properties.
function hasSmallDeclaredShape(input: Node, checker: CheckerAdapter): boolean {
  const argument = enumeratedArgument(input, checker);
  const declarations = argument && checker.getTypeAtLocation(argument).getSymbol?.()?.declarations;
  if (declarations?.length !== 1) return false;
  const [declaration] = declarations;
  const closedShape = ts.isInterfaceDeclaration(declaration) && !declaration.heritageClauses;
  if (!closedShape && !ts.isTypeLiteralNode(declaration)) return false;
  return (
    declaration.members.length <= constantListLimit &&
    [...declaration.members].every((member) => member.kind === ts.SyntaxKind.PropertySignature)
  );
}

function localListInitializer(name: Identifier, checker: CheckerAdapter): Expression | undefined {
  const constant = unchangedConstant(name, checker);
  if (!constant || constant.imported) return;
  const writes = writtenBindings(constant.scope, checker);
  if (writes.aliases.has(name.text) || writes.passed.has(checker.getSymbolAtLocation(name))) return;
  return ts.skipOuterExpressions(constant.binding.initializer);
}

// Filtering can remove entries from a fixed table's keys but cannot add new ones.
function hasSmallConstantObjectEnumeration(input: Expression, checker: CheckerAdapter, depth = 0): boolean {
  if (depth >= maxBoundDepth) return false;
  if (ts.isIdentifier(input)) {
    const list = localListInitializer(input, checker);
    return !!list && hasSmallConstantObjectEnumeration(list, checker, depth + 1);
  }
  if (
    ts.isCallExpression(input) &&
    ts.isPropertyAccessExpression(input.expression) &&
    input.expression.name.text === 'filter' &&
    isStandardArrayCall(input, checker)
  ) {
    return hasSmallConstantObjectEnumeration(ts.skipOuterExpressions(input.expression.expression), checker, depth + 1);
  }
  return enumeratesConstantTable(input, checker);
}

// A const-asserted tuple is readonly, so no code can grow it after its short literal.
function hasSmallConstAssertedList(input: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(input)) return false;
  const binding = resolvedSymbol(input, checker)?.valueDeclaration;
  const list = binding && ts.isVariableDeclaration(binding) ? binding.initializer : undefined;
  const literal = list && ts.skipOuterExpressions(list);
  return (
    !!list &&
    isConstAssertion(list) &&
    literal !== undefined &&
    ts.isArrayLiteralExpression(literal) &&
    isLiteralList(literal, constantListLimit)
  );
}

function isShortListArgument(argument: Expression | undefined): boolean {
  const list = argument && ts.skipOuterExpressions(argument);
  return (
    list !== undefined &&
    ts.isArrayLiteralExpression(list) &&
    list.elements.length <= maxCallerListLength &&
    !list.elements.some(ts.isSpreadElement)
  );
}

// `function keys(frame, options: string[]) { return options.reduce(...) }` where every resolved
// caller writes `keys(frame, ['include', 'fields'])`. An unresolved or uncounted caller keeps the finding.
function hasShortListCallers(input: Node, checker: CheckerAdapter, program: ProgramAdapter): boolean {
  if (!ts.isIdentifier(input)) return false;
  const symbol = checker.getSymbolAtLocation(input);
  const parameter = symbol?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || parameter.dotDotDotToken) return false;
  const owner = parameter.parent;
  if (!ts.isFunctionLike(owner) || !('body' in owner) || !owner.body || mayChange(symbol, owner.body, checker))
    return false;
  const index = owner.parameters.indexOf(parameter);
  const passesShortList = (caller: CallExpression) =>
    inspectCaller(
      caller,
      (call) => !call.arguments.slice(0, index).some(ts.isSpreadElement) && isShortListArgument(call.arguments[index]),
    );
  // The callers in this program are cached and cheap. One that passes a longer list settles the answer
  // before the cross-config search, which reads every sibling config again for each batch program.
  if (!callersOf(owner, program).every(passesShortList)) return false;
  const callers = allProjectCallers(owner, program);
  return !!callers?.length && callers.every(passesShortList);
}

// `createParamDecorator((data, ctx) => data.reduce(...))`: `data` is what the developer wrote at
// the decorator use site.
function isDecoratorArgument(input: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(input)) return false;
  const declaration = checker.getSymbolAtLocation(input)?.valueDeclaration;
  const factory = declaration && ts.isParameter(declaration) ? declaration.parent : undefined;
  return (
    !!factory &&
    ts.isArrowFunction(factory) &&
    factory.parameters[0] === declaration &&
    ts.isCallExpression(factory.parent) &&
    ts.isIdentifier(factory.parent.expression) &&
    factory.parent.expression.text === 'createParamDecorator'
  );
}

// A reduce at the top level of a module (outside every function and class) runs once at import
// time.
function runsAtModuleLoad(call: CallExpression): boolean {
  return !ts.findAncestor(call, (node: Node) => ts.isFunctionLike(node) || ts.isClassLike(node));
}

function finiteLiteralDomain(type: TypeAdapter, limit: number): boolean {
  const alternatives = typeParts(type);
  return (
    alternatives.length <= limit &&
    alternatives.every(
      (alternative) =>
        alternative.flags & (ts.TypeFlags.StringLiteral | ts.TypeFlags.NumberLiteral | ts.TypeFlags.EnumLiteral),
    )
  );
}

// `Object.entries(data)` where `data: T` and T is a type parameter: the caller supplies a concrete
// object shape.
function enumeratesGenericObject(input: Node, checker: CheckerAdapter): boolean {
  const argument = enumeratedArgument(input, checker);
  return !!argument && !!(checker.getTypeAtLocation(argument).flags & ts.TypeFlags.TypeParameter);
}

function isEmptyObjectLiteral(expression: Expression): boolean {
  const value = ts.skipOuterExpressions(expression);
  return ts.isObjectLiteralExpression(value) && value.properties.length === 0;
}

// `schema.properties`, optionally behind `?? {}` or a `typeof schema === 'object'` guard, where the
// owner has the JSON Schema object members (type, properties, required).
function isSchemaPropertiesRead(expression: Expression, checker: CheckerAdapter, depth = 0): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (depth >= maxBoundDepth) return false;
  const nested = (child: Expression): boolean => isSchemaPropertiesRead(child, checker, depth + 1);
  if (ts.isIdentifier(value)) {
    const binding = resolvedSymbol(value, checker)?.valueDeclaration;
    return (
      binding !== undefined &&
      ts.isVariableDeclaration(binding) &&
      binding.initializer !== undefined &&
      !!(binding.parent.flags & ts.NodeFlags.Const) &&
      nested(binding.initializer)
    );
  }
  if (ts.isConditionalExpression(value)) {
    const branches = [value.whenTrue, value.whenFalse];
    return branches.some(nested) && branches.every((branch) => isEmptyObjectLiteral(branch) || nested(branch));
  }
  if (ts.isBinaryExpression(value) && fallbackOperators.has(value.operatorToken.kind))
    return nested(value.left) && isEmptyObjectLiteral(value.right);
  if (!ts.isPropertyAccessExpression(value) || value.name.text !== 'properties') return false;
  if (/schema/i.test(value.expression.getText())) return true;
  const owner = checker.getTypeAtLocation(value.expression);
  return (
    jsonSchemaMembers.every((member) => owner.getProperty(member)) ||
    /schema/i.test(owner.getSymbol()?.name ?? '') ||
    (owner.getProperty('properties') !== undefined &&
      (owner.getProperty('required') !== undefined || owner.getProperty('type') !== undefined))
  );
}

function enumeratesSchemaProperties(input: Node, checker: CheckerAdapter): boolean {
  const argument = enumeratedArgument(input, checker);
  return !!argument && isSchemaPropertiesRead(argument, checker);
}

// A finite key type is useful context for a table of defaults. It does not limit how often an
// event appears in a stream, how large an appended array grows or how many indices are visited.
function combinesTableEntries(call: CallExpression, spread: Node, checker: CheckerAdapter): boolean {
  if (!ts.isArrayLiteralExpression(spread.parent) || spread.parent.elements.length !== 2) return false;
  const other = spread.parent.elements.find((element) => element !== spread);
  if (!other || !ts.isSpreadElement(other)) return false;
  const access = ts.skipOuterExpressions(other.expression);
  if (!ts.isElementAccessExpression(access) || !ts.isIdentifier(access.expression)) return false;
  const item = syncCallback(call.arguments[0])?.parameters[1];
  const key = ts.skipOuterExpressions(access.argumentExpression);
  return (
    !!item &&
    ts.isIdentifier(key) &&
    checker.getSymbolAtLocation(key)?.valueDeclaration === item &&
    finiteLiteralDomain(checker.getTypeAtLocation(key), finiteDomainLimit)
  );
}

// `{ ...acc, [part.type]: value }` where every computed key has a finite literal type.
function hasFiniteAccumulatorKeys(spread: Node, checker: CheckerAdapter): boolean {
  const literal = spread.parent;
  if (!ts.isObjectLiteralExpression(literal)) return false;
  const keys = literal.properties.filter(
    (property): property is ObjectLiteralElementLike & { name: ComputedPropertyName } =>
      property.name !== undefined && ts.isComputedPropertyName(property.name),
  );
  return (
    keys.length > 0 &&
    keys.every((property) =>
      finiteLiteralDomain(checker.getTypeAtLocation(property.name.expression), finiteDomainLimit),
    )
  );
}

// `reduce((acc, …) => ({ ...acc, … }), {} as Record<ChannelEnum, Setting>)`: the accumulator type
// names every key it can hold.
function hasClosedAccumulatorType(spread: Node, callback: CallbackFunction, checker: CheckerAdapter): boolean {
  // Only object copies (spread or Object.assign); array and Set accumulators are not bounded by
  // their own type.
  if (!ts.isSpreadAssignment(spread) && !ts.isCallExpression(spread.parent)) return false;
  const type = checker.getTypeAtLocation(callback.parameters[0]);
  if (!(type.flags & ts.TypeFlags.Object) || !listsProperties(type)) return false;
  // A pure index signature such as Record<string, T> has no named properties; a mixed one declares
  // its signature.
  const declaresIndex = type
    .getSymbol()
    ?.declarations?.some(
      (declaration) =>
        (ts.isInterfaceDeclaration(declaration) || ts.isTypeLiteralNode(declaration) || ts.isClassLike(declaration)) &&
        declaration.members.some(ts.isIndexSignatureDeclaration),
    );
  if (declaresIndex) return false;
  const keyCount = type.getProperties().length;
  return keyCount > 0 && keyCount <= finiteDomainLimit;
}

function refersToParameter(value: Expression, parameter: ParameterDeclaration, checker: CheckerAdapter): boolean {
  const reference = ts.skipOuterExpressions(value);
  return ts.isIdentifier(reference) && checker.getSymbolAtLocation(reference)?.valueDeclaration === parameter;
}

// Like Object.keys(source), a caller-selected (keyof T)[] can project fields from one object.
function fieldProjectionReason(
  call: CallExpression,
  input: Expression,
  spread: Node,
  checker: CheckerAdapter,
): string | undefined {
  const literal = spread.parent;
  if (!ts.isObjectLiteralExpression(literal) || literal.properties.length !== 2) return;
  const field = literal.properties.find((entry) => entry !== spread);
  if (!field || !ts.isPropertyAssignment(field) || !ts.isComputedPropertyName(field.name)) return;
  const key = field.name.expression;
  if (styleProjection(call, input, key, field.initializer, checker))
    return 'Projects component style options. Review many style dimensions or repeated copies across large variant sets.';
  if (updatesExistingField(call, input, spread, checker))
    return 'Transforms existing string or array properties on a seed object. Review wide objects or frequent copies.';
  if (projectsMetadata(call, input, key, field.initializer, checker))
    return 'Projects declared metadata properties from one object. Review generated schemas with many fields.';
  const generic = projectsKeys(checker.getTypeAtLocation(key), checker);
  if (!generic && !projectsConflictPaths(call, input, checker)) return;
  const callback = syncCallback(call.arguments[0]);
  const item = callback?.parameters[1];
  if (!callback || !item || !refersToParameter(key, item, checker)) return;
  if (!call.arguments[1]) return;
  if (mayChange(checker.getSymbolAtLocation(callback.parameters[0].name), callback.body, checker)) return;
  const read = fieldRead(field.initializer, checker);
  if (!read || !refersToParameter(read.argumentExpression, item, checker)) return;
  if (generic) return projectsObject(read, call.arguments[1], checker) ? genericObjectReason : undefined;
  if (isEmptyObjectLiteral(call.arguments[1]))
    return 'Projects one TypeORM upsert conflict target. Review if many conflict columns are copied for every entity.';
}

function fixedMembershipList(list: Expression, checker: CheckerAdapter): boolean {
  const literal = ts.isIdentifier(list) ? localListInitializer(list, checker) : list;
  return !!literal && ts.isArrayLiteralExpression(literal) && isLiteralList(literal, smallLiteralLimit);
}

function testsLiteralMembership(test: Expression, item: ParameterDeclaration, checker: CheckerAdapter): boolean {
  const call = ts.skipOuterExpressions(test);
  if (!ts.isCallExpression(call) || call.arguments.length !== 1 || !ts.isPropertyAccessExpression(call.expression))
    return false;
  const list = ts.skipOuterExpressions(call.expression.expression);
  return (
    call.expression.name.text === 'includes' &&
    fixedMembershipList(list, checker) &&
    refersToParameter(call.arguments[0], item, checker) &&
    isStandardArrayCall(call, checker)
  );
}

function filtersLiteralKeys(input: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(input) || !ts.isPropertyAccessExpression(input.expression)) return false;
  if (input.expression.name.text !== 'filter' || !isStandardArrayCall(input, checker)) return false;
  const predicate = syncCallback(input.arguments[0]);
  if (!predicate || ts.isBlock(predicate.body) || predicate.parameters.length !== 1) return false;
  const [item] = predicate.parameters;
  return !item.initializer && !item.dotDotDotToken && testsLiteralMembership(predicate.body, item, checker);
}

// Only the native reducer index is known to be a nonnegative integer. A general number
// modulo a small divisor can still produce arbitrarily many distinct fractional keys.
function cyclesIndex(key: Expression, index: ParameterDeclaration | undefined, checker: CheckerAdapter): boolean {
  if (!index || !ts.isBinaryExpression(key) || key.operatorToken.kind !== ts.SyntaxKind.PercentToken) return false;
  const divisor = ts.skipOuterExpressions(key.right);
  if (!ts.isNumericLiteral(divisor) || !refersToParameter(key.left, index, checker)) return false;
  const size = Number(divisor.text);
  return Number.isInteger(size) && size > 0 && size <= smallLiteralLimit;
}

function directReducerBody(callback: CallbackFunction): Expression | undefined {
  if (!ts.isArrowFunction(callback) || callback.parameters.length > 3) return;
  if (callback.parameters.some((parameter) => parameter.initializer || parameter.dotDotDotToken)) return;
  if (!ts.isBlock(callback.body)) return ts.skipOuterExpressions(callback.body);
  const [statement] = callback.body.statements;
  if (callback.body.statements.length === 1 && ts.isReturnStatement(statement) && statement.expression)
    return ts.skipOuterExpressions(statement.expression);
}

// A filtered list can still have arbitrarily many elements. Bound only a direct object
// write from an empty seed, with no other source of keys or access to the filtered array.
function hasBoundedKeyWrites(call: CallExpression, input: Expression, spread: Node, checker: CheckerAdapter): boolean {
  const literal = spread.parent;
  if (!ts.isObjectLiteralExpression(literal) || literal.properties.length !== 2) return false;
  const property = literal.properties.find((entry) => entry !== spread);
  if (!property?.name || !ts.isComputedPropertyName(property.name)) return false;
  if (!call.arguments[1] || !isEmptyObjectLiteral(call.arguments[1])) return false;
  const callback = syncCallback(call.arguments[0]);
  if (!callback) return false;
  const [accumulator, item, index] = callback.parameters;
  const body = directReducerBody(callback);
  // A value expression can add unrelated keys before the accumulator is spread.
  if (!body || mayChange(checker.getSymbolAtLocation(accumulator.name), body, checker)) return false;
  const key = ts.skipOuterExpressions(property.name.expression);
  if (body === literal && cyclesIndex(key, index, checker)) return true;
  if (!item || !refersToParameter(key, item, checker)) return false;
  if (body === literal) return filtersLiteralKeys(input, checker);
  return (
    ts.isConditionalExpression(body) &&
    ts.skipOuterExpressions(body.whenTrue) === literal &&
    refersToParameter(body.whenFalse, accumulator, checker) &&
    testsLiteralMembership(body.condition, item, checker)
  );
}

function boundedReduceReason(
  call: CallExpression,
  input: Expression,
  spread: Node,
  { checker, program }: PerformanceRuleContext,
): string | undefined {
  if (
    hasSmallFixedInput(input, checker) ||
    arraySizeBound(input, checker) <= smallLiteralLimit ||
    hasSmallConstAssertedList(input, checker) ||
    hasSmallConstantObjectEnumeration(input, checker) ||
    hasSmallDeclaredShape(input, checker)
  )
    return smallInputReason;
  if (hasSmallFixedInput(input, checker, finiteDomainLimit)) return handWrittenListReason;
  if (selectsDeclaredFields(input, checker))
    return 'Projects fields from literal declarations computed at module load. Review if callers extend the lists at runtime.';
  const metadataReason = metadataReduceReason(input, checker);
  if (metadataReason) return metadataReason;
  const projection = localProjectionReason(input, checker);
  if (projection) return projection;
  const configuration = configurationReduceReason(call, input, checker);
  if (configuration) return configuration;
  if (isDecoratorArgument(input, checker)) return decoratorArgumentReason;
  if (hasShortListCallers(input, checker, program)) return shortCallerListsReason;
  if (isTestSource(input.getSourceFile().fileName)) return testSourceReason;
  if (runsAtModuleLoad(call)) return moduleLoadReason;
  if (enumeratesGenericObject(input, checker)) return genericObjectReason;
  const fields = fieldProjectionReason(call, input, spread, checker);
  if (fields) return fields;
  if (combinesTableEntries(call, spread, checker)) return enumListReason;
  if (hasBoundedKeyWrites(call, input, spread, checker)) return repeatedKeyReason;
  if (enumeratesSchemaProperties(input, checker)) return schemaPropertiesReason;
  const fileName = call.getSourceFile().fileName;
  const runtime = classifyExecutionContext(call.getSourceFile()).runtime;
  if (runtime === 'test-fixture') return testSourceReason;
  if (runtime === 'cli-tooling') return 'Runs in CLI or developer tooling rather than a server request path.';
  const uiModule =
    runtime === 'browser' &&
    /(?:^|[/\\])(?:apps[/\\]dashboard|admin[/\\]dashboard|components|workflow-editor)[/\\]/i.test(fileName);
  const uiReason =
    uiModule || clientSourcePattern.test(fileName) ? uiReduceReason : clientHookContext(call, call.getSourceFile());
  if (uiReason && !copiesNestedArray(input, spread, syncCallback(call.arguments[0])?.parameters[1], checker))
    return uiReason;
}

// The index of a native array callback visits each position at most once. Match the actual
// third parameter so a shadowed name, the item value, or a reassigned index is never a bound.
function singleIndexBranch(
  condition: Expression,
  whenTrue: boolean,
  callback: CallbackFunction,
  checker: CheckerAdapter,
): boolean {
  const test = ts.skipOuterExpressions(condition);
  if (!ts.isBinaryExpression(test)) return false;
  const comparison = whenTrue ? ts.SyntaxKind.EqualsEqualsEqualsToken : ts.SyntaxKind.ExclamationEqualsEqualsToken;
  if (test.operatorToken.kind !== comparison) return false;
  const parameter = callback.parameters[2];
  if (!parameter || !ts.isIdentifier(parameter.name) || parameter.dotDotDotToken) return false;
  const left = ts.skipOuterExpressions(test.left);
  const right = ts.skipOuterExpressions(test.right);
  const index = ts.isNumericLiteral(left) ? right : ts.isNumericLiteral(right) ? left : undefined;
  if (!index || !ts.isIdentifier(index)) return false;
  const symbol = checker.getSymbolAtLocation(index);
  return symbol?.valueDeclaration === parameter && !mayChange(symbol, callback.body, checker);
}

function exitsReducer(statement: Statement | undefined): boolean {
  if (!statement) return false;
  if (ts.isBlock(statement)) return exitsReducer(statement.statements.at(-1));
  if (ts.isIfStatement(statement))
    return exitsReducer(statement.thenStatement) && exitsReducer(statement.elseStatement);
  return ts.isReturnStatement(statement) || ts.isThrowStatement(statement);
}

function returnedCopies(callback: CallbackFunction, checker: CheckerAdapter): Node[] {
  const accumulator = callback.parameters[0]?.name;
  if (!accumulator || !ts.isIdentifier(accumulator)) return [];
  const accumulatorName: Identifier = accumulator;
  const reducerParameters = callback.parameters;

  function isAccumulator(expression: Expression): boolean {
    const copied = ts.skipOuterExpressions(expression);
    return (
      sameIdentifier(copied, accumulatorName) &&
      checker.getSymbolAtLocation(copied)?.valueDeclaration === reducerParameters[0]
    );
  }
  const varies = (expression: Expression) => usesIterationParameter(expression, reducerParameters.slice(1, 3), checker);

  function growingCopy(expression: Expression): Node | undefined {
    const result = ts.skipOuterExpressions(expression);
    if (ts.isCallExpression(result)) {
      const assigned = objectAssignCopy(result, isAccumulator, checker);
      if (assigned) return addsDynamicKey(assigned.properties, varies, checker) ? assigned.copied : undefined;
      return isStandardArrayCall(result, checker) ? growingConcat(result, isAccumulator) : undefined;
    }
    if (ts.isArrayLiteralExpression(result)) {
      const copiedSpread = result.elements.find(
        (entry) => ts.isSpreadElement(entry) && isAccumulator(entry.expression),
      );
      if (!copiedSpread) return;
      return addsAnotherItem(result.elements, copiedSpread) ? copiedSpread : undefined;
    }
    if (!ts.isObjectLiteralExpression(result)) return;
    const copiedSpread = result.properties.find(
      (entry) => ts.isSpreadAssignment(entry) && isAccumulator(entry.expression),
    );
    if (!copiedSpread) return;
    return addsDynamicKey(result.properties, varies, checker) ? copiedSpread : undefined;
  }

  const copies: Node[] = [];
  function returnedExpression(expression: Expression): void {
    const result = ts.skipOuterExpressions(expression);
    if (ts.isConditionalExpression(result)) {
      if (!singleIndexBranch(result.condition, true, callback, checker)) returnedExpression(result.whenTrue);
      if (!singleIndexBranch(result.condition, false, callback, checker)) returnedExpression(result.whenFalse);
      return;
    }
    const copy = growingCopy(result);
    if (copy) copies.push(copy);
  }
  function visit(statement: Node): void {
    if (ts.isFunctionLike(statement) || ts.isClassLike(statement)) return;
    if (ts.isBlock(statement)) {
      for (const child of statement.statements) {
        visit(child);
        if (!ts.isIfStatement(child) || !singleIndexBranch(child.expression, false, callback, checker)) continue;
        // After a terminating `if (index !== n)`, only index n reaches the rest of this block.
        if (exitsReducer(child.thenStatement)) break;
      }
      return;
    }
    if (ts.isReturnStatement(statement)) {
      if (statement.expression) returnedExpression(statement.expression);
      return;
    }
    if (ts.isIfStatement(statement)) {
      if (!singleIndexBranch(statement.expression, true, callback, checker)) visit(statement.thenStatement);
      if (statement.elseStatement && !singleIndexBranch(statement.expression, false, callback, checker))
        visit(statement.elseStatement);
      return;
    }
    ts.forEachChild(statement, visit);
  }
  if (ts.isBlock(callback.body)) visit(callback.body);
  else returnedExpression(callback.body);
  return copies;
}

export function checkReducer(call: MethodCall, context: PerformanceRuleContext): void {
  const callback = syncCallback(call.arguments[0]);
  if (!callback) return;
  const { checker } = context;
  const copies = returnedCopies(callback, checker);
  if (!copies.length) return;
  const input = ts.skipOuterExpressions(call.expression.expression);
  // Without an initial value, the first input item becomes the accumulator.
  const maxItemsForOneStep = call.arguments.length === 1 ? 2 : 1;
  if (
    (ts.isArrayLiteralExpression(input) &&
      input.elements.length <= maxItemsForOneStep &&
      !input.elements.some(ts.isSpreadElement)) ||
    hasSmallObjectEnumeration(input, checker)
  )
    return;
  if (
    !isStandardArrayCall(call, checker) ||
    (ts.isBlock(callback.body) &&
      mayChange(checker.getSymbolAtLocation(callback.parameters[0].name), callback.body, checker))
  )
    return;
  // A custom collection can borrow Array<T>['reduce'] as its signature without using Array's implementation.
  const method = checker.getSymbolAtLocation(call.expression.name)?.valueDeclaration;
  if (method && !isDefaultLibrary(checker, method.getSourceFile())) return;
  // One diagnostic per reducer. A contextual first return must not hide a later growing copy.
  let firstReason: string | undefined;
  for (const spread of copies) {
    const reason =
      boundedReduceReason(call, input, spread, context) ??
      (hasFiniteAccumulatorKeys(spread, checker) ? finiteKeyReason : undefined) ??
      (hasClosedAccumulatorType(spread, callback, checker) ? closedAccumulatorReason : undefined);
    if (!reason) {
      context.report(spread, 'reduce-copy-accumulator', copyMessage);
      return;
    }
    firstReason ??= reason;
  }
  context.report(copies[0], 'reduce-copy-accumulator', copyMessage, firstReason);
}

const copyMessage =
  'Repeatedly copying a growing accumulator can take quadratic time. If intermediate versions are unobserved, build one fresh accumulator while preserving the original item order.';
