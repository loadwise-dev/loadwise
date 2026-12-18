// How far a value reaching a DOM, framework or storage sink is from a trusted one: traces it through
// declarations, calls, members and templates to the URL, the referrer, a postMessage payload or a form field.
import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

import { moduleName } from '../bindings.js';
import { isOnlyRead } from '../project-model-mutations.js';
import { calleeName } from '../../performance/schema/ts-helpers.js';
import { declaredNameOf, typeAnnotationOf } from '../declarations.js';
import { isFalse, literalValues, literalMemberValue, unwrapAwaited as unwrap } from './literals.js';
import type {
  ArrowFunction,
  BinaryExpression,
  CallExpression,
  ConditionalExpression,
  ElementAccessExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  TemplateExpression,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, TypeAdapter } from '../../shared/types.js';

const MAX_DEPTH = 4;
const ANGULAR_SANITIZER_MODULE = '@angular/platform-browser';
const MESSAGE_EVENT_INTERFACES = new Set(['MessageEvent']);
const FORM_FIELD_INTERFACES = new Set(['HTMLInputElement', 'HTMLTextAreaElement', 'HTMLSelectElement']);
// Calls into these modules return escaped, sanitized or translated text.
const SAFE_OUTPUT_MODULES = new Set([
  'dompurify',
  'isomorphic-dompurify',
  'sanitize-html',
  'xss',
  'escape-html',
  'html-escaper',
  'lodash/escape',
  'lodash.escape',
  'i18next',
  'react-i18next',
  'vue-i18n',
  '@ngx-translate/core',
  'next-intl',
  'react-intl',
]);
// Translation libraries return their key verbatim when no translation exists, so the key is assessed too.
const TRANSLATION_MODULES = new Set([
  'i18next',
  'react-i18next',
  'vue-i18n',
  '@ngx-translate/core',
  'next-intl',
  'react-intl',
]);
const ESCAPING_MODULES = new Set(['lodash', 'he', 'validator', ANGULAR_SANITIZER_MODULE]);
const ESCAPE_METHODS = new Set(['escape', 'encode', 'sanitize']);
// `let` variables whose writes are being assessed, so `html = html.trim()` does not recurse forever.
const variablesInProgress = new Set<VariableDeclaration>();
// String methods whose first argument is a search pattern rather than inserted text.
const PATTERN_METHODS = new Set(['replace', 'replaceAll', 'match', 'matchAll', 'search', 'split']);
// Methods a string result can call; derived from the runtime so the list matches the language.
const STRING_METHODS = new Set(
  Object.getOwnPropertyNames(String.prototype).filter((name) => name !== 'constructor' && name !== 'length'),
);
const REMOTE_MODULES = new Set(['axios', 'ky', 'ofetch', 'node-fetch', 'cross-fetch', '@angular/common/http']);
// Global members whose value an attacker can set through a link, a referrer or another page.
const URL_CONTROLLED_PATHS = [
  ...['location', 'window.location', 'self.location', 'document.location'].flatMap((base) =>
    ['search', 'hash', 'href', 'pathname'].map((member) => `${base}.${member}`),
  ),
  'document.URL',
  'document.documentURI',
  'document.referrer',
  'document.cookie',
  'window.name',
];
const REMOTE_REASON =
  'Fetched data is usually trusted when it comes from your own backend; confirm it cannot carry user-supplied markup.';
const UNKNOWN_REASON = 'The value is built at runtime; confirm it cannot contain untrusted input.';

// How far a value is from a trusted one: rank 0 is untrusted, 1 remote and 2 unknown; a reason
// makes it contextual.
interface Assessment {
  rank: number;
  label: string;
  reason?: string;
}

const untrustedValue = (label: string): Assessment => ({ rank: 0, label });
const remoteValue = (label: string): Assessment => ({ rank: 1, label, reason: REMOTE_REASON });
const unknownValue: Assessment = { rank: 2, label: 'A runtime value', reason: UNKNOWN_REASON };

function strongest(values: (Assessment | undefined)[]): Assessment | undefined {
  return values
    .filter((value): value is Assessment => value !== undefined)
    .sort((left, right) => left.rank - right.rank)[0];
}

