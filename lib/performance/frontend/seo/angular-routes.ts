// angular-route-missing-title: an Angular route that renders a page without a `title` while other routes in the
// same table set one. The Router's title strategy only writes the document title for routes that define one, so
// navigating to this route keeps the previous page's title, and a server-rendered response carries none of its own.
import { ts } from '../../../shared/analysis/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  staticPropertyName,
  unwrapExpression,
} from '../../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../../../security/bindings.js';
import type { CheckerAdapter, PerformanceRuleContext } from '../../../shared/types.js';
import type {
  ArrayLiteralExpression,
  Expression,
  Node,
  ObjectLiteralExpression,
  SourceFile,
  TypeNode,
} from 'typescript';
import { hasPrivateSegment, inPrivatePackage } from './next-routes.js';
import { walkAll } from '../frontend-helpers.js';

const RULE_ID = 'angular-route-missing-title';
const ROUTER_MODULE = '@angular/router';
const ROUTE_CONFIG_METHODS = new Set(['forRoot', 'forChild']);
// Properties that make an entry something other than a page of its own: a redirect, a lazy child table, or a
// secondary outlet, whose title the Router never reads.
const NON_PAGE_PROPERTIES = ['redirectTo', 'loadChildren', 'outlet'];
const PAGE_PROPERTIES = ['component', 'loadComponent'];

function isRouterImport(name: Node | undefined, exported: string, checker: CheckerAdapter): boolean {
  const binding = importedFrom(name, checker);
  return binding?.module === ROUTER_MODULE && binding.exported === exported;
}

// `Routes` or `Route[]` imported from the Angular router.
function isRoutesType(type: TypeNode | undefined, checker: CheckerAdapter): boolean {
  if (!type) return false;
  if (ts.isTypeReferenceNode(type)) return isRouterImport(type.typeName, 'Routes', checker);
  return (
    ts.isArrayTypeNode(type) &&
    ts.isTypeReferenceNode(type.elementType) &&
    isRouterImport(type.elementType.typeName, 'Route', checker)
  );
}

// `provideRouter(routes)`, `RouterModule.forRoot(routes)` or `RouterModule.forChild(routes)`.
function isRouterConfigCall(call: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(call)) return false;
  const callee = unwrapExpression(call.expression);
  if (ts.isIdentifier(callee)) return isRouterImport(callee, 'provideRouter', checker);
  return (
    ts.isPropertyAccessExpression(callee) &&
    ROUTE_CONFIG_METHODS.has(callee.name.text) &&
    isRouterImport(unwrapExpression(callee.expression), 'RouterModule', checker)
  );
}

// An array the Angular router reads as a route table: annotated `Routes`, checked with `satisfies Routes`, or
// passed straight to the router's configuration.
function isRouteTable(array: ArrayLiteralExpression, checker: CheckerAdapter): boolean {
  let child: Node = array;
  let parent = array.parent;
  while (ts.isParenthesizedExpression(parent)) [child, parent] = [parent, parent.parent];
  if (ts.isVariableDeclaration(parent)) return parent.initializer === child && isRoutesType(parent.type, checker);
  if (ts.isSatisfiesExpression(parent) || ts.isAsExpression(parent)) return isRoutesType(parent.type, checker);
  return ts.isCallExpression(parent) && parent.arguments[0] === child && isRouterConfigCall(parent, checker);
}

// The entry's statically named properties, or undefined when a spread, a computed key or a method makes it unclear.
function routeProperties(entry: ObjectLiteralExpression): Map<string, Expression> | undefined {
  const properties = new Map<string, Expression>();
  for (const property of entry.properties) {
    const value = ts.isPropertyAssignment(property)
      ? unwrapExpression(property.initializer)
      : ts.isShorthandPropertyAssignment(property)
        ? property.name
        : undefined;
    const name = property.name && staticPropertyName(property.name);
    if (!value || !name) return undefined;
    properties.set(name, value);
  }
  return properties;
}

function setsTitle(title: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!title) return false;
  const value = unwrapExpression((ts.isIdentifier(title) && constInitializer(title, checker)) || title);
  if (!value || ts.isVoidExpression(value) || value.kind === ts.SyntaxKind.NullKeyword) return false;
  if (isUnshadowedGlobal(value, 'undefined', checker)) return false;
  if (ts.isStringLiteralLike(value) && value.text.trim() === '') return false;
  return true;
}

function pathSegments(properties: Map<string, Expression>): string[] | undefined {
  const value = properties.get('path');
  if (value === undefined) return [];
  return ts.isStringLiteralLike(value) ? value.text.split('/').filter(Boolean) : undefined;
}

interface RouteTree {
  titled: number;
  untitled: Set<ObjectLiteralExpression>;
}

