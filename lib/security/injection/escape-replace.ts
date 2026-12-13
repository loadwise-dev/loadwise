// Detect incomplete literal string replacements used for escaping.
import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { isStandardArrayCall } from '../../performance/collections/repeated.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { referencesOf } from '../auth-crypto/shared.js';
import { declarationsOf, declaredInDefaultLibrary, unwrap } from '../exposure/frontend-security.js';
import { isReassigned } from '../taint/guards.js';
import { onlyKeepsBackslashes, returnsKeptElement } from './escape-preserving.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  Expression,
  FunctionExpression,
  Identifier,
  Node,
  ParameterDeclaration,
  SourceFile,
} from 'typescript';
import type { SecurityRuleContext, SymbolAdapter } from '../../shared/types.js';

const ruleId = 'escape-replace-incomplete';
const REPLACE_METHODS = new Set(['replace', 'replaceAll']);
const STRING_COMPARISONS = new Set(['includes', 'indexOf', 'lastIndexOf', 'startsWith', 'endsWith']);
const BACKSLASH = '\\';
// Characters that markup, string literals, shells, Markdown tables and URLs give a meaning.
const ESCAPE_RELEVANT = new Set(['<', '>', '&', '"', "'", '`', BACKSLASH, '|', '%', '\n']);
const NAMED_ENTITIES = new Map([
  ['lt', '<'],
  ['gt', '>'],
  ['amp', '&'],
  ['quot', '"'],
  ['apos', "'"],
]);
const REGEX_SYNTAX = new Set('\\^$.|?*+()[]{}/');
const ESCAPED_LETTERS = new Map([
  ['n', '\n'],
  ['r', '\r'],
  ['t', '\t'],
]);
const ENTITY_PATTERN = /^&(?:#x([\da-f]+)|#(\d+)|([a-z]+));$/i;
const PERCENT_PATTERN = /^%([\da-f]{2})$/i;
const MAX_DEPTH = 8;
// Global functions whose result never contains a backslash.
const BACKSLASH_FREE_RESULTS = new Set(['encodeURIComponent', 'encodeURI', 'escape', 'btoa']);

// What a pattern argument matches: one character or a class of them, and whether every match is
// replaced. Undefined for any other pattern.
interface Pattern {
  characters: ReadonlySet<string>;
  global: boolean;
}

// `\|` is `|`, `\n` a newline; undefined for class escapes such as `\d` and code escapes such as `\x7c`.
function regexEscape(character: string): string | undefined {
  if (ESCAPED_LETTERS.has(character)) return ESCAPED_LETTERS.get(character);
  return /^[^\da-z]$/i.test(character) ? character : undefined;
}

// `["'|]`: the characters of a class without ranges or negation.
function classCharacters(body: string): Set<string> | undefined {
  const characters = new Set<string>();
  const parts = Array.from(body.slice(1, -1));
  if (parts.length === 0 || parts[0] === '^') return;
  for (let index = 0; index < parts.length; index++) {
    let character: string | undefined = parts[index];
    if (character === BACKSLASH) character = regexEscape(parts[++index] ?? '');
    else if (character === '[' || character === ']' || (character === '-' && index > 0 && index < parts.length - 1))
      return;
    if (character === undefined) return;
    characters.add(character);
  }
  return characters;
}

function regexCharacters(body: string): Set<string> | undefined {
  if (body.startsWith('[') && body.endsWith(']')) return classCharacters(body);
  const parts = [...body];
  if (parts.length === 1) return REGEX_SYNTAX.has(body) ? undefined : new Set(parts);
  const escaped = parts.length === 2 && parts[0] === BACKSLASH ? regexEscape(parts[1]) : undefined;
  return escaped === undefined ? undefined : new Set([escaped]);
}

// A literal argument, or the initializer of the `const` it names.
function constantValue(argument: Expression, context: SecurityRuleContext): Expression {
  const value = unwrap(argument);
  if (!ts.isIdentifier(value)) return value;
  const declaration = declarationsOf(value, context)[0];
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return value;
  const isConstant =
    ts.isVariableDeclarationList(declaration.parent) && (declaration.parent.flags & ts.NodeFlags.Const) !== 0;
  return isConstant ? unwrap(declaration.initializer) : value;
}

function patternOf(argument: Expression, context: SecurityRuleContext): Pattern | undefined {
  const pattern = constantValue(argument, context);
  if (ts.isStringLiteralLike(pattern)) {
    const parts = [...pattern.text];
    return parts.length === 1 ? { characters: new Set(parts), global: false } : undefined;
  }
  if (!ts.isRegularExpressionLiteral(pattern)) return;
  const end = pattern.text.lastIndexOf('/');
  const flags = pattern.text.slice(end + 1);
  const characters = flags.includes('y') ? undefined : regexCharacters(pattern.text.slice(1, end));
  return characters && { characters, global: flags.includes('g') };
}

// `&lt;`, `&#60;` or `&#x3c;` for `<`.
function isEntityFor(character: string, replacement: string) {
  const match = ENTITY_PATTERN.exec(replacement);
  if (!match) return false;
  const [, hex, decimal, name] = match;
  if (name !== undefined) return NAMED_ENTITIES.get(name.toLowerCase()) === character;
  const code = hex === undefined ? Number(decimal) : Number.parseInt(hex, 16);
  return code === character.codePointAt(0);
}

function isPercentFor(character: string, replacement: string) {
  const match = PERCENT_PATTERN.exec(replacement);
  return match !== null && Number.parseInt(match[1], 16) === character.codePointAt(0);
}

function isBackslashFor(character: string, replacement: string) {
  return replacement === BACKSLASH + character || (character === '\n' && replacement === '\\n');
}

function isEscapedForm(character: string, replacement: string) {
  const text = replacement.replaceAll('$&', character);
  return isBackslashFor(character, text) || isEntityFor(character, text) || isPercentFor(character, text);
}

// The callee name of `s.replace(...)`, `s?.replace(...)` or `s['replace'](...)`.
function methodName(call: CallExpression): { name: string; nameNode: Node; receiver: Expression } | undefined {
  const callee = unwrap(call.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  if (ts.isPropertyAccessExpression(callee)) {
    return { name: callee.name.text, nameNode: callee.name, receiver: callee.expression };
  }
  const nameNode = callee.argumentExpression;
  const key = unwrap(nameNode);
  const name = ts.isStringLiteralLike(key) ? key.text : undefined;
  return name === undefined ? undefined : { name, nameNode, receiver: callee.expression };
}

// The method resolves to `String.prototype.replace`: a project class with its own `replace` and an
// untyped receiver do not.
function isStringMethod(nameNode: Node, context: SecurityRuleContext) {
  const declarations = declarationsOf(nameNode, context);
  return (
    declarations.length > 0 &&
    declarations.every(
      (declaration) =>
        isDefaultLibrary(context.checker, declaration.getSourceFile()) &&
        ts.isInterfaceDeclaration(declaration.parent) &&
        declaration.parent.name.text === 'String',
    )
  );
}

function outerExpression(node: Node): Node {
  let expression = node;
  while (ts.isOuterExpression(expression.parent)) expression = expression.parent;
  return expression;
}

function isJsonStringify(call: CallExpression, context: SecurityRuleContext) {
  const method = methodName(call);
  return (
    method?.name === 'stringify' &&
    isUnshadowedGlobal(unwrap(method.receiver), 'JSON', context.checker) &&
    declaredInDefaultLibrary(method.nameNode, context)
  );
}

function isExported(name: Identifier, context: SecurityRuleContext) {
  // Export specifiers have their own alias symbols, so a symbol-based reference walk may miss them.
  const symbol = context.checker.getSymbolAtLocation(name);
  if (!symbol) return false;
  return context.sourceFile.statements.some(
    (statement) =>
      ts.isExportDeclaration(statement) &&
      !statement.moduleSpecifier &&
      statement.exportClause &&
      ts.isNamedExports(statement.exportClause) &&
      statement.exportClause.elements.some(
        (entry) =>
          context.checker.resolveName((entry.propertyName ?? entry.name).text, entry, ts.SymbolFlags.Value, false) ===
          symbol,
      ),
  );
}

function isJsonReplacerArgument(argument: Node, context: SecurityRuleContext) {
  const consumer = argument.parent;
  return ts.isCallExpression(consumer) && consumer.arguments[1] === argument && isJsonStringify(consumer, context);
}

function onlyUsedAsJsonReplacer(name: Identifier, context: SecurityRuleContext) {
  if (isExported(name, context)) return false;
  const uses = referencesOf(name, context.sourceFile, context.checker);
  return uses.length > 0 && uses.every((use) => isJsonReplacerArgument(outerExpression(use), context));
}

function isLocalJsonReplacer(owner: Node, context: SecurityRuleContext): boolean {
  if (ts.isFunctionDeclaration(owner)) {
    if (!owner.name || (ts.isSourceFile(owner.parent) && !ts.isExternalModule(owner.parent))) return false;
    if (ts.getModifiers(owner)?.some(({ kind }) => kind === ts.SyntaxKind.ExportKeyword)) return false;
    return onlyUsedAsJsonReplacer(owner.name, context);
  }
  if (!ts.isArrowFunction(owner) && !ts.isFunctionExpression(owner)) return false;
  const holder = outerExpression(owner);
  if (isJsonReplacerArgument(holder, context)) return true;
  const declaration = holder.parent;
  if (!ts.isVariableDeclaration(declaration) || declaration.initializer !== holder) return false;
  if (!ts.isIdentifier(declaration.name) || !ts.isVariableDeclarationList(declaration.parent)) return false;
  if (!(declaration.parent.flags & ts.NodeFlags.Const)) return false;
  const statement = declaration.parent.parent;
  if (
    ts.isVariableStatement(statement) &&
    ts.getModifiers(statement)?.some(({ kind }) => kind === ts.SyntaxKind.ExportKeyword)
  )
    return false;
  return onlyUsedAsJsonReplacer(declaration.name, context);
}

// The value a function returns: a `return` statement or an arrow body, through conditional branches.
function returningFunction(call: CallExpression): Node | undefined {
  let expression = outerExpression(call);
  while (ts.isConditionalExpression(expression.parent) && expression.parent.condition !== expression) {
    expression = outerExpression(expression.parent);
  }
  const consumer = expression.parent;
  if (ts.isReturnStatement(consumer)) return ts.findAncestor(consumer, ts.isFunctionLike);
  return ts.isArrowFunction(consumer) && consumer.body === expression ? consumer : undefined;
}

function consumedByComparisonOrJson(call: CallExpression, context: SecurityRuleContext): boolean {
  const expression = outerExpression(call);
  const consumer = expression.parent;
  if (ts.isBinaryExpression(consumer)) {
    const operator = consumer.operatorToken.kind;
    return (
      operator === ts.SyntaxKind.EqualsEqualsToken ||
      operator === ts.SyntaxKind.EqualsEqualsEqualsToken ||
      operator === ts.SyntaxKind.ExclamationEqualsToken ||
      operator === ts.SyntaxKind.ExclamationEqualsEqualsToken
    );
  }
  const owner = returningFunction(call);
  if (owner) return isLocalJsonReplacer(owner, context);
  if (!ts.isCallExpression(consumer) || consumer.arguments[0] !== expression) return false;
  if (consumer.arguments.length === 1 && isJsonStringify(consumer, context)) return true;
  const method = methodName(consumer);
  return !!method && STRING_COMPARISONS.has(method.name) && isStringMethod(method.nameNode, context);
}

// A pattern that is not a literal may match backslashes.
function matchesBackslash(argument: Expression | undefined, context: SecurityRuleContext) {
  if (!argument) return false;
  const pattern = constantValue(argument, context);
  if (ts.isStringLiteralLike(pattern)) return pattern.text.includes(BACKSLASH);
  return !ts.isRegularExpressionLiteral(pattern) || pattern.text.includes(BACKSLASH + BACKSLASH);
}

// `replace(/\\/g, ...)`, `replaceAll('\\', ...)` or `split('\\')`, whatever the receiver.
function escapesBackslash(node: Node, context: SecurityRuleContext) {
  if (!ts.isCallExpression(node)) return false;
  const method = methodName(node)?.name;
  return (
    method !== undefined &&
    (REPLACE_METHODS.has(method) || method === 'split') &&
    matchesBackslash(node.arguments[0], context)
  );
}

type EscapeEvidence = boolean | undefined;

interface ChainWalk {
  context: SecurityRuleContext;
  seen: Set<Node>;
}

function singleReturnedExpression(
  callback: Expression | undefined,
): { mapper: ArrowFunction | FunctionExpression; returned: Expression } | undefined {
  const mapper = unwrap(callback);
  if (!mapper || (!ts.isArrowFunction(mapper) && !ts.isFunctionExpression(mapper))) return;
  if (mapper.modifiers?.some(({ kind }) => kind === ts.SyntaxKind.AsyncKeyword)) return;
  if (ts.isFunctionExpression(mapper) && mapper.asteriskToken) return;
  const body = mapper.body;
  const returned = ts.isBlock(body)
    ? body.statements.length === 1 && ts.isReturnStatement(body.statements[0]) && body.statements[0].expression
    : body;
  const value = returned && unwrap(returned);
  return value ? { mapper, returned: value } : undefined;
}

// The first parameter of a map callback, when nothing can rebind it or change what it holds. Extra plain
// parameters (index, array) cannot change the returned element.
function plainMapElement(mapper: ArrowFunction | FunctionExpression): ParameterDeclaration | undefined {
  const [element] = mapper.parameters;
  const isPlain = (parameter: ParameterDeclaration) =>
    ts.isIdentifier(parameter.name) && !parameter.dotDotDotToken && !parameter.initializer;
  return element && mapper.parameters.every(isPlain) ? element : undefined;
}

function isElementReference(node: Expression, element: ParameterDeclaration, context: SecurityRuleContext) {
  return ts.isIdentifier(node) && context.checker.getSymbolAtLocation(node)?.declarations?.includes(element) === true;
}

function returnsUnchangedElement(callback: Expression | undefined, context: SecurityRuleContext): boolean {
  const result = singleReturnedExpression(callback);
  const element = result && plainMapElement(result.mapper);
  return !!element && isElementReference(result.returned, element, context);
}

// Whether a call chain starts from the callback element, such as `line.trim().replaceAll('\', ...)`.
function startsFromElement(expression: Expression, element: ParameterDeclaration, context: SecurityRuleContext) {
  let current = unwrap(expression);
  while (ts.isCallExpression(current)) {
    const receiver = methodName(current)?.receiver;
    const input = receiver ?? (ts.isIdentifier(unwrap(current.expression)) ? current.arguments[0] : undefined);
    if (!input) return false;
    current = unwrap(input);
  }
  return isElementReference(current, element, context);
}

// A map callback that returns a call chain on its element escapes backslashes when that chain does.
function mapperEscapes(callback: Expression | undefined, walk: ChainWalk, next: (part: Expression) => EscapeEvidence) {
  const result = singleReturnedExpression(callback);
  const element = result && plainMapElement(result.mapper);
  return (
    !!element &&
    ts.isCallExpression(result.returned) &&
    startsFromElement(result.returned, element, walk.context) &&
    next(result.returned) === true
  );
}

function returnsBackslashFreeLiteral(callback: Expression | undefined, context: SecurityRuleContext): boolean {
  const result = singleReturnedExpression(callback);
  if (!result) return false;
  const value = constantValue(result.returned, context);
  return (
    (ts.isStringLiteralLike(value) && !value.text.includes(BACKSLASH)) ||
    ts.isNumericLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

// A call into project code is opaque and counts as escaped; a library call passes on its input.
function escapedByCall(
  call: CallExpression,
  walk: ChainWalk,
  next: (part: Expression) => EscapeEvidence,
): EscapeEvidence {
  if (escapesBackslash(call, walk.context)) return true;
  const callee = unwrap(call.expression);
  const method = methodName(call);
  const nameNode = ts.isIdentifier(callee) ? callee : method?.nameNode;
  if (!nameNode || !declaredInDefaultLibrary(nameNode, walk.context)) return true;
  if (method?.name === 'map' && isStandardArrayCall(call, walk.context.checker)) {
    if (returnsBackslashFreeLiteral(call.arguments[0], walk.context)) return true;
    if (mapperEscapes(call.arguments[0], walk, next)) return true;
    const keepsElement =
      returnsUnchangedElement(call.arguments[0], walk.context) || returnsKeptElement(call.arguments[0], walk.context);
    if (!keepsElement) return false;
  }
  if (ts.isIdentifier(callee) && BACKSLASH_FREE_RESULTS.has(callee.text)) return true;
  const input = ts.isIdentifier(callee) ? call.arguments[0] : method?.receiver;
  return input !== undefined && next(input);
}

function priorBindingValue(variable: Identifier, context: SecurityRuleContext): Expression | undefined {
  const symbol = context.checker.getSymbolAtLocation(variable);
  const declaration = symbol?.declarations?.[0];
  if (!symbol || !declaration) return;

  const list = declaration.parent;
  const isVariable = ts.isVariableDeclaration(declaration) && ts.isVariableDeclarationList(list);
  if (isVariable && (list.flags & ts.NodeFlags.Const) !== 0) return declaration.initializer;

  let statement: Node = variable;
  let block = statement.parent;
  while (block && !ts.isBlock(block) && !ts.isSourceFile(block)) {
    if (ts.isFunctionLike(block)) return;
    statement = block;
    block = block.parent;
  }
  if (!block) return;
  const readContainer =
    ts.isIfStatement(statement) && variable.end <= statement.expression.end ? statement.expression : statement;
  const ownAssignment = simpleAssignment(readContainer);
  const reads = ownAssignment && ts.isIdentifier(unwrap(ownAssignment.left)) ? ownAssignment.right : readContainer;
  if (hasWriteBeforeRead(reads, variable, symbol, context)) return;
  return enclosingBindingValue(block, statement, symbol, context);
}

// Comma operands evaluate in order. Other expression shapes retain the conservative write check.
function hasWriteBeforeRead(reads: Node, variable: Identifier, symbol: SymbolAdapter, context: SecurityRuleContext) {
  let operand = reads;
  while (ts.isExpression(operand)) {
    const expression = unwrap(operand);
    if (!ts.isBinaryExpression(expression) || expression.operatorToken.kind !== ts.SyntaxKind.CommaToken) break;
    if (variable.end <= expression.left.end) {
      operand = expression.left;
      continue;
    }
    if (isReassigned(expression.left, symbol, context.checker)) return true;
    operand = expression.right;
  }
  return isReassigned(operand, symbol, context.checker);
}

function simpleAssignment(node: Node) {
  const candidate = ts.isExpressionStatement(node) ? node.expression : node;
  if (!ts.isExpression(candidate)) return;
  const expression = unwrap(candidate);
  return ts.isBinaryExpression(expression) && expression.operatorToken.kind === ts.SyntaxKind.EqualsToken
    ? expression
    : undefined;
}

function assignedBindingValue(node: Node, symbol: SymbolAdapter, context: SecurityRuleContext) {
  const assignment = simpleAssignment(node);
  if (!assignment) return;
  const target = unwrap(assignment.left);
  if (ts.isIdentifier(target) && context.checker.getSymbolAtLocation(target) === symbol) return assignment.right;
}

function enclosingBindingValue(
  startingBlock: Block | SourceFile,
  use: Node,
  symbol: SymbolAdapter,
  context: SecurityRuleContext,
): Expression | undefined {
  let block = startingBlock;
  let statement = use;
  while (true) {
    const value = previousAssignment(block.statements, statement, context, symbol);
    if (value !== undefined) return value || undefined;
    if (ts.isSourceFile(block)) return;

    const owner = block.parent;
    // A standalone block and a selected if branch enter once with the preceding value.
    // The condition itself runs before the branch. Loops and other control flow need a separate proof.
    if (ts.isIfStatement(owner)) {
      const assigned = assignedBindingValue(owner.expression, symbol, context);
      if (assigned) return assigned;
      if (isReassigned(owner.expression, symbol, context.checker)) return;
      statement = owner;
    } else statement = block;

    const outer = statement.parent;
    if (!ts.isBlock(outer) && !ts.isSourceFile(outer)) return;
    block = outer;
  }
}

function previousAssignment(
  statements: readonly Node[],
  use: Node,
  context: SecurityRuleContext,
  symbol: SymbolAdapter,
): Expression | false | undefined {
  const declaration = symbol.declarations?.[0];
  for (let index = statements.indexOf(use) - 1; index >= 0; index--) {
    const statement = statements[index];
    const assigned = assignedBindingValue(statement, symbol, context);
    if (assigned) return assigned;

    const bindings = ts.isVariableStatement(statement) ? statement.declarationList.declarations : undefined;
    const bindingIndex = bindings?.findIndex((binding) => binding === declaration) ?? -1;
    if (bindings && bindingIndex !== -1) {
      // Declarators run left to right, so a later one can replace the initializer's result.
      const laterWrite = bindings
        .slice(bindingIndex + 1)
        .some((binding) => isReassigned(binding, symbol, context.checker));
      return laterWrite ? false : (bindings[bindingIndex].initializer ?? false);
    }
    if (onlyKeepsBackslashes(statement, symbol, context)) continue;
    if (isReassigned(statement, symbol, context.checker)) return false;
  }
}

// Follow the current string value through its call chain and direct local binding writes.
function escapedInChain(expression: Expression, walk: ChainWalk, depth: number): EscapeEvidence {
  const value = unwrap(expression);
  if (depth > MAX_DEPTH) return;
  const next = (part: Expression) => escapedInChain(part, walk, depth + 1);
  if (ts.isCallExpression(value)) return escapedByCall(value, walk, next);
  if (!ts.isIdentifier(value) || walk.seen.has(value)) return false;
  walk.seen.add(value);
  const previous = priorBindingValue(value, walk.context);
  return previous !== undefined && next(previous);
}

function firstOnlyMessage(patternText: string) {
  return `This \`replace(${patternText}, ...)\` escapes only the first match and leaves every later one unescaped (incomplete escaping). Use \`replaceAll\` or a regex with the \`g\` flag.`;
}

function unescapedBackslashMessage(character: string) {
  return `This escapes \`${character}\` with a backslash but leaves backslashes unescaped (incomplete escaping). Escape backslashes first with \`.replaceAll('\\\\', '\\\\\\\\')\`, or use the format's own escaping function.`;
}

// The delimiter a backslash escape covers: `|` for `replaceAll('|', '\\|')` and for
// `replace(/["|]/g, '\\$&')`.
function backslashEscapedCharacter(pattern: Pattern, replacement: string) {
  if (pattern.characters.has(BACKSLASH) || pattern.characters.has('\n')) return;
  if (pattern.characters.size === 1) {
    const [character] = pattern.characters;
    return isBackslashFor(character, replacement.replaceAll('$&', character)) ? character : undefined;
  }
  if (replacement !== '\\$&') return;
  return [...pattern.characters].find((character) => ESCAPE_RELEVANT.has(character));
}

function checkEscapeReplace(call: CallExpression, context: SecurityRuleContext) {
  const method = methodName(call);
  if (!method || !REPLACE_METHODS.has(method.name) || call.arguments.length !== 2) return;
  const [patternArgument, replacementArgument] = call.arguments;
  const replacementNode = constantValue(replacementArgument, context);
  if (!ts.isStringLiteralLike(replacementNode)) return;
  const pattern = patternOf(patternArgument, context);
  if (!pattern || !isStringMethod(method.nameNode, context)) return;
  const replacement = replacementNode.text;
  const replacesAll = method.name === 'replaceAll' || pattern.global;
  if (!replacesAll) {
    if (pattern.characters.size !== 1) return;
    const [character] = pattern.characters;
    if (ESCAPE_RELEVANT.has(character) && isEscapedForm(character, replacement))
      context.report(method.nameNode, ruleId, firstOnlyMessage(patternArgument.getText(context.sourceFile)));
    return;
  }
  const character = backslashEscapedCharacter(pattern, replacement);
  if (character === undefined || !ESCAPE_RELEVANT.has(character)) return;
  if (consumedByComparisonOrJson(call, context)) return;
  const walk: ChainWalk = { context, seen: new Set() };
  if (escapedInChain(method.receiver, walk, 0) !== false) return;
  context.report(method.nameNode, ruleId, unescapedBackslashMessage(character));
}

export { checkEscapeReplace };