function declarationsOf(node: Node, context: SecurityRuleContext): readonly Node[] {
  const symbol = ts.isShorthandPropertyAssignment(node.parent)
    ? context.checker.getShorthandAssignmentValueSymbol(node.parent)
    : context.checker.getSymbolAtLocation(node);
  return symbol?.declarations ?? [];
}

function hasDefaultLibraryDeclaration(declarations: readonly Node[], context: SecurityRuleContext) {
  return declarations.some((declaration) => isDefaultLibrary(context.checker, declaration.getSourceFile()));
}

function declaredInDefaultLibrary(node: Node, context: SecurityRuleContext) {
  return hasDefaultLibraryDeclaration(declarationsOf(node, context), context);
}

// `innerHTML` or `postMessage` resolved to one of the DOM library interfaces: a real DOM receiver,
// whatever it is named.
function declaredInDomInterface(
  declarations: readonly Node[],
  context: SecurityRuleContext,
  interfaces: ReadonlySet<string>,
) {
  return declarations.some((declaration) => {
    const ownerName = declaredNameOf(declaration.parent);
    if (ownerName === undefined || !interfaces.has(ownerName)) return false;
    return isDefaultLibrary(context.checker, declaration.getSourceFile());
  });
}

function declaredInitializer(identifier: Identifier, context: SecurityRuleContext): Expression | undefined {
  const declaration = declarationsOf(identifier, context)[0];
  // A destructured parameter, as in `const View = ({ html }) => ...`, has no initializer of its own;
  // the enclosing variable holds the function, not the value.
  const variable =
    declaration && ts.isBindingElement(declaration)
      ? ts.findAncestor(declaration, (node) => ts.isVariableDeclaration(node) || (ts.isParameter(node) && 'quit'))
      : declaration;
  return variable && ts.isVariableDeclaration(variable) ? variable.initializer : undefined;
}

function requiredModule(initializer: Expression | undefined): string | undefined {
  const call = initializer && unwrap(initializer);
  if (!call || !ts.isCallExpression(call) || !ts.isIdentifier(call.expression)) return;
  if (call.expression.text !== 'require' || call.arguments.length !== 1) return;
  const [specifier] = call.arguments;
  return ts.isStringLiteralLike(specifier) ? moduleName(specifier.text) : undefined;
}

// The package an import or require binding comes from, read from the project's own syntax.
function moduleOfDeclaration(declaration: Node | undefined): string | undefined {
  if (!declaration) return;
  if (ts.isImportSpecifier(declaration) || ts.isImportClause(declaration) || ts.isNamespaceImport(declaration)) {
    const statement = ts.findAncestor(declaration, ts.isImportDeclaration);
    return statement && ts.isStringLiteral(statement.moduleSpecifier)
      ? moduleName(statement.moduleSpecifier.text)
      : undefined;
  }
  if (ts.isVariableDeclaration(declaration)) return requiredModule(declaration.initializer);
  if (!ts.isBindingElement(declaration)) return;
  const variable = declaration.parent.parent;
  return ts.isVariableDeclaration(variable) ? requiredModule(variable.initializer) : undefined;
}

// `private sanitizer: DomSanitizer` -> the module `DomSanitizer` is imported from, for `sanitizer`
// and `this.sanitizer`.
function annotatedModule(node: Node, context: SecurityRuleContext): string | undefined {
  const memberOfThis =
    ts.isPropertyAccessExpression(node) && node.expression.kind === ts.SyntaxKind.ThisKeyword ? node : undefined;
  if (!ts.isIdentifier(node) && !memberOfThis) return;
  const declaration = declarationsOf(memberOfThis ? memberOfThis.name : node, context)[0];
  const annotation = declaration && typeAnnotationOf(declaration);
  const typeName = annotation && ts.isTypeReferenceNode(annotation) ? annotation.typeName : undefined;
  return typeName && ts.isIdentifier(typeName) ? moduleOfDeclaration(declarationsOf(typeName, context)[0]) : undefined;
}

function hasScalarType(node: Node, checker: CheckerAdapter) {
  const scalarFlags =
    ts.TypeFlags.NumberLike |
    ts.TypeFlags.BooleanLike |
    ts.TypeFlags.BigIntLike |
    ts.TypeFlags.StringLiteral |
    ts.TypeFlags.Null |
    ts.TypeFlags.Undefined;
  const isScalar = (type: TypeAdapter): boolean =>
    type.isUnion() ? (type.types ?? []).every(isScalar) : hasBitFlag(type.flags, scalarFlags);
  return isScalar(checker.getTypeAtLocation(node));
}

