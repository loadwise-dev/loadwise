// Memory that grows with traffic or payload size: caches that never evict, and whole files or
// bodies held in memory only to be written out again.
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  referencesOf,
  resolveImportedBinding,
  unwrapExpression as unwrap,
} from '../../shared/analysis/ast-semantics.js';
import { identifiersByName, valueSymbol } from '../request/phase5-ast.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { checkWholePayload } from './whole-payload.js';
import { configuredCacheKey } from './cache-key-context.js';
import { writtenBindings } from './collection-bindings.js';
import type {
  BinaryExpression,
  CallExpression,
  ClassDeclaration,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  SignatureDeclaration,
  SourceFile,
  VariableStatement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

const CACHE_RULE_ID = 'unbounded-module-cache';

const CACHE_NAME = /(?:cache|memo|lookup)s?$/i;
// Name parts that mark a key as coming from a request, a tenant or a user, so its space grows with
// traffic.
const REQUEST_KEY_PARTS = new Set(
  'id ids uuid tenant user userid workspace workspaceid session email slug token req request args input params query body locale lang language'.split(
    ' ',
  ),
);
const CONTEXTUAL_KEY_REASON =
  'The key looks like it comes from configuration or code rather than from requests, so the key space may be small.';
const STARTUP_FUNCTION =
  /^(?:constructor|onModule[A-Za-z]+|onApplication[A-Za-z]+|register[A-Za-z]*|init[A-Za-z]*|bootstrap[A-Za-z]*|setup[A-Za-z]*)$/;
const LIST_CACHE_NAME = /cache|memo|history/i;
const WRITE_METHODS = new Set(['set', 'add', 'push']);
const READ_METHODS = new Set(['get', 'has']);
// Any use of these shows the collection is trimmed or reset, so it may be bounded elsewhere.
const EVICTION_MEMBERS = new Set(['delete', 'clear', 'shift', 'pop', 'splice', 'unshift']);
const SIZE_MEMBERS = new Set(['size', 'length']);
const COMPARISON_TOKENS = syntaxKindSet(() => [
  ts.SyntaxKind.LessThanToken,
  ts.SyntaxKind.LessThanEqualsToken,
  ts.SyntaxKind.GreaterThanToken,
  ts.SyntaxKind.GreaterThanEqualsToken,
  ts.SyntaxKind.EqualsEqualsToken,
  ts.SyntaxKind.EqualsEqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsToken,
  ts.SyntaxKind.ExclamationEqualsEqualsToken,
]);
const SCOPE_OPTOUT_ARGUMENTS = /REQUEST|TRANSIENT/;

// What an empty module-level or class-field initializer creates.
type CollectionShape = 'object' | 'array' | 'map' | 'set';

// The node a write adds an entry through: `cache.set(key, v)` or `cache[key] = v`.
interface WriteUse {
  kind: 'write';
  node: CallExpression | BinaryExpression;
  member: string;
  /** The collection the write goes into. */
  receiver: Expression;
  /** The part of the write a finding points at. */
  anchor: Node;
  key: Expression | undefined;
}

interface PlainUse {
  kind: 'read' | 'bounded' | 'other';
}

// How one reference to the collection is used.
type CollectionUse = WriteUse | PlainUse;
type ReferencedUse = CollectionUse & { reference: Node };
type ReferencedWrite = WriteUse & { reference: Node };

type KeyVerdict = 'bounded' | 'request' | 'other';

interface CacheCandidate {
  name: string;
  shape: CollectionShape;
  references: Node[];
}

// A collection that grows: the write that does it, and whether the key looks like configuration.
interface GrowthFinding {
  write: WriteUse;
  contextual: boolean;
  shape: CollectionShape;
}

function isEmptyCollection(initializer: Expression | undefined): CollectionShape | undefined {
  const value = unwrap(initializer);
  if (!value) return;
  if (ts.isObjectLiteralExpression(value)) return 'object';
  if (ts.isArrayLiteralExpression(value)) return 'array';
  if (ts.isNewExpression(value) && ts.isIdentifier(value.expression) && (value.arguments?.length ?? 0) <= 1) {
    if (value.expression.text === 'Map') return 'map';
    if (value.expression.text === 'Set') return 'set';
  }
}

function isSizeCapCheck(access: PropertyAccessExpression): boolean {
  let current: Node = access;
  while (
    current.parent &&
    (ts.isParenthesizedExpression(current.parent) ||
      (ts.isBinaryExpression(current.parent) && !COMPARISON_TOKENS.has(current.parent.operatorToken.kind)))
  ) {
    current = current.parent;
  }
  const parent = current.parent;
  if (!parent) return false;
  if (!ts.isBinaryExpression(parent) || !COMPARISON_TOKENS.has(parent.operatorToken.kind)) return false;
  const bound = ts.skipOuterExpressions(parent.left === current ? parent.right : parent.left);
  return !ts.isNumericLiteral(bound) || Number(bound.text) > 0;
}

function isLiteralKey(key: Expression | undefined): boolean {
  const value = unwrap(key);
  return !value || ts.isStringLiteralLike(value) || ts.isNumericLiteral(value);
}

function isAssignmentTarget(access: Node): boolean {
  const parent = access.parent;
  return (
    ts.isBinaryExpression(parent) &&
    parent.left === access &&
    parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  );
}

// Classifies one reference to the collection as a read, a growing write, a bounding use, or an
// escape.
function classifyUse(reference: Node): CollectionUse {
  const parent = reference.parent;
  if (ts.isPropertyAccessExpression(parent) && parent.expression === reference) {
    const member = parent.name.text;
    if (EVICTION_MEMBERS.has(member)) return { kind: 'bounded' };
    if (member === 'length' && isAssignmentTarget(parent)) return { kind: 'bounded' };
    if (SIZE_MEMBERS.has(member)) return { kind: isSizeCapCheck(parent) ? 'bounded' : 'read' };
    const call = parent.parent;
    const isCall = ts.isCallExpression(call) && call.expression === parent;
    if (isCall && WRITE_METHODS.has(member)) {
      return isLiteralKey(call.arguments[0])
        ? { kind: 'read' }
        : {
            kind: 'write',
            node: call,
            member,
            receiver: parent.expression,
            anchor: parent.name,
            key: call.arguments[0],
          };
    }
    return { kind: READ_METHODS.has(member) ? 'read' : 'other' };
  }
  if (ts.isElementAccessExpression(parent) && parent.expression === reference) {
    if (ts.isDeleteExpression(parent.parent)) return { kind: 'bounded' };
    const assignment = parent.parent;
    if (!isAssignmentTarget(parent) || !ts.isBinaryExpression(assignment)) return { kind: 'read' };
    return isLiteralKey(parent.argumentExpression)
      ? { kind: 'other' }
      : {
          kind: 'write',
          node: assignment,
          member: 'element',
          receiver: parent.expression,
          anchor: parent,
          key: parent.argumentExpression,
        };
  }
  if (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.InKeyword) return { kind: 'read' };
  return { kind: 'bounded' };
}

function nearestFunction(node: Node): SignatureDeclaration | undefined {
  return ts.findAncestor(node.parent, ts.isFunctionLike);
}

function startsWithin(root: Node, node: Node): boolean {
  return node.pos >= root.pos && node.end <= root.end;
}

// `const hit = cache.get(key); if (hit) return hit;` or `return cache.get(key)`: the function
// answers from the collection and fills it on a miss, which is what makes it a cache rather than a
// registry.
function mentionsAny(node: Node, names: ReadonlySet<string>): boolean {
  let mentioned = false;
  (function visit(child: Node): void {
    if (mentioned) return;
    if (ts.isIdentifier(child) && names.has(child.text)) mentioned = true;
    else ts.forEachChild(child, visit);
  })(node);
  return mentioned;
}

function returnsCachedRead(functionNode: SignatureDeclaration, reads: readonly Node[]): boolean {
  const body = 'body' in functionNode ? functionNode.body : undefined;
  if (!body) return false;
  const bound = new Set<string>();
  const returned: Expression[] = [];
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node) && node !== functionNode) return;
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
      const initializer = node.initializer;
      if (reads.some((read) => startsWithin(initializer, read))) bound.add(node.name.text);
    }
    if (ts.isReturnStatement(node) && node.expression) returned.push(node.expression);
    ts.forEachChild(node, visit);
  })(body);
  return returned.some(
    (expression) => reads.some((read) => startsWithin(expression, read)) || mentionsAny(expression, bound),
  );
}

