// Frontend security rules covering React, Angular, Vue and vanilla DOM code:
// - dom-xss-sink
// - react-dangerously-set-inner-html
// - angular-bypass-security-trust
// - vue-v-html-unsanitized
// - frontend-storage-secret-token
// - postmessage-missing-origin-check Receivers are recognised by their DOM library types or
// imports, never by variable names. The browser has no request object, so a value counts as
// untrusted when it traces to the URL, the referrer, cookies, a postMessage payload or a form
// field; other dynamic values are contextual.
import { ts, isDefaultLibrary } from '../../performance/engine/compiler.js';
import { staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { hasDomPurifyAt, isJsonScript } from './react-html.js';
import { projectDeclares } from './package-manifest.js';
import { assessMessageListener, assessMessageMethod } from './message-effects.js';
import {
  hostMessageListener,
  isAngularNativeElement,
  isAsyncStorage,
  isSolidJsxFile,
  litUnsafeDirective,
  rendererHtmlProperty,
} from './framework-sinks.js';
import { moduleName } from '../bindings.js';
import { calleeName } from '../../performance/schema/ts-helpers.js';
import { declaredNameOf, typeAnnotationOf } from '../declarations.js';
import { assessFirstArgument, unwrapAwaited as unwrap } from './literals.js';
import type {
  BinaryExpression,
  CallExpression,
  ConditionalExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  JsxAttribute,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  PropertyAccessExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  SourceFile,
  TemplateExpression,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, TypeAdapter } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

const MAX_DEPTH = 4;
const DOM_HTML_PROPS = new Set(['innerHTML', 'outerHTML']);
const HTML_HOLDER_INTERFACES = new Set(['Element', 'InnerHTML', 'ShadowRoot']);
const DOM_HTML_METHODS = new Map([
  ['write', { interfaces: new Set(['Document']), htmlArgument: 0 }],
  ['writeln', { interfaces: new Set(['Document']), htmlArgument: 0 }],
  ['insertAdjacentHTML', { interfaces: new Set(['Element']), htmlArgument: 1 }],
  ['createContextualFragment', { interfaces: new Set(['Range']), htmlArgument: 0 }],
]);
const ANGULAR_BYPASS_METHODS = new Set([
  'bypassSecurityTrustHtml',
  'bypassSecurityTrustScript',
  'bypassSecurityTrustUrl',
  'bypassSecurityTrustResourceUrl',
  'bypassSecurityTrustStyle',
]);
const ANGULAR_SANITIZER_MODULE = '@angular/platform-browser';
const MESSAGE_EVENT_INTERFACES = new Set(['MessageEvent']);
const FORM_FIELD_INTERFACES = new Set(['HTMLInputElement', 'HTMLTextAreaElement', 'HTMLSelectElement']);
const WINDOW_INTERFACES = new Set(['Window']);
const WINDOW_HANDLER_INTERFACES = new Set(['WindowEventHandlers']);
const STORAGE_INTERFACES = new Set(['Storage']);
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
const ESCAPING_MODULES = new Set(['lodash', 'he', 'validator', ANGULAR_SANITIZER_MODULE]);
const ESCAPE_METHODS = new Set(['escape', 'encode', 'sanitize']);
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
const REACT_PACKAGES = ['react', 'preact'];
const REACT_TYPES_PATH = /\/node_modules\/(?:@types\/)?(?:react|preact)\//;
const SENSITIVE_KEY_WORDS =
  /(?:^|[^a-z0-9])(?:token|jwt|secret|password|passwd|api_?key|credentials?|bearer|private_?key)(?:$|[^a-z0-9])/;
const NON_SECRET_KEY_WORDS = /csrf|xsrf|cursor|page|theme|design|consent|device|analytics/;
const STORAGE_ADVICE =
  'Store session credentials in `HttpOnly`, `Secure`, `SameSite` cookies instead, so scripts on the page cannot read them.';
const DEVICE_STORAGE_ADVICE =
  'Keep credentials in the platform keystore instead, for example with `expo-secure-store` or `react-native-keychain`.';
const REMOTE_REASON =
  'Fetched data is usually trusted when it comes from your own backend; confirm it cannot carry user-supplied markup.';
const UNKNOWN_REASON = 'The value is built at runtime; confirm it cannot contain untrusted input.';
const WILDCARD_REASON =
  "Posting to '*' is harmless for public data; confirm the message carries nothing sensitive, or name the recipient origin.";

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
    type.isUnion() ? (type.types ?? []).every(isScalar) : Boolean(type.flags & scalarFlags);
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

function isSafeOutputCall(call: CallExpression, context: SecurityRuleContext) {
  const module = originModule(call.expression, context);
  if (!module) return false;
  const method = staticMemberRead(unwrap(call.expression))?.name ?? calleeName(call);
  return (
    SAFE_OUTPUT_MODULES.has(module) ||
    (ESCAPING_MODULES.has(module) && method !== undefined && ESCAPE_METHODS.has(method))
  );
}

// `value.replace(/</g, '&lt;')`: a replacement whose pattern targets markup characters.
function isMarkupEscapingReplace(call: CallExpression) {
  const name = calleeName(call);
  if (name !== 'replace' && name !== 'replaceAll') return false;
  const pattern = call.arguments[0];
  return Boolean(pattern) && /[<&]/.test(pattern.getText());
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
  return typeName === 'MessageEvent';
}

function assessMember(
  node: PropertyAccessExpression | ElementAccessExpression,
  context: SecurityRuleContext,
  depth: number,
): Assessment | undefined {
  const label = untrustedMemberLabel(node, context);
  return label ? untrustedValue(label) : assess(node.expression, context, depth + 1);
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
  return initializer ? assess(initializer, context, depth + 1) : unknownValue;
}

function isRemoteCall(call: CallExpression, context: SecurityRuleContext) {
  const callee = unwrap(call.expression);
  if (ts.isIdentifier(callee) && callee.text === 'fetch') return declaredInDefaultLibrary(callee, context);
  const module = originModule(callee, context);
  return module !== undefined && REMOTE_MODULES.has(module);
}

// Standard library calls (`decodeURIComponent`, `slice`, `JSON.parse`) pass their inputs through;
// project functions are opaque, so they are never traced.
function assessCall(call: CallExpression, context: SecurityRuleContext, depth: number): Assessment | undefined {
  if (isSafeOutputCall(call, context) || isMarkupEscapingReplace(call)) return;
  if (isRemoteCall(call, context)) return remoteValue('Fetched data');
  const callee = unwrap(call.expression);
  const method = staticMemberRead(callee);
  if (!method && !ts.isIdentifier(callee)) return unknownValue;
  const declarations = method ? memberDeclarations(method, context) : declarationsOf(callee, context);
  if (!hasDefaultLibraryDeclaration(declarations, context)) return unknownValue;
  const inputs = method ? [method.access.expression, ...call.arguments] : [...call.arguments];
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
  if (ts.isNewExpression(node))
    return strongest([...(node.arguments ?? [])].map((argument) => assess(argument, context, depth + 1)));
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node))
    return assessMember(node, context, depth);
  return ts.isIdentifier(node) ? assessIdentifier(node, context, depth) : unknownValue;
}