// The module a value comes from: `DOMPurify.sanitize(x)`, `const { t } = useTranslation();
// t('key')`,
// `this.sanitizer.sanitize(...)` with an injected `DomSanitizer`.
function originModule(expression: Expression, context: SecurityRuleContext, depth = 0): string | undefined {
  const node = unwrap(expression);
  if (!node || depth > MAX_DEPTH) return;
  if (ts.isCallExpression(node)) return originModule(node.expression, context, depth + 1);
  // `DOMPurify['sanitize']` names its member as surely as the dot form; `DOMPurify[name]` does not.
  const access = ts.isPropertyAccessExpression(node) ? node : staticMemberRead(node)?.access;
  if (access) return annotatedModule(node, context) ?? originModule(access.expression, context, depth + 1);
  if (!ts.isIdentifier(node)) return;
  const bound = moduleOfDeclaration(declarationsOf(node, context)[0]) ?? annotatedModule(node, context);
  if (bound) return bound;
  const initializer = declaredInitializer(node, context);
  return initializer && originModule(initializer, context, depth + 1);
}

// i18next-style libraries escape interpolated values unless the call turns that off with
// `{ interpolation: { escapeValue: false } }`; the values it then inserts are the call's own output.
function unescapedInterpolationValues(call: CallExpression): Expression[] {
  const values: Expression[] = [];
  let unescaped = false;
  const collect = (literal: ObjectLiteralExpression): void => {
    for (const property of literal.properties) {
      if (ts.isShorthandPropertyAssignment(property)) {
        values.push(property.name);
        continue;
      }
      if (!ts.isPropertyAssignment(property)) continue;
      const value = unwrap(property.initializer);
      if (ts.isIdentifier(property.name) && property.name.text === 'escapeValue') unescaped ||= isFalse(value);
      else if (value && ts.isObjectLiteralExpression(value)) collect(value);
      else if (value) values.push(value);
    }
  };
  for (const option of call.arguments.slice(1)) {
    const literal = unwrap(option);
    if (literal && ts.isObjectLiteralExpression(literal)) collect(literal);
  }
  return unescaped ? values : [];
}

// `DomSanitizer.sanitize(SecurityContext.NONE, value)` returns the value unchanged; only a named context
// other than NONE sanitizes. An argument that is not a literal `SecurityContext.X` member is unproven.
function sanitizesNothing(call: CallExpression): boolean {
  const securityContext = call.arguments[0] && unwrap(call.arguments[0]);
  if (!securityContext || !ts.isPropertyAccessExpression(securityContext)) return true;
  const owner = unwrap(securityContext.expression);
  return !owner || !ts.isIdentifier(owner) || owner.text !== 'SecurityContext' || securityContext.name.text === 'NONE';
}

function isAngularSanitizeCall(call: CallExpression, context: SecurityRuleContext) {
  const method = staticMemberRead(unwrap(call.expression))?.name ?? calleeName(call);
  return method === 'sanitize' && originModule(call.expression, context) === ANGULAR_SANITIZER_MODULE;
}

function isSafeOutputCall(call: CallExpression, context: SecurityRuleContext) {
  const module = originModule(call.expression, context);
  if (module && SAFE_OUTPUT_MODULES.has(module)) return true;
  const method = staticMemberRead(unwrap(call.expression))?.name ?? calleeName(call);
  if (module === ANGULAR_SANITIZER_MODULE && method === 'sanitize') return !sanitizesNothing(call);
  if (method === 'replace' || method === 'replaceAll')
    return isDefaultLibraryCall(call, context) && isMarkupEscapingReplace(call, method);
  return !!module && !!method && ESCAPING_MODULES.has(module) && ESCAPE_METHODS.has(method);
}

// A project-defined `replace(...)` is opaque; only the standard library method is known to escape.
function isDefaultLibraryCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  const member = staticMemberRead(callee);
  const declarations = member ? memberDeclarations(member, context) : declarationsOf(callee, context);
  return hasDefaultLibraryDeclaration(declarations, context);
}