function functionName(functionNode: SignatureDeclaration | undefined): string {
  if (!functionNode) return '';
  if (ts.isConstructorDeclaration(functionNode)) return 'constructor';
  return functionNode.name && ts.isIdentifier(functionNode.name) ? functionNode.name.text : '';
}

// Registries are filled while the application starts, not per request.
function isStartupWork(node: Node): boolean {
  return STARTUP_FUNCTION.test(functionName(nearestFunction(node)));
}

function memoizes(write: WriteUse, uses: readonly ReferencedUse[]): boolean {
  const functionNode = nearestFunction(write.node);
  if (!functionNode) return false;
  const reads = uses
    .filter((use) => use.kind === 'read' && nearestFunction(use.reference) === functionNode)
    .map((use) => use.reference);
  return reads.length > 0 && returnsCachedRead(functionNode, reads);
}

function isBoundedType(type: TypeAdapter): boolean {
  if (type.isUnion()) return (type.types ?? []).every(isBoundedType);
  const bounded =
    ts.TypeFlags.BooleanLike |
    ts.TypeFlags.EnumLike |
    ts.TypeFlags.StringLiteral |
    ts.TypeFlags.NumberLiteral |
    ts.TypeFlags.Null |
    ts.TypeFlags.Undefined;
  return hasBitFlag(type.flags, bounded);
}