interface SinkReport {
  ruleId: string;
  sink: string;
  advice: string;
  hasDomPurify?: boolean;
}

function reportAssessment(
  node: Node,
  context: SecurityRuleContext,
  { ruleId, sink, advice, hasDomPurify }: SinkReport,
  assessment: Assessment | undefined,
) {
  if (!assessment) return;
  context.report(
    node,
    ruleId,
    `${assessment.label} reaches ${sink} unsanitized, which allows XSS if it holds attacker-controlled input. ${advice}`,
    assessment.reason,
    hasDomPurify ? { hasDomPurify } : undefined,
  );
}

function reportDynamicValue(node: Node, context: SecurityRuleContext, report: SinkReport & { value: Expression }) {
  reportAssessment(node, context, report, assess(report.value, context));
}

function assignedText(assignment: BinaryExpression) {
  const operator = assignment.operatorToken.kind;
  return operator === ts.SyntaxKind.EqualsToken || operator === ts.SyntaxKind.PlusEqualsToken;
}

function isHtmlHolder(target: StaticMemberRead, context: SecurityRuleContext) {
  return (
    declaredInDomInterface(memberDeclarations(target, context), context, HTML_HOLDER_INTERFACES) ||
    isAngularNativeElement(target.access.expression, context.checker)
  );
}

