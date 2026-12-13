import { ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { assignmentsTo, isGuardedByCondition, isReassigned } from '../taint/guards.js';
import { isUrlConstructor } from '../taint/url-parts.js';
import { constantDeclaration, nameText, propertyValue, scopeOf, strip } from './shared.js';
import type {
  Block,
  CallExpression,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import { isGlobalIdentifier } from '../../shared/analysis/ast-helpers.js';

type OriginProof = 'fixed' | 'configured';

const queryMethods = new Set(['append', 'delete', 'set', 'sort']);
const originReadFields = new Set(['origin', 'username', 'password', 'pathname']);

function declarationOf(node: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(node)) return;
  const symbol = ts.isShorthandPropertyAssignment(node.parent)
    ? checker.getShorthandAssignmentValueSymbol(node.parent)
    : checker.getSymbolAtLocation(node);
  return symbol?.valueDeclaration;
}

function localHelper(call: CallExpression, checker: CheckerAdapter) {
  const callee = strip(call.expression);
  if (!ts.isIdentifier(callee)) return;
  const symbol = checker.getSymbolAtLocation(callee);
  const declaration = declarationOf(callee, checker);
  const initializer = strip(constantDeclaration(callee, checker)?.initializer);
  const fn = initializer ?? declaration;
  if (!symbol || !fn || fn.getSourceFile() !== call.getSourceFile()) return;
  if (!ts.isFunctionDeclaration(fn) && !ts.isFunctionExpression(fn) && !ts.isArrowFunction(fn)) return;
  if (fn.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)) return;
  if ('asteriskToken' in fn && fn.asteriskToken) return;
  if (symbol.declarations?.some((other) => other !== fn && ts.isFunctionDeclaration(other) && other.body)) return;
  if (isReassigned(fn.getSourceFile(), symbol, checker)) return;
  return fn;
}

function singleUrlArgument(node: Expression | undefined, checker: CheckerAdapter): Expression | undefined {
  const value = strip(node);
  if (!value || !ts.isNewExpression(value) || !isUrlConstructor(strip(value.expression), checker)) return;
  if (value.arguments?.length === 1 && !ts.isSpreadElement(value.arguments[0])) return strip(value.arguments[0]);
}

function everyReference(
  scope: Node,
  name: Identifier,
  checker: CheckerAdapter,
  permits: (reference: Identifier) => boolean,
): boolean {
  const declaration = declarationOf(name, checker);
  if (!declaration) return false;
  const definition = 'name' in declaration ? declaration.name : undefined;
  return !(function forbidden(node: Node): boolean | undefined {
    if (
      node !== definition &&
      ts.isIdentifier(node) &&
      node.text === name.text &&
      declarationOf(node, checker) === declaration
    )
      return !permits(node);
    return ts.forEachChild(node, forbidden);
  })(scope);
}

function everyReturn(scope: Block, permits: (expression: Expression | undefined) => boolean): boolean {
  let found = false;
  const forbidden = (node: Node): boolean | undefined => {
    if (ts.isReturnStatement(node)) {
      found = true;
      return !permits(strip(node.expression));
    }
    if (!ts.isFunctionLike(node)) return ts.forEachChild(node, forbidden);
  };
  return !forbidden(scope) && found;
}

function queryOperation(reference: Identifier): boolean {
  const query = reference.parent;
  if (!ts.isPropertyAccessExpression(query) || query.expression !== reference || query.name.text !== 'searchParams')
    return false;
  const method = query.parent;
  if (!ts.isPropertyAccessExpression(method) || method.expression !== query || !queryMethods.has(method.name.text))
    return false;
  return ts.isCallExpression(method.parent) && method.parent.expression === method;
}

function mappedInput(
  call: CallExpression,
  input: Expression,
  parameters: readonly ParameterDeclaration[],
  checker: CheckerAdapter,
) {
  const binding = declarationOf(input, checker);
  if (!binding) return;
  if (ts.isParameter(binding)) {
    if (binding.dotDotDotToken || binding.initializer) return;
    return strip(call.arguments[parameters.indexOf(binding)]);
  }
  if (!ts.isBindingElement(binding) || !ts.isObjectBindingPattern(binding.parent)) return;
  if (binding.initializer || binding.dotDotDotToken) return;
  const parameter = binding.parent.parent;
  if (!ts.isParameter(parameter) || parameter.dotDotDotToken || parameter.initializer) return;
  const field = nameText(binding.propertyName ?? binding.name);
  const argument = strip(call.arguments[parameters.indexOf(parameter)]);
  if (!field || !argument || !ts.isObjectLiteralExpression(argument)) return;
  const fields = argument.properties.map((property) => nameText(property.name));
  if (fields.includes(undefined) || new Set(fields).size !== fields.length || !fields.includes(field)) return;
  return strip(propertyValue(argument, field));
}