function nameParts(text: string): string[] {
  return text
    .replaceAll(/([a-z0-9])([A-Z])/g, '$1 $2')
    .toLowerCase()
    .split(/[^a-z0-9]+/);
}

// An identifier or member chain rooted in an import or a module-level binding, never in a parameter or local
// that a request could shape.
function isModuleLevelReference(expression: Expression, checker: CheckerAdapter): boolean {
  let root: Expression = expression;
  while (ts.isPropertyAccessExpression(root)) root = root.expression;
  if (!ts.isIdentifier(root)) return false;
  const declaration = checker.getSymbolAtLocation(root)?.valueDeclaration;
  return !declaration || !nearestFunction(declaration);
}

// `list.includes(value) ? value : 'en'`: only a member of the list or the literal fallback gets past, so
// the list, not the caller, decides how many keys exist.
function isAllowlistSelection(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isConditionalExpression(value) || !ts.isStringLiteralLike(value.whenFalse)) return false;
  const test = value.condition;
  if (!ts.isCallExpression(test) || !ts.isPropertyAccessExpression(test.expression)) return false;
  const [argument] = test.arguments;
  const list = test.expression.expression;
  return (
    (test.expression.name.text === 'includes' || test.expression.name.text === 'has') &&
    test.arguments.length === 1 &&
    ts.isIdentifier(argument) &&
    ts.isIdentifier(value.whenTrue) &&
    argument.text === value.whenTrue.text &&
    isModuleLevelReference(list, checker)
  );
}

function isAllowlistedPart(part: Expression, keyStatement: Node, checker: CheckerAdapter): boolean {
  if (ts.isStringLiteralLike(part)) return true;
  if (!ts.isIdentifier(part)) return false;
  const initializer = constInitializer(part, checker);
  if (initializer) return isAllowlistSelection(initializer, checker);
  // A `let` value normalized by a statement in the key's own block before the key is built.
  const symbol = checker.getSymbolAtLocation(part);
  const block = keyStatement.parent;
  if (!symbol || !ts.isBlock(block)) return false;
  const assignment = writtenBindings(block, checker).reassigned.get(symbol)?.parent;
  return (
    !!assignment &&
    ts.isBinaryExpression(assignment) &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isExpressionStatement(assignment.parent) &&
    assignment.parent.parent === block &&
    assignment.end <= keyStatement.pos &&
    isAllowlistSelection(assignment.right, checker)
  );
}

// A key built only from values that were checked against a list with a literal fallback.
function isAllowlistedKey(key: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(key)) return false;
  const initializer = constInitializer(key, checker);
  const statement = initializer && ts.findAncestor(initializer, ts.isVariableStatement);
  return (
    !!statement &&
    ts.isTemplateExpression(initializer) &&
    initializer.templateSpans.every((span) => isAllowlistedPart(span.expression, statement, checker))
  );
}