function checkAssignment(node: BinaryExpression, context: SecurityRuleContext) {
  if (context.fileContext.isTestSource || !assignedText(node)) return;
  const target = staticMemberRead(unwrap(node.left));
  if (target?.name === 'onmessage') return checkMessageHandlerProperty(node, target, context);
  if (!target || !DOM_HTML_PROPS.has(target.name) || !isHtmlHolder(target, context)) return;
  reportDynamicValue(node, context, {
    ruleId: 'dom-xss-sink',
    sink: `\`${target.name}\``,
    value: node.right,
    advice: 'Use `textContent` for plain text, or sanitize HTML with `DOMPurify.sanitize(...)` first.',
  });
}

function checkDomHtmlMethod(call: CallExpression, member: StaticMemberRead, context: SecurityRuleContext) {
  const method = DOM_HTML_METHODS.get(member.name);
  if (!method) return;
  const onAngularElement =
    member.name === 'insertAdjacentHTML' && isAngularNativeElement(member.access.expression, context.checker);
  if (!onAngularElement && !declaredInDomInterface(memberDeclarations(member, context), context, method.interfaces))
    return;
  const html = call.arguments[method.htmlArgument];
  if (!html) return;
  reportDynamicValue(call, context, {
    ruleId: 'dom-xss-sink',
    sink: `\`${member.name}()\``,
    value: html,
    advice: 'Build DOM nodes safely or sanitize with `DOMPurify.sanitize(...)` first.',
  });
}

// Angular's `Renderer2.setProperty(el, 'innerHTML', html)` writes the property without sanitizing.
function checkRendererProperty(call: CallExpression, member: StaticMemberRead, context: SecurityRuleContext) {
  const write = rendererHtmlProperty(call, member.access.expression, context.checker);
  if (!write || !DOM_HTML_PROPS.has(write.property)) return;
  reportDynamicValue(call, context, {
    ruleId: 'dom-xss-sink',
    sink: `\`Renderer2.setProperty(..., '${write.property}')\``,
    value: write.value,
    advice: "Set `'textContent'` for plain text, or sanitize HTML with `DOMPurify.sanitize(...)` first.",
  });
}

// Lit renders `unsafeHTML(x)` and `unsafeSVG(x)` as markup instead of escaped text.
function checkLitDirective(call: CallExpression, context: SecurityRuleContext) {
  const directive = litUnsafeDirective(call, context.checker);
  const html = call.arguments[0];
  if (!directive || !html) return;
  reportDynamicValue(call, context, {
    ruleId: 'dom-xss-sink',
    sink: `Lit \`${directive}()\``,
    value: html,
    advice:
      'Interpolate plain text into the template directly, which Lit escapes, or sanitize with `DOMPurify.sanitize(...)` first.',
  });
}

function checkAngularBypass(call: CallExpression, { name }: StaticMemberRead, context: SecurityRuleContext) {
  if (originModule(call.expression, context) !== ANGULAR_SANITIZER_MODULE) return;
  const report: SinkReport = {
    ruleId: 'angular-bypass-security-trust',
    sink: `\`${name}()\``,
    advice:
      "This disables Angular's built-in sanitization: sanitize the value with `DOMPurify.sanitize(...)` or avoid bypassing `DomSanitizer`.",
  };
  const assessment = assessFirstArgument(call, context.checker, (value) => assess(value, context), unknownValue);
  reportAssessment(call, context, report, assessment);
}

function literalKeyText(node: Expression, checker: CheckerAdapter): string | undefined {
  const value = unwrap(node);
  if (ts.isTemplateExpression(value))
    return [value.head.text, ...value.templateSpans.map((span) => span.literal.text)].join('_');
  const type = checker.getTypeAtLocation(value);
  return type.flags & ts.TypeFlags.StringLiteral && typeof type.value === 'string' ? type.value : undefined;
}