function formattedInput(target: Expression, checker: CheckerAdapter) {
  const value = strip(target);
  const call = ts.isIdentifier(value) ? strip(constantDeclaration(value, checker)?.initializer) : value;
  if (!call || !ts.isCallExpression(call) || call.arguments.some(ts.isSpreadElement)) return;
  const fn = localHelper(call, checker);
  const body = fn?.body;
  if (!fn || !body || !ts.isBlock(body)) return;
  const last = body.statements.at(-1);
  const result = last && ts.isReturnStatement(last) && strip(last.expression);
  if (!result || !ts.isPropertyAccessExpression(result) || result.name.text !== 'href') return;
  if (!everyReturn(body, (expression) => expression === result)) return;
  const url = strip(result.expression);
  if (!ts.isIdentifier(url) || !everyReference(body, url, checker, (ref) => ref === url || queryOperation(ref))) return;
  const declaration = constantDeclaration(url, checker);
  if (!declaration || !ts.isIdentifier(declaration.name)) return;
  const input = singleUrlArgument(declaration.initializer, checker);
  if (!input || !ts.isIdentifier(input)) return;
  const symbol = checker.getSymbolAtLocation(input);
  if (!symbol || isReassigned(fn, symbol, checker, true)) return;
  return mappedInput(call, input, fn.parameters, checker);
}

function guardedParse(declaration: VariableDeclaration, scope: Block, checker: CheckerAdapter) {
  const [write, additional] = assignmentsTo(declaration, scope, checker);
  if (!write || additional || write.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const statement = write.parent;
  if (!ts.isExpressionStatement(statement) || !ts.isBlock(statement.parent)) return;
  const block = statement.parent;
  const attempt = block.parent;
  if (!ts.isTryStatement(attempt) || attempt.tryBlock !== block || attempt.parent !== scope) return;
  if (block.statements.length !== 1 || attempt.finallyBlock) return;
  const fallback = attempt.catchClause?.block.statements;
  if (fallback?.length !== 1 || !ts.isReturnStatement(fallback[0])) return;
  if (strip(fallback[0].expression)?.kind === ts.SyntaxKind.FalseKeyword) return write;
}

function originRead(reference: Identifier): boolean {
  const access = reference.parent;
  return (
    ts.isPropertyAccessExpression(access) &&
    access.expression === reference &&
    originReadFields.has(access.name.text) &&
    !ts.isAssignmentTarget(access) &&
    !ts.isDeleteExpression(access.parent)
  );
}

function originInput(node: Expression, scope: Block, checker: CheckerAdapter) {
  const access = strip(node);
  if (!ts.isPropertyAccessExpression(access) || access.name.text !== 'origin') return;
  const receiver = strip(access.expression);
  if (!ts.isIdentifier(receiver)) return singleUrlArgument(receiver, checker);
  const declaration = declarationOf(receiver, checker);
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || statement.parent !== scope) return;
  const write = declaration.initializer ? undefined : guardedParse(declaration, scope, checker);
  if (!everyReference(scope, declaration.name, checker, (ref) => ref === write?.left || originRead(ref))) return;
  return singleUrlArgument(declaration.initializer ?? write?.right, checker);
}

function defaultImportSource(receiver: Identifier, checker: CheckerAdapter) {
  const declaration = checker.getSymbolAtLocation(receiver)?.declarations?.[0];
  if (declaration && ts.isImportClause(declaration) && declaration.name && ts.isImportDeclaration(declaration.parent)) {
    return declaration.parent.moduleSpecifier;
  }
  return requiredDefaultSource(declaration, checker);
}

function requiredDefaultSource(declaration: Node | undefined, checker: CheckerAdapter) {
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return;
  if (!ts.isSourceFile(declaration.parent.parent.parent)) return;
  const initializer = strip(declaration.initializer);
  if (!initializer || !ts.isPropertyAccessExpression(initializer) || initializer.name.text !== 'default') return;
  const loaded = strip(initializer.expression);
  if (!ts.isCallExpression(loaded) || loaded.arguments.length !== 1) return;
  const callee = strip(loaded.expression);
  if (!ts.isIdentifier(callee) || callee.text !== 'require' || !isGlobalIdentifier(callee, checker)) return;
  if (ts.isStringLiteralLike(loaded.arguments[0])) return loaded.arguments[0];
}

function configuredProvider(receiver: Identifier, getter: string, checker: CheckerAdapter): boolean {
  const module = defaultImportSource(receiver, checker);
  const source = module && checker.getSymbolAtLocation(module)?.declarations?.find(ts.isSourceFile);
  if (!source || source.isDeclarationFile) return false;
  const exported = source.statements.find(ts.isExportAssignment);
  const identifier = strip(exported?.expression);
  if (!identifier || !ts.isIdentifier(identifier) || exported?.isExportEquals) return false;
  const created = strip(constantDeclaration(identifier, checker)?.initializer);
  if (!created || !ts.isNewExpression(created) || !importedFrom(strip(created.expression), checker)) return false;
  const options = strip(created.arguments?.[0]);
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  const fields = options.properties.map((property) => nameText(property.name));
  if (fields.includes(undefined) || new Set(fields).size !== fields.length) return false;
  const frozen = strip(propertyValue(options, 'frozen'));
  const callback = strip(propertyValue(options, getter));
  if (frozen?.kind !== ts.SyntaxKind.TrueKeyword || !callback || !ts.isPropertyAccessExpression(callback)) return false;
  const sourceModule = importedFrom(strip(callback.expression), checker)?.module;
  return (
    callback.name.text === getter &&
    Boolean(sourceModule && /(?:^|\/)(?:config|configuration|settings)$/.test(sourceModule))
  );
}