// `i18n.language || 'en'`: the site's own language setting, one value for the page, not request data. A
// getter (or a module that does not resolve) may differ per request, so only a plain property counts.
function isImportedLanguageSetting(value: Expression, checker: CheckerAdapter): boolean {
  let setting = unwrap(value) ?? value;
  if (ts.isBinaryExpression(setting) && ts.isStringLiteralLike(setting.right))
    setting = unwrap(setting.left) ?? setting.left;
  if (!ts.isPropertyAccessExpression(setting) || !/^(?:language|locale)$/.test(setting.name.text)) return false;
  if (!resolveImportedBinding(setting.expression, checker)) return false;
  // The module must resolve to project source; an unresolved dependency inside it leaves the property untyped.
  const imported = checker.getSymbolAtLocation(setting.expression);
  const target =
    imported && hasBitFlag(imported.flags, ts.SymbolFlags.Alias) ? checker.getAliasedSymbol(imported) : imported;
  if (!target?.declarations?.length) return false;
  const declaration = checker.getSymbolAtLocation(setting.name)?.valueDeclaration;
  return !declaration || !(ts.isGetAccessorDeclaration(declaration) || ts.isSetAccessorDeclaration(declaration));
}

function formatsWithIntl(parameter: Identifier, body: Node, checker: CheckerAdapter): boolean {
  return referencesOf(parameter, body, checker).some((reference) => {
    const argument = ts.isArrayLiteralExpression(reference.parent) ? reference.parent : reference;
    const constructor = argument.parent;
    return (
      ts.isNewExpression(constructor) &&
      constructor.arguments?.[0] === argument &&
      ts.isPropertyAccessExpression(constructor.expression) &&
      isUnshadowedGlobal(constructor.expression.expression, 'Intl', checker)
    );
  });
}

// A private helper that formats with `Intl` and whose key parameter every call fills from the imported
// language setting.
function isSiteLanguageParameter(key: Expression, checker: CheckerAdapter): boolean {
  const parameter = ts.isIdentifier(key) ? checker.getSymbolAtLocation(key)?.valueDeclaration : undefined;
  if (!parameter || !ts.isParameter(parameter) || !ts.isIdentifier(parameter.name)) return false;
  const functionNode = parameter.parent;
  const parameterSymbol = checker.getSymbolAtLocation(parameter.name);
  if (
    !ts.isFunctionDeclaration(functionNode) ||
    !functionNode.name ||
    !functionNode.body ||
    !ts.isSourceFile(functionNode.parent) ||
    parameter.dotDotDotToken ||
    parameter.initializer ||
    ts.getModifiers(functionNode)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword) ||
    (!!parameterSymbol && writtenBindings(functionNode.body, checker).reassigned.has(parameterSymbol)) ||
    !formatsWithIntl(parameter.name, functionNode.body, checker)
  ) {
    return false;
  }
  const position = functionNode.parameters.indexOf(parameter);
  const callers: Identifier[] = referencesOf(functionNode.name, functionNode.parent, checker);
  return (
    callers.length > 0 &&
    callers.every((reference) => {
      const call = reference.parent;
      const argument =
        ts.isCallExpression(call) && call.expression === reference ? call.arguments[position] : undefined;
      return !!argument && isImportedLanguageSetting(argument, checker);
    })
  );
}

function derivesFromRequest(key: Expression, checker: CheckerAdapter): boolean {
  if (ts.isCallExpression(unwrap(key) ?? key)) return false;
  const declaration = ts.isIdentifier(key) ? checker.getSymbolAtLocation(key)?.valueDeclaration : undefined;
  const declared = declaration && ts.isVariableDeclaration(declaration) ? declaration.initializer : undefined;
  // A call may map a request value onto a small set (`normalizeLocale(locale)`), so only the key's own
  // name counts as evidence; a firm finding needs the raw value in the key.
  const initializer = declared && !ts.isCallExpression(unwrap(declared) ?? declared) ? declared : undefined;
  const text = key.getText() + (initializer ? ' ' + initializer.getText() : '');
  return nameParts(text).some((part) => REQUEST_KEY_PARTS.has(part));
}