// `authToken` -> `auth_token`, so the words of a camelCase key can be matched.
function isSensitiveKey(key: string) {
  const normalized = key.replaceAll(/([a-z0-9])([A-Z])/g, '$1_$2').toLowerCase();
  return SENSITIVE_KEY_WORDS.test(normalized) && !NON_SECRET_KEY_WORDS.test(normalized);
}

// Only a `const` keeps its narrowed type across calls, so a mutable read or an awaited value is never trusted.
function isConstEmptyString(node: Expression, checker: CheckerAdapter) {
  if (!ts.isIdentifier(node)) return false;
  const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  const type = checker.getTypeAtLocation(node);
  return Boolean(type.flags & ts.TypeFlags.StringLiteral) && type.value === '';
}

function checkStorage(call: CallExpression, member: StaticMemberRead, context: SecurityRuleContext) {
  const onDevice = isAsyncStorage(member.access.expression, context.checker);
  const webStorage =
    !onDevice && declaredInDomInterface(memberDeclarations(member, context), context, STORAGE_INTERFACES);
  if ((!onDevice && !webStorage) || !call.arguments[0]) return;
  const key = literalKeyText(call.arguments[0], context.checker);
  if (!key || !isSensitiveKey(key)) return;
  const stored = call.arguments[1] && unwrap(call.arguments[1]);
  if (stored) {
    if (ts.isStringLiteralLike(stored) && stored.text === '') return;
    if (isConstEmptyString(stored, context.checker)) return;
  }
  context.report(
    call,
    'frontend-storage-secret-token',
    onDevice
      ? `Storing a credential under \`${key}\` in AsyncStorage keeps it unencrypted on the device, where device backups and other code with file access can read it. ${DEVICE_STORAGE_ADVICE}`
      : `Storing a credential under \`${key}\` in web storage exposes it to any script running on the page (XSS exfiltration). ${STORAGE_ADVICE}`,
  );
}