function childArray(value: Expression | undefined, checker: CheckerAdapter): ArrayLiteralExpression | undefined {
  const children = value && ts.isIdentifier(value) ? constInitializer(value, checker) : value;
  if (children && ts.isArrayLiteralExpression(children) && children.getSourceFile() === value?.getSourceFile())
    return children;
}

// Collects the page entries no title reaches: the Router takes the deepest title on the active branch, so a
// parent's title covers its children.
function collectRoutes(array: ArrayLiteralExpression, tree: RouteTree, checker: CheckerAdapter) {
  const pending = [
    {
      entries: array.elements[Symbol.iterator](),
      inheritedTitle: false,
      inheritedPrivate: false,
    },
  ];
  // Multiple routes can reuse the same table. Only the two inherited conditions change its findings.
  const visited = new Map([[array, new Set(['false:false'])]]);
  for (let branch = pending.at(-1); branch; branch = pending.at(-1)) {
    const next = branch.entries.next();
    if (next.done) {
      pending.pop();
      continue;
    }
    const entry = unwrapExpression(next.value);
    if (!ts.isObjectLiteralExpression(entry)) continue;
    const properties = routeProperties(entry);
    const segments = properties && pathSegments(properties);
    if (!properties || !segments) continue;
    // Secondary outlets have their own router subtree; their title and children are not part of primary-outlet page titles.
    if (properties.has('outlet')) continue;
    const titled = setsTitle(properties.get('title'), checker);
    const privateRoute = branch.inheritedPrivate || hasPrivateSegment(segments);
    const children = properties.get('children');
    const nested = childArray(children, checker);
    if (nested) {
      // A custom title strategy may read a title from a key under `data`.
      const inheritedTitle = branch.inheritedTitle || titled || properties.has('data');
      const conditions = `${inheritedTitle}:${privateRoute}`;
      const priorVisits = visited.get(nested) ?? new Set<string>();
      if (!priorVisits.has(conditions)) {
        priorVisits.add(conditions);
        visited.set(nested, priorVisits);
        pending.push({ entries: nested.elements[Symbol.iterator](), inheritedTitle, inheritedPrivate: privateRoute });
      }
    }
    const publicRoute =
      !privateRoute && !NON_PAGE_PROPERTIES.some((name) => properties.has(name)) && !segments.includes('**');
    const isPage = publicRoute && !children && PAGE_PROPERTIES.some((name) => properties.has(name));
    if (publicRoute && (isPage || nested) && titled) tree.titled++;
    if (isPage && !branch.inheritedTitle && !titled && !properties.has('data')) tree.untitled.add(entry);
  }
}

// Names of tables used as another route's `children` in this file: the parent's title and path reach them.
function childTableNames(sourceFile: SourceFile): Set<string> {
  const names = new Set<string>();
  walkAll(sourceFile, (node) => {
    if (ts.isShorthandPropertyAssignment(node) && node.name.text === 'children') names.add(node.name.text);
    if (!ts.isPropertyAssignment(node) || staticPropertyName(node.name) !== 'children') return;
    const value = unwrapExpression(node.initializer);
    if (ts.isIdentifier(value)) names.add(value.text);
  });
  return names;
}

// The variable a route table initializes, such as `children` in `const children: Routes = [...]`.
function tableName(array: ArrayLiteralExpression): string | undefined {
  let parent = array.parent;
  while (ts.isParenthesizedExpression(parent) || ts.isSatisfiesExpression(parent) || ts.isAsExpression(parent))
    parent = parent.parent;
  return ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name) ? parent.name.text : undefined;
}

function checkAngularRouteTitles(sourceFile: SourceFile, { checker, report }: PerformanceRuleContext): void {
  if (!sourceFile.text.includes(ROUTER_MODULE) || inPrivatePackage(sourceFile.fileName)) return;
  const childTables = childTableNames(sourceFile);
  walkAll(sourceFile, (node) => {
    if (!ts.isArrayLiteralExpression(node) || !isRouteTable(node, checker)) return;
    const name = tableName(node);
    if (name && childTables.has(name)) return;
    const tree: RouteTree = { titled: 0, untitled: new Set() };
    collectRoutes(node, tree, checker);
    // A table where no route sets a title names its pages some other way (the Title service in each component).
    if (!tree.titled) return;
    for (const entry of tree.untitled)
      report(
        entry,
        RULE_ID,
        "This route renders a page but sets no `title`, while other routes in the table do. The Router only updates the document title for routes that define one, so navigating here keeps the previous page's title and a server-rendered response has none of its own. Add `title: '…'` (or a title resolver) to the route.",
      );
  });
}

export { checkAngularRouteTitles };