function collectionKeyIsBounded(write: WriteUse, checker: CheckerAdapter): boolean {
  const collectionType = checker.getTypeAtLocation(write.receiver);
  const typeArgs = checker.getTypeArguments(collectionType);
  return typeArgs.length > 0 && isBoundedType(typeArgs[0]);
}

// 'bounded' when the key's type admits only a few values; otherwise 'request' or 'other' by where
// the key comes from.
function keyVerdict(write: WriteUse, checker: CheckerAdapter): KeyVerdict {
  const key = write.member === 'push' ? undefined : write.key;
  if (!key) return 'request';
  if (isBoundedType(checker.getTypeAtLocation(key)) || collectionKeyIsBounded(write, checker)) return 'bounded';
  const bounded =
    configuredCacheKey(key, checker) || isAllowlistedKey(key, checker) || isSiteLanguageParameter(key, checker);
  return derivesFromRequest(key, checker) && !bounded ? 'request' : 'other';
}

// The first write that grows an unevicted collection, or undefined when the collection looks
// bounded or is no cache.
function growingWrite(
  references: readonly Node[],
  shape: CollectionShape,
  name: string,
  checker: CheckerAdapter,
): { write: WriteUse; contextual: boolean } | undefined {
  const uses: ReferencedUse[] = references.map((reference) => ({ reference, ...classifyUse(reference) }));
  if (uses.some((use) => use.kind === 'bounded')) return;
  const writes = uses.filter(
    (use): use is ReferencedWrite =>
      use.kind === 'write' && Boolean(nearestFunction(use.node)) && !isStartupWork(use.node),
  );
  if (!writes.length) return;
  const listOnly = shape === 'array';
  if (writes.some((write) => (write.member === 'push') !== listOnly)) return;
  if (listOnly && !LIST_CACHE_NAME.test(name)) return;
  const isNamedCache = CACHE_NAME.test(name) && uses.some((use) => use.kind === 'read');
  if (!listOnly && !isNamedCache && !writes.some((write) => memoizes(write, uses))) return;
  const judged = writes
    .map((write) => ({ write, verdict: keyVerdict(write, checker) }))
    .filter((entry) => entry.verdict !== 'bounded')
    .sort((left, right) => left.write.node.pos - right.write.node.pos);
  const chosen = judged.find((entry) => entry.verdict === 'request') ?? judged[0];
  return chosen && { write: chosen.write, contextual: chosen.verdict === 'other' };
}

function thisReferences(classNode: ClassDeclaration, name: string): PropertyAccessExpression[] {
  const references: PropertyAccessExpression[] = [];
  (function visit(node: Node): void {
    if (
      ts.isPropertyAccessExpression(node) &&
      node.expression.kind === ts.SyntaxKind.ThisKeyword &&
      node.name.text === name
    ) {
      references.push(node);
    }
    ts.forEachChild(node, visit);
  })(classNode);
  return references;
}

function decoratorCalls(classNode: ClassDeclaration): Expression[] {
  return (ts.getDecorators(classNode) ?? []).map((decorator) => decorator.expression);
}

// A singleton service lives for the process; request- and transient-scoped ones are rebuilt and
// drop their fields.
function isSingletonService(classNode: ClassDeclaration): boolean {
  const injectable = decoratorCalls(classNode).find(
    (expression: Expression) =>
      (ts.isCallExpression(expression) ? expression.expression : expression).getText() === 'Injectable',
  );
  return !!injectable && !SCOPE_OPTOUT_ARGUMENTS.test(injectable.getText());
}

function isExported(statement: VariableStatement): boolean {
  return !!statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword);
}

function reportGrowth(context: PerformanceRuleContext, write: WriteUse, label: string, contextual: boolean): void {
  const target = write.receiver;
  const runtime = classifyExecutionContext(write.node.getSourceFile(), context.program).runtime;
  const reason =
    runtime === 'test-fixture'
      ? 'Runs in a test or evaluation fixture rather than a long-lived server process.'
      : runtime === 'cli-tooling'
        ? 'Runs in CLI or developer tooling rather than a long-lived server process.'
        : contextual
          ? CONTEXTUAL_KEY_REASON
          : runtime === 'browser'
            ? 'Runs in a browser module whose cache lives for the current page/tab session rather than a shared server process.'
            : undefined;
  context.report(
    write.anchor,
    CACHE_RULE_ID,
    `${label} \`${target.getText()}\` only grows: nothing in this file deletes, clears or size-checks it, so a long-lived process keeps every entry it was given until memory runs out. Bound it with an LRU or TTL (\`lru-cache\`, or evict when \`size\` passes a cap). Ignore if the key space is small and fixed.`,
    reason,
  );
}