function propertyKey(property: ObjectLiteralElementLike): string | undefined {
  const name = property.name;
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

function wildcardTargetOrigin(call: CallExpression) {
  const argument = call.arguments[1] && unwrap(call.arguments[1]);
  if (!argument) return false;
  if (ts.isStringLiteralLike(argument)) return argument.text === '*';
  if (!ts.isObjectLiteralExpression(argument)) return false;
  const targetOrigin = argument.properties.find(
    (property): property is PropertyAssignment =>
      ts.isPropertyAssignment(property) && propertyKey(property) === 'targetOrigin',
  );
  const value = targetOrigin && unwrap(targetOrigin.initializer);
  return !!value && ts.isStringLiteralLike(value) && value.text === '*';
}

function carriesSensitiveKey(message: Expression | undefined) {
  const payload = message && unwrap(message);
  if (!payload || !ts.isObjectLiteralExpression(payload)) return false;
  return payload.properties.some((property) => {
    const key = property.name && propertyKey(property);
    return key !== undefined && isSensitiveKey(key);
  });
}

function checkPostMessageSender(call: CallExpression, member: StaticMemberRead, context: SecurityRuleContext) {
  if (
    !declaredInDomInterface(memberDeclarations(member, context), context, WINDOW_INTERFACES) ||
    !wildcardTargetOrigin(call)
  )
    return;
  context.report(
    call,
    'postmessage-missing-origin-check',
    "Calling `postMessage(..., '*')` delivers the message to whatever origin currently occupies the target window. Name the exact recipient origin instead of `'*'`.",
    carriesSensitiveKey(call.arguments[0]) ? undefined : WILDCARD_REASON,
  );
}

// `self` is the worker scope in worker files, which have no page to spoof; only a page's own window
// is checked.
function listensOnWindow(member: StaticMemberRead, context: SecurityRuleContext) {
  const receiver = unwrap(member.access.expression);
  if (ts.isIdentifier(receiver) && receiver.text === 'self') return false;
  return declaredInDomInterface(memberDeclarations(member, context), context, WINDOW_INTERFACES);
}

function reportMessageListener(node: Node, context: SecurityRuleContext, finding: { advisory?: string } | undefined) {
  if (!finding) return;
  context.report(
    node,
    'postmessage-missing-origin-check',
    'This `message` listener reads `event.data` without checking `event.origin` or `event.source`, so any window or iframe can send it spoofed messages. Compare `event.origin` with the expected origin before using the data.',
    finding.advisory,
  );
}

function checkMessageListener(call: CallExpression, member: StaticMemberRead, context: SecurityRuleContext) {
  if (call.arguments.length < 2 || !listensOnWindow(member, context)) return;
  const eventName = unwrap(call.arguments[0]);
  if (!ts.isStringLiteralLike(eventName) || eventName.text !== 'message') return;
  reportMessageListener(call, context, assessMessageListener(call.arguments[1], context.checker));
}

// `window.onmessage = (event) => ...`: the property every window inherits from `WindowEventHandlers`.
// Workers, ports and channels declare their own `onmessage` and are not windows.
function checkMessageHandlerProperty(node: BinaryExpression, target: StaticMemberRead, context: SecurityRuleContext) {
  if (node.operatorToken.kind !== ts.SyntaxKind.EqualsToken || !listensOnWindowHandlers(target, context)) return;
  reportMessageListener(node, context, assessMessageListener(node.right, context.checker));
}

function listensOnWindowHandlers(member: StaticMemberRead, context: SecurityRuleContext) {
  const receiver = unwrap(member.access.expression);
  if (ts.isIdentifier(receiver) && receiver.text === 'self') return false;
  return declaredInDomInterface(memberDeclarations(member, context), context, WINDOW_HANDLER_INTERFACES);
}

// Angular's `@HostListener('window:message', ['$event'])` on a component or directive method.
function checkHostMessageListener(call: CallExpression, context: SecurityRuleContext) {
  const listener = hostMessageListener(call, context.checker);
  if (!listener) return;
  const finding =
    listener.kind === 'data-only' ? {} : assessMessageMethod(listener.handler, context.checker, listener.eventIndex);
  reportMessageListener(call, context, finding);
}

type CallHandler = (call: CallExpression, member: StaticMemberRead, context: SecurityRuleContext) => void;

const callHandlers = new Map<string, CallHandler>([
  ...[...ANGULAR_BYPASS_METHODS].map((name): [string, CallHandler] => [name, checkAngularBypass]),
  ['setItem', checkStorage],
  ['setProperty', checkRendererProperty],
  ['postMessage', checkPostMessageSender],
  ['addEventListener', checkMessageListener],
]);

function checkCall(call: CallExpression, context: SecurityRuleContext) {
  if (context.fileContext.isTestSource) return;
  if (ts.isIdentifier(unwrap(call.expression))) {
    checkLitDirective(call, context);
    checkHostMessageListener(call, context);
    return;
  }
  const member = staticMemberRead(unwrap(call.expression));
  if (member && DOM_HTML_METHODS.has(member.name)) return checkDomHtmlMethod(call, member, context);
  if (member) callHandlers.get(member.name)?.(call, member, context);
}

function importedModules(sourceFile: SourceFile) {
  const modules = new Set<string>();
  for (const statement of sourceFile.statements) {
    if (ts.isImportDeclaration(statement) && ts.isStringLiteral(statement.moduleSpecifier))
      modules.add(statement.moduleSpecifier.text);
  }
  return modules;
}

function importsPackage(sourceFile: SourceFile, packages: readonly string[]) {
  return [...importedModules(sourceFile)].some((module) =>
    packages.some((name) => module === name || module.startsWith(`${name}/`)),
  );
}

function isReactAttribute(attribute: JsxAttribute, context: SecurityRuleContext) {
  const declarations = declarationsOf(attribute.name, context);
  const typedByReact = declarations.some((declaration) =>
    REACT_TYPES_PATH.test(normalizeSlashes(declaration.getSourceFile().fileName)),
  );
  if (typedByReact || importsPackage(attribute.getSourceFile(), REACT_PACKAGES)) return true;
  // The automatic JSX runtime needs no React import. An attribute without resolved types declares
  // only itself; then the project's manifest tells React apart from other JSX.
  const sourceFile = attribute.getSourceFile();
  const untyped = declarations.every((declaration) => declaration.getSourceFile() === sourceFile);
  return untyped && REACT_PACKAGES.some((name) => projectDeclares(sourceFile.fileName, name));
}

function htmlProperty(object: ObjectLiteralExpression) {
  return object.properties.find(
    (property): property is PropertyAssignment | ShorthandPropertyAssignment =>
      (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
      propertyKey(property) === '__html',
  );
}

// Solid sets an element's `innerHTML={html}` prop as written, with no sanitizing.
function checkSolidInnerHtml(attribute: JsxAttribute, context: SecurityRuleContext) {
  const tagName = attribute.parent.parent.tagName;
  const value = attribute.initializer && ts.isJsxExpression(attribute.initializer) && attribute.initializer.expression;
  if (!value || !ts.isIdentifier(tagName) || !/^[a-z]/.test(tagName.text)) return;
  if (!isSolidJsxFile(attribute.getSourceFile())) return;
  reportDynamicValue(attribute, context, {
    ruleId: 'dom-xss-sink',
    sink: 'the Solid `innerHTML` prop',
    value,
    advice: 'Render the text as a child, which Solid escapes, or sanitize HTML with `DOMPurify.sanitize(...)` first.',
  });
}

function checkJsxAttribute(attribute: JsxAttribute, context: SecurityRuleContext) {
  if (context.fileContext.isTestSource || !ts.isIdentifier(attribute.name)) return;
  if (attribute.name.text === 'innerHTML') return checkSolidInnerHtml(attribute, context);
  if (attribute.name.text !== 'dangerouslySetInnerHTML') return;
  if (!attribute.initializer || !ts.isJsxExpression(attribute.initializer) || !attribute.initializer.expression) return;
  const object = unwrap(attribute.initializer.expression);
  if (!ts.isObjectLiteralExpression(object)) return;
  const property = htmlProperty(object);
  if (!property || isJsonScript(attribute) || !isReactAttribute(attribute, context)) return;
  reportDynamicValue(attribute, context, {
    ruleId: 'react-dangerously-set-inner-html',
    sink: '`dangerouslySetInnerHTML`',
    hasDomPurify: hasDomPurifyAt(attribute, context.checker),
    value: ts.isShorthandPropertyAssignment(property) ? property.name : property.initializer,
    advice: 'Sanitize with `DOMPurify.sanitize(...)` or render JSX elements instead.',
  });
}

// `h('div', { innerHTML })` with `h` imported from vue, or the Vue 2 `domProps: { innerHTML }` form
// in a vue file.
function isVueRenderOptions(property: PropertyAssignment, context: SecurityRuleContext) {
  const owner = property.parent.parent;
  if (ts.isPropertyAssignment(owner)) {
    return propertyKey(owner) === 'domProps' && importsPackage(property.getSourceFile(), ['vue']);
  }
  const isCall = ts.isCallExpression(owner) && ts.isIdentifier(owner.expression);
  return isCall && moduleOfDeclaration(declarationsOf(owner.expression, context)[0]) === 'vue';
}

function checkProperty(property: Node, context: SecurityRuleContext) {
  if (context.fileContext.isTestSource || !ts.isPropertyAssignment(property)) return;
  if (propertyKey(property) !== 'innerHTML' || !isVueRenderOptions(property, context)) return;
  reportDynamicValue(property, context, {
    ruleId: 'vue-v-html-unsanitized',
    sink: 'a Vue render function `innerHTML`',
    value: property.initializer,
    advice: 'Sanitize the HTML with `DOMPurify.sanitize(...)` or render plain text children.',
  });
}

export { checkAssignment, checkCall, checkJsxAttribute, checkProperty };
export {
  MAX_DEPTH,
  declarationsOf,
  declaredInDefaultLibrary,
  declaredInitializer,
  memberChain,
  moduleOfDeclaration,
  originModule,
  untrustedMemberLabel,
  unwrap,
  urlControlledLabel,
};