// The arguments a standard library call inserts into its result: the pattern argument of a
// string search method is matched against, never inserted, when it is a regex literal.
function insertedArguments(call: CallExpression, method: string | undefined): Expression[] {
  const [pattern, ...rest] = call.arguments;
  const isRegexPattern = !!pattern && !!method && PATTERN_METHODS.has(method) && ts.isRegularExpressionLiteral(pattern);
  return isRegexPattern ? rest : [...call.arguments];
}

// A string method applied to a value, as in `DOMPurify.sanitize(html).concat(raw)` or `clean.concat(raw)`
// with `const clean = DOMPurify.sanitize(html)`: the receiver may come from the sanitizer, the method
// does not, so the method must not inherit its module. Only a member of the module binding itself
// (`DOMPurify.sanitize`) names the library.
function stringMethodOnValue(call: CallExpression, context: SecurityRuleContext): StaticMemberRead | undefined {
  const member = staticMemberRead(unwrap(call.expression));
  if (!member || !STRING_METHODS.has(member.name)) return;
  // A project-defined `toString()` or `concat()` is opaque, so it takes the ordinary call path.
  const declarations = memberDeclarations(member, context);
  if (declarations.length && !hasDefaultLibraryDeclaration(declarations, context)) return;
  return isModuleBinding(member.access.expression, context) ? undefined : member;
}

function isModuleBinding(expression: Expression, context: SecurityRuleContext) {
  const node = unwrap(expression);
  if (!node) return false;
  if (annotatedModule(node, context)) return true;
  return ts.isIdentifier(node) && moduleOfDeclaration(declarationsOf(node, context)[0]) !== undefined;
}

// The result carries its receiver and whatever the arguments insert, unless it escapes every tag opener.
function assessStringMethod(
  call: CallExpression,
  method: StaticMemberRead,
  context: SecurityRuleContext,
  depth: number,
): Assessment | undefined {
  const { name } = method;
  if ((name === 'replace' || name === 'replaceAll') && isMarkupEscapingReplace(call, name)) return;
  const inputs = [method.access.expression, ...insertedArguments(call, name)];
  return strongest(inputs.map((input) => assess(input, context, depth + 1)));
}