function moduleLevelCaches(sourceFile: SourceFile, checker: CheckerAdapter): CacheCandidate[] {
  const caches: CacheCandidate[] = [];
  const identifiers = identifiersByName(sourceFile);
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement) || isExported(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      const name = declaration.name;
      if (!ts.isIdentifier(name)) continue;
      const shape = isEmptyCollection(declaration.initializer);
      if (!shape) continue;
      const sameName = (identifiers.get(name.text) ?? []).filter((reference) => reference !== name);
      // Only a write can make the collection grow, so a table nothing writes to skips the symbol queries.
      if (!sameName.some((reference) => classifyUse(reference).kind === 'write')) continue;
      caches.push({
        name: name.text,
        shape,
        references: sameName.filter((reference) => {
          const symbol = valueSymbol(reference, checker);
          if (!symbol) return false;
          const target = hasBitFlag(symbol.flags, ts.SymbolFlags.Alias) ? checker.getAliasedSymbol(symbol) : symbol;
          return target?.valueDeclaration === declaration;
        }),
      });
    }
  }
  return caches;
}

function serviceFieldCaches(sourceFile: SourceFile): CacheCandidate[] {
  const caches: CacheCandidate[] = [];
  (function visit(node: Node): void {
    if (ts.isClassDeclaration(node) && isSingletonService(node)) {
      for (const member of node.members) {
        if (!ts.isPropertyDeclaration(member) || !ts.isIdentifier(member.name)) continue;
        const shape = isEmptyCollection(member.initializer);
        if (shape) {
          caches.push({ name: member.name.text, shape, references: thisReferences(node, member.name.text) });
        }
      }
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  return caches;
}

// Keyed by checker too: a watch refresh reuses the syntax tree of an unchanged file with a new checker.
const candidatesByChecker = new WeakMap<CheckerAdapter, WeakMap<SourceFile, GrowthFinding[]>>();

function candidatesOf(sourceFile: SourceFile, checker: CheckerAdapter): GrowthFinding[] {
  let cacheCandidates = candidatesByChecker.get(checker);
  if (!cacheCandidates) {
    cacheCandidates = new WeakMap();
    candidatesByChecker.set(checker, cacheCandidates);
  }
  const known = cacheCandidates.get(sourceFile);
  if (known) return known;
  const found = [...moduleLevelCaches(sourceFile, checker), ...serviceFieldCaches(sourceFile)].flatMap(
    (candidate): GrowthFinding[] => {
      const growth = growingWrite(candidate.references, candidate.shape, candidate.name, checker);
      return growth ? [{ write: growth.write, contextual: growth.contextual, shape: candidate.shape }] : [];
    },
  );
  cacheCandidates.set(sourceFile, found);
  return found;
}

const SHAPE_LABELS: Record<CollectionShape, string> = {
  map: 'Map',
  set: 'Set',
  object: 'Object cache',
  array: 'Array',
};

function checkCacheWrite(node: Node, context: PerformanceRuleContext): void {
  const candidate = candidatesOf(node.getSourceFile(), context.checker).find((entry) => entry.write.node === node);
  if (candidate) reportGrowth(context, candidate.write, SHAPE_LABELS[candidate.shape], candidate.contextual);
}

function check(node: CallExpression, context: PerformanceRuleContext): void {
  const access = node.expression;
  if (ts.isPropertyAccessExpression(access) && WRITE_METHODS.has(access.name.text)) checkCacheWrite(node, context);
  checkWholePayload(node, context);
}

function checkAssignment(node: BinaryExpression, context: PerformanceRuleContext): void {
  if (ts.isElementAccessExpression(node.left)) checkCacheWrite(node, context);
}

export { check, checkAssignment };
