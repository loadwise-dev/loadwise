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
import { ts } from '../../shared/analysis/compiler.js';

import { hasDomPurifyAt, isJsonScript, jsonScriptAdvice } from './react-html.js';
import { projectDeclares } from './package-manifest.js';
import { assessMessageListener } from './message-effects.js';
import { checkHostMessageListener, reportMessageListener } from './message-listeners.js';
import { carriesSensitiveKey, propertyKey, wildcardTargetOrigin } from './message-payload.js';
import { storedCredentialKey } from './storage-keys.js';
import { isUnresolvedVueElementRef } from './vue-element-refs.js';
import {
  isAngularNativeElement,
  isAsyncStorage,
  isSolidJsxFile,
  litUnsafeDirective,
  rendererHtmlProperty,
} from './framework-sinks.js';

import { assessFirstArgument } from './literals.js';
import type {
  BinaryExpression,
  CallExpression,
  Expression,
  JsxAttribute,
  Node,
  ObjectLiteralExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  SourceFile,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import {
  ANGULAR_SANITIZER_MODULE,
  assess,
  declarationsOf,
  declaredInDomInterface,
  memberDeclarations,
  moduleOfDeclaration,
  originModule,
  staticMemberRead,
  unknownValue,
  unwrap,
} from './frontend-assessment.js';
import type { Assessment, StaticMemberRead } from './frontend-assessment.js';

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
const WINDOW_INTERFACES = new Set(['Window']);
const WINDOW_HANDLER_INTERFACES = new Set(['WindowEventHandlers']);
const STORAGE_INTERFACES = new Set(['Storage']);
const REACT_PACKAGES = ['react', 'preact'];
const REACT_TYPES_PATH = /\/node_modules\/(?:@types\/)?(?:react|preact)\//;
const STORAGE_ADVICE =
  'Store session credentials in `HttpOnly`, `Secure`, `SameSite` cookies instead, so scripts on the page cannot read them.';
const DEVICE_STORAGE_ADVICE =
  'Keep credentials in the platform keystore instead, for example with `expo-secure-store` or `react-native-keychain`.';
const WILDCARD_REASON =
  "Posting to '*' is harmless for public data; confirm the message carries nothing sensitive, or name the recipient origin.";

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
    isAngularNativeElement(target.access.expression, context.checker) ||
    isUnresolvedVueElementRef(target.access.expression, context.checker)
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

function checkStorage(call: CallExpression, member: StaticMemberRead, context: SecurityRuleContext) {
  const onDevice = isAsyncStorage(member.access.expression, context.checker);
  const webStorage =
    !onDevice && declaredInDomInterface(memberDeclarations(member, context), context, STORAGE_INTERFACES);
  const key = onDevice || webStorage ? storedCredentialKey(call, context.checker) : undefined;
  if (!key) return;
  context.report(
    call,
    'frontend-storage-secret-token',
    onDevice
      ? `Storing a credential under \`${key}\` in AsyncStorage keeps it unencrypted on the device, where device backups and other code with file access can read it. ${DEVICE_STORAGE_ADVICE}`
      : `Storing a credential under \`${key}\` in web storage exposes it to any script running on the page (XSS exfiltration). ${STORAGE_ADVICE}`,
  );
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
function listensOnWindow(member: StaticMemberRead, context: SecurityRuleContext, interfaces = WINDOW_INTERFACES) {
  const receiver = unwrap(member.access.expression);
  if (ts.isIdentifier(receiver) && receiver.text === 'self') return false;
  return declaredInDomInterface(memberDeclarations(member, context), context, interfaces);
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
  if (node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  if (!listensOnWindow(target, context, WINDOW_HANDLER_INTERFACES)) return;
  reportMessageListener(node, context, assessMessageListener(node.right, context.checker));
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
  if (!property || !isReactAttribute(attribute, context)) return;
  const jsonScript = isJsonScript(attribute);
  reportDynamicValue(attribute, context, {
    ruleId: 'react-dangerously-set-inner-html',
    sink: '`dangerouslySetInnerHTML`',
    hasDomPurify: !jsonScript && hasDomPurifyAt(attribute, context.checker),
    value: ts.isShorthandPropertyAssignment(property) ? property.name : property.initializer,
    advice: jsonScript ? jsonScriptAdvice : 'Sanitize with `DOMPurify.sanitize(...)` or render JSX elements instead.',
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
} from './frontend-assessment.js';