// Only replacing every literal tag opener prevents HTML parsing. A match on an
// ampersand, a substring or a named capture alone leaves tag openers untouched.
function isMarkupEscapingReplace(call: CallExpression, name: 'replace' | 'replaceAll') {
  const [pattern, replacement] = call.arguments;
  if (!pattern || !replacement || !ts.isStringLiteralLike(replacement)) return false;
  if (!/^(?:&(?:lt|LT|#0*60|#[xX]0*3[cC]);|\\u003[cC])$/.test(replacement.text)) return false;
  if (ts.isStringLiteralLike(pattern)) return name === 'replaceAll' && pattern.text === '<';
  return ts.isRegularExpressionLiteral(pattern) && /^\/(?:<|\[<\])\/[dimsuv]*g[dimsuv]*$/.test(pattern.text);
}

interface StaticMemberRead {
  access: PropertyAccessExpression | ElementAccessExpression;
  name: string;
}

function staticMemberRead(node: Node): StaticMemberRead | undefined {
  if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return;
  const name = staticMemberName(node);
  if (name !== undefined) return { access: node, name };
}

function memberDeclarations(member: StaticMemberRead, context: SecurityRuleContext): readonly Node[] {
  const { access, name } = member;
  if (ts.isPropertyAccessExpression(access)) return declarationsOf(access.name, context);
  // A wrapped bracket key may have no symbol at its literal node. Resolve it on the receiver.
  const receiver = context.checker.getTypeAtLocation(access.expression);
  const receiverType = ts.isOptionalChain(access) ? context.checker.getNonNullableType(receiver) : receiver;
  return receiverType.getProperty(name)?.declarations ?? [];
}

// `window.location.hash` -> { root: <window identifier>, path: 'window.location.hash' }.
function memberChain(node: Expression, includeBracket = false) {
  const names: string[] = [];
  let current = unwrap(node);
  while (ts.isPropertyAccessExpression(current) || (includeBracket && ts.isElementAccessExpression(current))) {
    const name =
      !includeBracket && ts.isPropertyAccessExpression(current) ? current.name.text : staticMemberName(current);
    if (name === undefined || name.includes('.')) return;
    names.unshift(name);
    current = unwrap(current.expression);
  }
  return ts.isIdentifier(current) ? { root: current, path: [current.text, ...names].join('.') } : undefined;
}

function urlControlledLabel(node: Expression, context: SecurityRuleContext, includeBracket = false) {
  const chain = memberChain(node, includeBracket);
  if (!chain || !declaredInDefaultLibrary(chain.root, context)) return;
  const matches = URL_CONTROLLED_PATHS.some((source) => chain.path === source || chain.path.startsWith(`${source}.`));
  return matches ? `\`${chain.path}\`` : undefined;
}

function isMessageEventData(member: StaticMemberRead, context: SecurityRuleContext) {
  if (member.name !== 'data') return false;
  if (ts.isElementAccessExpression(member.access))
    return declaredInDomInterface(memberDeclarations(member, context), context, MESSAGE_EVENT_INTERFACES);
  const typeName = context.checker.getTypeAtLocation(member.access.expression).getSymbol()?.name;
  if (typeName !== 'MessageEvent') return false;
  const declarations = context.checker.getTypeAtLocation(member.access.expression).getSymbol()?.declarations ?? [];
  return hasDefaultLibraryDeclaration(declarations, context);
}

function assessMember(
  node: PropertyAccessExpression | ElementAccessExpression,
  context: SecurityRuleContext,
  depth: number,
): Assessment | undefined {
  const label = untrustedMemberLabel(node, context);
  if (label) return untrustedValue(label);
  const member = staticMemberRead(node);
  const value = member && literalMemberValue(node.expression, member.name, context.checker);
  if (value === null) return unknownValue;
  if (value && member && !keepsLiteralMember(node.expression, member.name, context)) return unknownValue;
  return assess(value ?? node.expression, context, depth + 1);
}

// `const out = { html: DOMPurify.sanitize(input) }` holds the literal's member only until code writes
// `out.html = input` or hands `out` to something that could; then the initializer no longer tells.
function keepsLiteralMember(receiver: Expression, name: string, context: SecurityRuleContext) {
  const container = unwrap(receiver);
  if (!ts.isIdentifier(container)) return true;
  return isOnlyRead(container, [name], { checker: context.checker, isDeclaredCall: () => false });
}

function untrustedMemberLabel(node: PropertyAccessExpression | ElementAccessExpression, context: SecurityRuleContext) {
  const urlLabel = urlControlledLabel(node, context, true);
  if (urlLabel) return urlLabel;
  const member = staticMemberRead(node);
  if (!member) return;
  if (isMessageEventData(member, context)) return 'The `postMessage` payload';
  if (
    member.name === 'value' &&
    declaredInDomInterface(memberDeclarations(member, context), context, FORM_FIELD_INTERFACES)
  )
    return 'A form field value';
}

function assessIdentifier(identifier: Identifier, context: SecurityRuleContext, depth: number): Assessment | undefined {
  const declarations = declarationsOf(identifier, context);
  if (declarations.length === 0) return unknownValue;
  if (declaredInDefaultLibrary(identifier, context))
    return identifier.text === 'location' ? untrustedValue('`location`') : undefined;
  const initializer = declaredInitializer(identifier, context);
  if (!initializer) return unknownValue;
  const declaration = declarations[0];
  if (!ts.isVariableDeclaration(declaration) || hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const))
    return assess(initializer, context, depth + 1);
  // `let html = ''; html = location.hash;`: a later write replaces the initializer's value.
  // `html = html.trim()` reads the variable it writes; the other values already decide its assessment.
  if (variablesInProgress.has(declaration)) return;
  const writes = writtenValues(declaration, context);
  if (!writes) return unknownValue;
  variablesInProgress.add(declaration);
  try {
    return strongest([initializer, ...writes].map((value) => assess(value, context, depth + 1)));
  } finally {
    variablesInProgress.delete(declaration);
  }
}

function isRemoteCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (ts.isIdentifier(callee) && callee.text === 'fetch') return declaredInDefaultLibrary(callee, context);
  const module = originModule(callee, context);
  return module !== undefined && REMOTE_MODULES.has(module);
}

// The body of a project function a call names: a function declaration, or a const holding an arrow
// or function expression, followed through an import to the file that defines it.
function projectFunctionOf(callee: Identifier, context: SecurityRuleContext): FunctionLikeWithBody | undefined {
  let symbol = context.checker.getSymbolAtLocation(callee);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) symbol = context.checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || declaration.getSourceFile().isDeclarationFile) return;
  if (ts.isFunctionDeclaration(declaration)) return declaration.body ? declaration : undefined;
  if (!ts.isVariableDeclaration(declaration) || !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) return;
  const initializer = declaration.initializer && unwrap(declaration.initializer);
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer
    : undefined;
}

