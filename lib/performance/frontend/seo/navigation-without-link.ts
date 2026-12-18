// frontend-navigation-without-link: an onClick handler whose only work is navigating to an internal
// path. The element has no href, so crawlers never discover the target and users cannot open it in
// a new tab. Handlers that do anything besides navigating are actions and stay quiet.
import path from 'node:path';
import { ts } from '../../../shared/analysis/compiler.js';
import { constInitializer, isUnshadowedGlobal, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../../shared/types.js';
import type { Expression, Identifier, JsxAttribute, JsxOpeningLikeElement, TemplateExpression } from 'typescript';
import { importedName } from '../frontend-helpers.js';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { nearestPackageRoot } from './package-inventory.js';
import { hasBitFlag } from '../../../shared/analysis/ast-helpers.js';

const RULE_ID = 'frontend-navigation-without-link';
/** The fix sentence for the message, naming the link component of the router in use. */
type LinkAdvice = (target: string) => string;
const REACT_LINK: LinkAdvice = (target) =>
  `Render a <Link href={${target}}> (next/link or react-router) or an <a href> styled as needed instead.`;
const SOLID_LINK: LinkAdvice = (target) =>
  `Render an <A href={${target}}> from @solidjs/router (a plain <a href> on Router 2) styled as needed instead.`;
// preact-iso and preact-router both intercept clicks on plain anchors, so an <a href> stays a client-side navigation.
const PREACT_LINK: LinkAdvice = (target) =>
  `Render an <a href={${target}}> styled as needed instead; the router handles its clicks without a page reload.`;
// A hook whose result navigates: called directly (`navigate(path)`) or through `method` (`router.push(path)`).
const ROUTER_HOOKS: ReadonlyArray<{ hook: string; modules: readonly string[]; method?: string; advice: LinkAdvice }> = [
  { hook: 'useRouter', modules: ['next/navigation', 'next/router'], method: 'push', advice: REACT_LINK },
  { hook: 'useNavigate', modules: ['react-router', 'react-router-dom'], advice: REACT_LINK },
  { hook: 'useNavigate', modules: ['@solidjs/router'], advice: SOLID_LINK },
  { hook: 'useLocation', modules: ['preact-iso'], method: 'route', advice: PREACT_LINK },
];
type RouterHook = (typeof ROUTER_HOOKS)[number];
// `A` is the @solidjs/router link (Router 0.x and 1.x).
const LINK_TAGS = new Set(['a', 'A', 'Link', 'NavLink']);
const JSX_FILE = /\.[jt]sx$/i;
const API_PATH = /^\/api(?:[/?#]|$)/i;
const PRIVATE_TARGET_REASON =
  'The target is a signed-in or transactional page that crawlers never reach; a real link still lets users open it in a new tab.';
const PRIVATE_APP_REASON =
  'This package is a dashboard or admin app that crawlers never reach; a real link still lets users open the page in a new tab.';

interface NavigationTarget {
  /** The target as written, for the message. */
  source: string;
  /** The literal path, or the static start of a template. */
  path: string;
  advice: LinkAdvice;
}

// `/${slug}/settings/domains` as `/\0/settings/domains`: the static segments after an interpolation still
// name the area, and the placeholder never matches one.
function templatePath(template: TemplateExpression): string {
  return template.head.text + template.templateSpans.map((span) => `\0${span.literal.text}`).join('');
}

// `'/pricing'` or `` `/products/${id}` ``: a same-site page a link could point at. `/api/` targets are
// actions or downloads, not pages.
function internalPath(expression: Expression | undefined, advice: LinkAdvice): NavigationTarget | undefined {
  const value = unwrapExpression(expression);
  if (!value) return;
  const text = ts.isStringLiteralLike(value)
    ? value.text
    : ts.isTemplateExpression(value)
      ? value.head.text
      : undefined;
  if (!text?.startsWith('/') || text.startsWith('//') || API_PATH.test(text)) return;
  return { source: value.getText(), path: ts.isTemplateExpression(value) ? templatePath(value) : text, advice };
}

// `/account/settings` or `/dashboard?tab=1`: a signed-in area crawlers never reach.
function isPrivateTarget(target: NavigationTarget): boolean {
  return hasPrivateSegment(target.path.split(/[?#]/)[0].split('/').filter(Boolean));
}

function contextualReason(target: NavigationTarget, fileName: string): string | undefined {
  if (isPrivateTarget(target)) return PRIVATE_TARGET_REASON;
  if (inPrivatePackage(fileName)) return PRIVATE_APP_REASON;
  // A public route named /examples is different from a standalone example package.
  const root = nearestPackageRoot(path.dirname(path.resolve(fileName)));
  if (root && (path.basename(root) === 'examples' || path.basename(path.dirname(root)) === 'examples'))
    return 'This navigation belongs to an example package. Check whether it is published as a crawlable site.';
}

// `useRouter()` itself, or a const holding its result.
function routerHook(expression: Expression, checker: CheckerAdapter): RouterHook | undefined {
  const call = ts.isIdentifier(expression) ? constInitializer(expression, checker) : expression;
  if (!call || !ts.isCallExpression(call)) return;
  return ROUTER_HOOKS.find(({ hook, modules }) => importedName(call.expression, checker, modules) === hook);
}

// `const { route } = useLocation()`: the identifier is the hook's navigating method, destructured.
function destructuredHookMethod(identifier: Identifier, checker: CheckerAdapter): RouterHook | undefined {
  const element = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!element || !ts.isBindingElement(element) || element.dotDotDotToken) return;
  const declaration = element.parent.parent;
  if (!ts.isObjectBindingPattern(element.parent) || !ts.isVariableDeclaration(declaration)) return;
  if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) || !declaration.initializer) return;
  const property = element.propertyName ?? element.name;
  const router = routerHook(unwrapExpression(declaration.initializer), checker);
  return ts.isIdentifier(property) && router?.method === property.text ? router : undefined;
}

// The router call a navigation goes through, as the advice for its link component.
function routerCallAdvice(callee: Expression, checker: CheckerAdapter): LinkAdvice | undefined {
  if (ts.isPropertyAccessExpression(callee)) {
    const owner = unwrapExpression(callee.expression);
    if (callee.name.text === 'assign' && isWindowLocation(owner, checker)) return REACT_LINK;
    const router = routerHook(owner, checker);
    return router?.method === callee.name.text ? router.advice : undefined;
  }
  if (!ts.isIdentifier(callee)) return;
  const router = routerHook(callee, checker);
  if (router && !router.method) return router.advice;
  const destructured = destructuredHookMethod(callee, checker);
  if (destructured) return destructured.advice;
  // preact-router exports `route(path)` as a plain function, not a hook.
  if (importedName(callee, checker, ['preact-router']) === 'route') return PREACT_LINK;
}

function isWindowLocation(expression: Expression, checker: CheckerAdapter): boolean {
  const target = unwrapExpression(expression);
  if (isUnshadowedGlobal(target, 'location', checker)) return true;
  return (
    ts.isPropertyAccessExpression(target) &&
    target.name.text === 'location' &&
    isUnshadowedGlobal(unwrapExpression(target.expression), 'window', checker)
  );
}

// The path a single navigation statement goes to: router.push(path), navigate(path), route(path),
// location.assign(path) or location.href = path.
function navigationTarget(expression: Expression, checker: CheckerAdapter): NavigationTarget | undefined {
  const node = unwrapExpression(expression);
  if (ts.isCallExpression(node) && node.arguments.length === 1) {
    const advice = routerCallAdvice(unwrapExpression(node.expression), checker);
    return advice && internalPath(node.arguments[0], advice);
  }
  if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const assigned = unwrapExpression(node.left);
  const isHref =
    ts.isPropertyAccessExpression(assigned) &&
    assigned.name.text === 'href' &&
    isWindowLocation(assigned.expression, checker);
  if (isHref || isWindowLocation(assigned, checker)) return internalPath(node.right, REACT_LINK);
}

function handlerNavigation(attribute: JsxAttribute, checker: CheckerAdapter): NavigationTarget | undefined {
  const initializer = attribute.initializer;
  if (!initializer || !ts.isJsxExpression(initializer)) return;
  const handler = unwrapExpression(initializer.expression);
  if (!handler || !(ts.isArrowFunction(handler) || ts.isFunctionExpression(handler))) return;
  if (!ts.isBlock(handler.body)) return navigationTarget(handler.body, checker);
  const [only, ...rest] = handler.body.statements;
  if (only && !rest.length && ts.isExpressionStatement(only)) return navigationTarget(only.expression, checker);
}

function elementTag(element: JsxOpeningLikeElement): string {
  const tag = element.tagName;
  return ts.isIdentifier(tag) ? tag.text : tag.getText();
}

// Called for each JSX opening or self-closing element from the frontend node walk.
function checkNavigationWithoutLink(element: JsxOpeningLikeElement, { checker, report }: PerformanceRuleContext): void {
  for (const attribute of element.attributes.properties) {
    if (!ts.isJsxAttribute(attribute) || !ts.isIdentifier(attribute.name) || attribute.name.text !== 'onClick')
      continue;
    const tag = elementTag(element);
    if (LINK_TAGS.has(tag) || !JSX_FILE.test(element.getSourceFile().fileName)) return;
    const target = handlerNavigation(attribute, checker);
    if (!target) continue;
    report(
      attribute,
      RULE_ID,
      `This <${tag}> navigates to ${target.source} only from onClick, so it has no href: crawlers never discover the target page and users cannot open it in a new tab. ${target.advice(target.source)}`,
      contextualReason(target, element.getSourceFile().fileName),
    );
  }
}

export { checkNavigationWithoutLink };