function compareWithSite(input: Expression, context: SecurityRuleContext): OriginProof | undefined {
  if (ts.isStringLiteralLike(input)) {
    if (/^https?:\/\//i.test(input.text) && URL.canParse(input.text)) return 'fixed';
    return;
  }
  if (!ts.isCallExpression(input) || input.arguments.length !== 0) return;
  const callee = strip(input.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const receiver = strip(callee.expression);
  if (!ts.isIdentifier(receiver) || !configuredProvider(receiver, callee.name.text, context.checker)) return;
  const symbol = context.checker.getSymbolAtLocation(receiver);
  if (!symbol || isReassigned(receiver.getSourceFile(), symbol, context.checker, true)) return;
  // Without the provider's implementation, the comparison merits an origin review.
  if (!context.taint.trace(input, 'redirect')) return 'configured';
}

function originComparison(
  expression: Expression | undefined,
  input: ParameterDeclaration,
  scope: Block,
  context: SecurityRuleContext,
): OriginProof | undefined {
  const value = strip(expression);
  if (!value || !ts.isBinaryExpression(value)) return;
  if (value.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken)
    return originComparison(value.left, input, scope, context) ?? originComparison(value.right, input, scope, context);
  if (value.operatorToken.kind !== ts.SyntaxKind.EqualsEqualsEqualsToken) return;
  const { checker } = context;
  const left = originInput(value.left, scope, checker);
  const right = originInput(value.right, scope, checker);
  if (!left || !right) return;
  if (declarationOf(left, checker) === input) return compareWithSite(right, context);
  if (declarationOf(right, checker) === input) return compareWithSite(left, context);
}

function sameOriginGuard(call: CallExpression, context: SecurityRuleContext): OriginProof | undefined {
  const { checker } = context;
  const fn = localHelper(call, checker);
  const scope = fn?.body;
  const input = fn?.parameters[0];
  if (
    !fn ||
    !scope ||
    !ts.isBlock(scope) ||
    !input ||
    !ts.isIdentifier(input.name) ||
    input.initializer ||
    input.dotDotDotToken
  )
    return;
  const symbol = checker.getSymbolAtLocation(input.name);
  if (!symbol || isReassigned(fn, symbol, checker, true)) return;
  let proof: OriginProof | undefined;
  const checked = everyReturn(scope, (expression) => {
    if (expression?.kind === ts.SyntaxKind.FalseKeyword) return true;
    const comparison = originComparison(expression, input, scope, context);
    if (!comparison) return false;
    if (!proof || comparison === 'configured') proof = comparison;
    return true;
  });
  return checked ? proof : undefined;
}

function queryOnlyRedirect(sink: Node, target: Expression, context: SecurityRuleContext): OriginProof | undefined {
  const { checker } = context;
  const input = formattedInput(target, checker);
  if (!input || !ts.isIdentifier(input)) return;
  const binding = declarationOf(input, checker);
  if (!binding || !ts.isVariableDeclaration(binding)) return;
  const { name } = binding;
  if (!ts.isIdentifier(name)) return;
  if (!(binding.parent.flags & ts.NodeFlags.Const)) return;
  const initializer = strip(binding.initializer);
  if (!initializer) return;
  const stringInput = Boolean(checker.getTypeAtLocation(initializer).flags & ts.TypeFlags.StringLike);
  const requestField =
    (ts.isPropertyAccessExpression(initializer) || ts.isElementAccessExpression(initializer)) &&
    context.taint.trace(initializer, 'redirect')?.sourceKind === 'request';
  if (!stringInput && !requestField) return;
  const fixedInput = stringInput || Boolean(checker.getTypeAtLocation(name).flags & ts.TypeFlags.StringLike);
  const comparisons = new Map<CallExpression, OriginProof | undefined>();
  const proves = (fixedOnly: boolean) =>
    isGuardedByCondition(sink, (condition, truth) => {
      if (!truth || !ts.isCallExpression(condition) || condition.arguments.some(ts.isSpreadElement)) return false;
      const argument = strip(condition.arguments[0]);
      if (!argument || declarationOf(argument, checker) !== binding) return false;
      if (!comparisons.has(condition)) {
        const stable = everyReference(
          scopeOf(sink),
          name,
          checker,
          (reference) => reference === input || reference === argument,
        );
        comparisons.set(condition, stable ? sameOriginGuard(condition, context) : undefined);
      }
      const comparison = comparisons.get(condition);
      return (fixedInput && comparison === 'fixed') || (!fixedOnly && comparison === 'configured');
    });
  if (proves(true)) return 'fixed';
  if (proves(false)) return 'configured';
}

export { queryOnlyRedirect };