type FunctionLikeWithBody = FunctionDeclaration | ArrowFunction | FunctionExpression;

// The values a function returns, skipping the returns of functions nested inside it.
function returnedValues(fn: FunctionLikeWithBody): Expression[] {
  const body = fn.body;
  if (!body) return [];
  if (!ts.isBlock(body)) return [body];
  const values: Expression[] = [];
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node) || ts.isClassLike(node)) return;
    if (ts.isReturnStatement(node) && node.expression) values.push(node.expression);
    ts.forEachChild(node, visit);
  };
  ts.forEachChild(body, visit);
  return values;
}

// A project wrapper such as `sanitizeHtml(html) { return DOMPurify.sanitize(html); }`: every value it
// returns is sanitized, escaped or constant, so its result is as safe as the library call inside. A
// wrapper that can hand back its input unchanged is not.
function returnsOnlySafeValues(callee: Identifier, context: SecurityRuleContext, depth: number): boolean {
  const fn = projectFunctionOf(callee, context);
  if (!fn || fn.asteriskToken || hasBitFlag(ts.getCombinedModifierFlags(fn), ts.ModifierFlags.Async)) return false;
  const returned = returnedValues(fn);
  const values = returned.length > 0 ? reachingWrites(returned, context) : undefined;
  return !!values && values.every((value) => assess(value, context, depth + 1) === undefined);
}

// The returned values plus every later write to a `let` or `var` they read: `assess` follows a
// variable through its initializer only, yet `let html = DOMPurify.sanitize(input); if (raw) html = input;
// return html;` can return the raw input. Undefined when such a variable is written in a form this
// cannot assess, such as destructuring or `++`.
function reachingWrites(returned: readonly Expression[], context: SecurityRuleContext): Expression[] | undefined {
  const values = [...returned];
  // Initializers are only searched for further variables, as in `const out = html`; `assess` already
  // weighs them.
  const searched = [...returned];
  const followed = new Set<Node>();
  for (let index = 0; index < searched.length; index++) {
    for (const declaration of readVariables(searched[index], context)) {
      if (followed.has(declaration)) continue;
      followed.add(declaration);
      if (declaration.initializer) searched.push(declaration.initializer);
      if (hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) continue;
      const writes = writtenValues(declaration, context);
      if (!writes) return;
      values.push(...writes);
      searched.push(...writes);
    }
  }
  return values;
}

// The variable declarations an expression reads, outside the functions nested in it.
function readVariables(expression: Expression, context: SecurityRuleContext): VariableDeclaration[] {
  const declarations: VariableDeclaration[] = [];
  const visit = (node: Node): void => {
    if (ts.isFunctionLike(node)) return;
    const declaration = ts.isIdentifier(node) ? declarationsOf(node, context)[0] : undefined;
    if (declaration && ts.isVariableDeclaration(declaration) && ts.isIdentifier(declaration.name))
      declarations.push(declaration);
    ts.forEachChild(node, visit);
  };
  visit(expression);
  return declarations;
}

// The right-hand sides of every `=`-style write to a variable in its scope, or undefined when another
// kind of write, such as `[html] = parts` or `count++`, also reaches it.
function writtenValues(declaration: VariableDeclaration, context: SecurityRuleContext): Expression[] | undefined {
  const symbol = context.checker.getSymbolAtLocation(declaration.name);
  const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!symbol || !scope) return;
  const writes: Expression[] = [];
  let unassessable = false;
  const visit = (node: Node): void => {
    if (unassessable) return;
    if (ts.isIdentifier(node) && ts.isAssignmentTarget(node) && declarationsOf(node, context)[0] === declaration) {
      const assignment = node.parent;
      const isDirectWrite =
        ts.isBinaryExpression(assignment) &&
        assignment.left === node &&
        assignment.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
        assignment.operatorToken.kind <= ts.SyntaxKind.LastAssignment;
      if (isDirectWrite) writes.push(assignment.right);
      else unassessable = true;
    }
    ts.forEachChild(node, visit);
  };
  visit(scope);
  return unassessable ? undefined : writes;
}

// Standard library calls (`decodeURIComponent`, `slice`, `JSON.parse`) pass their inputs through;
// project functions are opaque, so they are never traced.
function assessCall(call: CallExpression, context: SecurityRuleContext, depth: number): Assessment | undefined {
  const stringMethod = stringMethodOnValue(call, context);
  if (stringMethod) return assessStringMethod(call, stringMethod, context, depth);
  if (isSafeOutputCall(call, context)) {
    const module = originModule(call.expression, context);
    const key = module && TRANSLATION_MODULES.has(module) && call.arguments[0] ? [call.arguments[0]] : [];
    const values = [...key, ...unescapedInterpolationValues(call)];
    return strongest(values.map((value) => assess(value, context, depth + 1)));
  }
  if (isAngularSanitizeCall(call, context) && call.arguments[1]) return assess(call.arguments[1], context, depth + 1);
  if (isRemoteCall(call, context)) return remoteValue('Fetched data');
  const callee = unwrap(call.expression);
  const method = staticMemberRead(callee);
  if (!method && !ts.isIdentifier(callee)) return unknownValue;
  if (ts.isIdentifier(callee) && returnsOnlySafeValues(callee, context, depth)) return;
  const declarations = method ? memberDeclarations(method, context) : declarationsOf(callee, context);
  if (!hasDefaultLibraryDeclaration(declarations, context)) return unknownValue;
  const inputs = method ? [method.access.expression, ...insertedArguments(call, method.name)] : [...call.arguments];
  return strongest(inputs.map((input) => assess(input, context, depth + 1)));
}

function assessCompound(
  node: TemplateExpression | ConditionalExpression | BinaryExpression,
  context: SecurityRuleContext,
  depth: number,
): Assessment | undefined {
  const parts: Expression[] = ts.isTemplateExpression(node)
    ? node.templateSpans.map((span) => span.expression)
    : ts.isConditionalExpression(node)
      ? [node.whenTrue, node.whenFalse]
      : [node.left, node.right];
  return strongest(parts.map((part) => assess(part, context, depth + 1)));
}

// undefined when the value is safe; otherwise { rank, label, reason? }: untrusted (no reason),
// remote or unknown.
function assess(expression: Expression, context: SecurityRuleContext, depth = 0): Assessment | undefined {
  const node = unwrap(expression);
  if (!node || depth > MAX_DEPTH) return unknownValue;
  if (ts.isStringLiteralLike(node) || ts.isFunctionLike(node) || hasScalarType(node, context.checker)) return;
  if (ts.isTemplateExpression(node) || ts.isConditionalExpression(node) || ts.isBinaryExpression(node))
    return assessCompound(node, context, depth);
  if (ts.isCallExpression(node)) return assessCall(node, context, depth);
  if (ts.isObjectLiteralExpression(node) || ts.isArrayLiteralExpression(node))
    return strongest(literalValues(node).map((value) => assess(value, context, depth + 1)));
  if (ts.isNewExpression(node))
    return strongest([...(node.arguments ?? [])].map((argument) => assess(argument, context, depth + 1)));
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node))
    return assessMember(node, context, depth);
  return ts.isIdentifier(node) ? assessIdentifier(node, context, depth) : unknownValue;
}
export {
  ANGULAR_SANITIZER_MODULE,
  MAX_DEPTH,
  assess,
  declarationsOf,
  declaredInDefaultLibrary,
  declaredInDomInterface,
  declaredInitializer,
  memberChain,
  memberDeclarations,
  moduleOfDeclaration,
  originModule,
  staticMemberRead,
  unknownValue,
  untrustedMemberLabel,
  unwrap,
  urlControlledLabel,
};
export type { Assessment, StaticMemberRead };
