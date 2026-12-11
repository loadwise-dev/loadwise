// Frontend render-cost rules that read the shape of a component rather than one call:
// - react-component-defined-in-component
// - angular-ngfor-missing-trackby
import path from 'node:path';
import * as bundled from 'typescript';
import { ts } from '../engine/compiler.js';
import { realTarget } from '../../shared/system/real-target.js';
import { isPathInside } from '../../shared/system/path-inside.js';
import { findRepositoryRoot } from '../../shared/formats/finding-location.js';
import { findProjectRoot } from '../schema/context.js';
import {
  effectiveProperty,
  isUnshadowedGlobal,
  resolveImportedBinding,
  staticPropertyName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { REACT_MODULES, importedName, walkAll, walkSkippingFunctions } from './frontend-helpers.js';
import { staticEmailReason } from './static-email-render.js';
import { angularTrackingCandidate } from './template-tracking.js';
import type {
  ArrowFunction,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  Node,
  ObjectLiteralExpression,
  PropertyAssignment,
  ReturnStatement,
  Statement,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

type FunctionNode = FunctionDeclaration | ArrowFunction | FunctionExpression;

const COMPONENT_NAME = /^[A-Z]/;
// `*ngFor="let item of items; trackBy: byId"`, in either quote style; the expression never contains its own quote.
const NG_FOR_ATTRIBUTE = /\*ngFor\s*=\s*(?:"([^"]*)"|'([^']*)')/g;
// Only an array of string and number literals keeps its identities; objects, calls and spreads do not.
const LITERAL_ITEM = String.raw`(?:'[^']*'|"[^"]*"|-?\d+(?:\.\d+)?)`;
const STATIC_ARRAY_SOURCE = new RegExp(
  String.raw`\bof\s+\[\s*(?:${LITERAL_ITEM}\s*(?:,\s*${LITERAL_ITEM}\s*)*)?\](?:\s+as\s+[\w$]+)?\s*(?:;|$)`,
);
// A `trackBy` binding in the microsyntax (`trackBy: fn` or `trackBy fn`), not a property or a `let` or `as` local of
// that name, though one after a member named `as` is still a binding. String literals are blanked before matching.
const TRACK_BY = /(?<![.\w$])(?<!(?<![.\w$])(?:let|as)\s+)trackBy(?:\s*:|\s+[\w$])/;
const QUOTED_TEXT = /'(?:\\[\s\S]|[^'\\])*'|"(?:\\[\s\S]|[^"\\])*"|`(?:\\[\s\S]|[^`\\])*`/g;
// A terminated comment, or an unterminated `<!--` and everything after it, so no `<!--` survives.
const HTML_COMMENT = /<!--[\s\S]*?(?:-->|$)/g;
const CONTROL_CHARACTERS = /\p{Cc}/gu;
const REACT_COMPONENT_WRAPPERS = new Set(['memo', 'forwardRef']);
const HTML_FILE = /\.html?$/i;

// --- React: component defined inside a component
// ------------------------------------------------------------------------------

function isFunctionNode(node: Node): node is FunctionNode {
  return ts.isFunctionDeclaration(node) || ts.isArrowFunction(node) || ts.isFunctionExpression(node);
}

// The function declaration itself, or the variable it initialises: the node the checker reports as
// the declaration of the component's name.
function declarationOf(fn: FunctionNode, checker: CheckerAdapter): Node | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn.name ? fn : undefined;
  const parent = fn.parent;
  if (ts.isVariableDeclaration(parent) && parent.initializer === fn) return parent;
  return wrappingVariable(fn, checker);
}

function declaredName(fn: FunctionNode, checker: CheckerAdapter): string | undefined {
  if (ts.isFunctionDeclaration(fn)) return fn.name?.text;
  const parent = fn.parent;
  const variable =
    ts.isVariableDeclaration(parent) && parent.initializer === fn ? parent : wrappingVariable(fn, checker);
  return variable && ts.isIdentifier(variable.name) ? variable.name.text : undefined;
}

function isDefaultReactDestructure(identifier: Identifier, checker: CheckerAdapter): boolean {
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (
    !declaration ||
    !ts.isBindingElement(declaration) ||
    declaration.dotDotDotToken ||
    declaration.initializer ||
    !ts.isObjectBindingPattern(declaration.parent)
  )
    return false;
  const variable = declaration.parent.parent;
  if (
    !ts.isVariableDeclaration(variable) ||
    !ts.isVariableDeclarationList(variable.parent) ||
    !hasBitFlag(variable.parent.flags, ts.NodeFlags.Const) ||
    !variable.initializer
  )
    return false;
  const owner = resolveImportedBinding(unwrapExpression(variable.initializer), checker);
  const member = staticPropertyName(declaration.propertyName ?? identifier);
  return Boolean(
    owner &&
    owner.exported === 'default' &&
    REACT_MODULES.includes(owner.module) &&
    member &&
    REACT_COMPONENT_WRAPPERS.has(member),
  );
}

// Match wrappers by their React binding, including aliases and the UMD global.
function isComponentWrapper(callee: Expression, checker: CheckerAdapter): boolean {
  const imported = importedName(callee, checker, REACT_MODULES);
  if (imported) return REACT_COMPONENT_WRAPPERS.has(imported);
  const target = unwrapExpression(callee);
  if (ts.isIdentifier(target)) {
    const binding = resolveImportedBinding(target, checker);
    return binding
      ? Boolean(
          binding.exported && REACT_MODULES.includes(binding.module) && REACT_COMPONENT_WRAPPERS.has(binding.exported),
        )
      : isDefaultReactDestructure(target, checker);
  }
  return (
    ts.isPropertyAccessExpression(target) &&
    REACT_COMPONENT_WRAPPERS.has(target.name.text) &&
    isUnshadowedGlobal(unwrapExpression(target.expression), 'React', checker)
  );
}

// The variable initialised with `memo(fn)` or `forwardRef(fn)`; React documents both as returning a new component.
function wrappingVariable(fn: FunctionNode, checker: CheckerAdapter) {
  const wrapper = fn.parent;
  if (!ts.isCallExpression(wrapper) || wrapper.arguments[0] !== fn) return;
  if (!isComponentWrapper(wrapper.expression, checker)) return;
  const variable = wrapper.parent;
  return ts.isVariableDeclaration(variable) && variable.initializer === wrapper ? variable : undefined;
}

function isJsx(expression: Expression, checker: CheckerAdapter): boolean {
  const target = unwrapExpression(expression);
  if (ts.isJsxElement(target) || ts.isJsxSelfClosingElement(target) || ts.isJsxFragment(target)) return true;
  if (ts.isConditionalExpression(target)) return isJsx(target.whenTrue, checker) || isJsx(target.whenFalse, checker);
  if (ts.isArrayLiteralExpression(target)) return target.elements.some((element) => isJsx(element, checker));
  // `items.map(() => <Row />)`: a callback argument that itself returns JSX.
  if (ts.isCallExpression(target)) {
    return target.arguments.some((argument) => isFunctionNode(argument) && returnsJsx(argument, checker));
  }
  if (!ts.isBinaryExpression(target)) return false;
  const operator = target.operatorToken.kind;
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken) return isJsx(target.right, checker);
  return (
    (operator === ts.SyntaxKind.BarBarToken || operator === ts.SyntaxKind.QuestionQuestionToken) &&
    (isJsx(target.left, checker) || isJsx(target.right, checker))
  );
}

function isInertStatement(statement: Statement): boolean {
  if (statement.kind === ts.SyntaxKind.EmptyStatement) return true;
  if (!ts.isExpressionStatement(statement)) return false;
  const expression = unwrapExpression(statement.expression);
  return ts.isVoidExpression(expression) && ts.isNumericLiteral(unwrapExpression(expression.expression));
}

function clearsReturnedLocal(
  returned: Identifier,
  statement: ReturnStatement,
  declaration: Node,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isBlock(statement.parent)) return false;
  const statements = statement.parent.statements;
  let previousIndex = statements.indexOf(statement) - 1;
  while (previousIndex >= 0 && isInertStatement(statements[previousIndex])) previousIndex--;
  const preceding = statements[previousIndex];
  if (!preceding || !ts.isExpressionStatement(preceding)) return false;
  const assignment = unwrapExpression(preceding.expression);
  if (
    !ts.isBinaryExpression(assignment) ||
    assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !ts.isIdentifier(assignment.left) ||
    assignment.left.text !== returned.text
  )
    return false;
  const value = unwrapExpression(assignment.right);
  return (
    (value.kind === ts.SyntaxKind.NullKeyword || isUnshadowedGlobal(value, 'undefined', checker)) &&
    (checker.getSymbolAtLocation(assignment.left)?.declarations?.includes(declaration) ?? false)
  );
}

function returnsJsx(fn: FunctionNode, checker: CheckerAdapter): boolean {
  if (!fn.body) return false;
  if (!ts.isBlock(fn.body)) return isJsx(fn.body, checker);
  // `const content = <Row />; return content;`, matched by binding so that a shadowing block local or
  // parameter of the same name does not count.
  const jsxLocals = new Set<Node>();
  walkSkippingFunctions(fn.body, (node: Node) => {
    if (ts.isVariableDeclaration(node) && node.initializer && isJsx(node.initializer, checker)) jsxLocals.add(node);
  });
  let found = false;
  walkSkippingFunctions(fn.body, (node: Node) => {
    if (found || !ts.isReturnStatement(node) || !node.expression) return;
    const returned = unwrapExpression(node.expression);
    found =
      isJsx(returned, checker) ||
      (ts.isIdentifier(returned) &&
        Boolean(
          checker
            .getSymbolAtLocation(returned)
            ?.declarations?.some(
              (declaration) => jsxLocals.has(declaration) && !clearsReturnedLocal(returned, node, declaration, checker),
            ),
        ));
  });
  return found;
}

// `function Row() {}`, `const Row = () => ...`, `const Row = memo(() => ...)` / `forwardRef(...)`.
function isComponent(fn: FunctionNode, checker: CheckerAdapter): boolean {
  const name = declaredName(fn, checker);
  return name !== undefined && COMPONENT_NAME.test(name);
}

// Only the nearest function counts: a component declared inside a callback of the outer component
// is not matched, which keeps render-prop shapes out.
function enclosingFunction(node: Node): FunctionNode | undefined {
  let current = node.parent;
  while (current && !ts.isSourceFile(current)) {
    if (isFunctionNode(current)) return current;
    if (ts.isClassLike(current)) return;
    current = current.parent;
  }
}

function declaredIdentifier(declaration: Node | undefined): Identifier | undefined {
  if (!declaration || !(ts.isFunctionDeclaration(declaration) || ts.isVariableDeclaration(declaration))) return;
  return declaration.name && ts.isIdentifier(declaration.name) ? declaration.name : undefined;
}

function referencedDeclarations(identifier: Identifier, checker: CheckerAdapter): readonly Node[] {
  const parent = identifier.parent;
  const symbol =
    ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
      ? checker.getShorthandAssignmentValueSymbol(parent)
      : checker.getSymbolAtLocation(identifier);
  return symbol?.declarations ?? [];
}

function collectRenderedComponents(outer: FunctionNode, checker: CheckerAdapter): Set<Node> {
  const rendered = new Set<Node>();
  if (!isComponent(outer, checker) || !returnsJsx(outer, checker)) return rendered;

  const localsByDeclaration = new Map<Node, { fn: FunctionNode; name: Identifier }>();
  const namedFunctions = new Set<FunctionNode>();
  const localNames = new Set<string>();
  walkAll(outer, (node: Node) => {
    if (node === outer || !isFunctionNode(node)) return;
    const declaration = declarationOf(node, checker);
    const name = declaredIdentifier(declaration);
    if (!declaration || !name) return;
    localsByDeclaration.set(declaration, { fn: node, name });
    namedFunctions.add(node);
    localNames.add(name.text);
  });

  // Start at the outer scope and visit named locals only when a reached node references their binding.
  // Anonymous callbacks remain part of their containing render or call expression.
  const pending = [outer];
  const queued = new Set<FunctionNode>(pending);
  function visit(node: Node): void {
    if (isFunctionNode(node) && namedFunctions.has(node)) return;
    if (ts.isIdentifier(node) && localNames.has(node.text)) {
      const parent = node.parent;
      const rendersTag =
        (ts.isJsxOpeningElement(parent) || ts.isJsxSelfClosingElement(parent)) && parent.tagName === node;
      for (const declaration of referencedDeclarations(node, checker)) {
        const binding = localsByDeclaration.get(declaration);
        if (binding?.name.text !== node.text || binding.name === node) continue;
        if (rendersTag) rendered.add(declaration);
        if (!queued.has(binding.fn)) {
          queued.add(binding.fn);
          pending.push(binding.fn);
        }
      }
    }
    ts.forEachChild(node, visit);
  }
  for (let scope = pending.pop(); scope; scope = pending.pop()) ts.forEachChild(scope, visit);
  return rendered;
}

// Each analyzer context belongs to one file. Reuse the binding and render walks for sibling components.
const renderedByContext = new WeakMap<PerformanceRuleContext, WeakMap<FunctionNode, Set<Node>>>();

function renderedComponents(outer: FunctionNode, context: PerformanceRuleContext): Set<Node> {
  let byOuter = renderedByContext.get(context);
  if (!byOuter) {
    byOuter = new WeakMap();
    renderedByContext.set(context, byOuter);
  }
  let rendered = byOuter.get(outer);
  if (!rendered) {
    rendered = collectRenderedComponents(outer, context.checker);
    byOuter.set(outer, rendered);
  }
  return rendered;
}

function checkComponentInComponent(fn: FunctionNode, context: PerformanceRuleContext) {
  const { checker } = context;
  const name = declaredName(fn, checker);
  const declaration = declarationOf(fn, checker);
  if (!name || !declaration || !COMPONENT_NAME.test(name)) return;
  const outer = enclosingFunction(fn);
  if (!outer || !renderedComponents(outer, context).has(declaration)) return;
  const owner = declarationOf(outer, checker);
  const reason = owner && ts.isVariableDeclaration(owner) ? staticEmailReason(owner, context) : undefined;
  context.report(
    declaration,
    'react-component-defined-in-component',
    reason
      ? `\`${name}\` is a nested component in a static email template. Move it to module scope if the template also renders interactively.`
      : `\`${name}\` is a component declared inside another component and rendered as \`<${name} />\`. It is a new component type on every render, so React unmounts and remounts its whole subtree each time, losing state and DOM. Move it to module scope and pass what it needs as props.`,
    reason,
  );
}

// --- Angular: *ngFor without trackBy
// ------------------------------------------------------------------------------

// Interpolated parts of a template literal cannot hide an `*ngFor` attribute, so they are dropped.
function stringValueOf(initializer: Expression): string | undefined {
  const target = unwrapExpression(initializer);
  if (ts.isStringLiteralLike(target)) return target.text;
  if (ts.isTemplateExpression(target)) {
    return [target.head.text, ...target.templateSpans.map((span) => span.literal.text)].join(' ');
  }
}

function hasTrackByBinding(expression: string): boolean {
  const unquoted = expression.replaceAll(QUOTED_TEXT, "''");
  if (TRACK_BY.test(unquoted)) return true;
  if (!unquoted.includes('trackBy')) return false;

  // Only an explicit top-level separator makes `trackBy (...)` a clause rather than a function call.
  const parenthesizedClause = /\s*trackBy\s+\(/y;
  let depth = 0;
  for (const token of unquoted.matchAll(/[()[\]{},;]/g)) {
    const [delimiter] = token;
    if ('([{'.includes(delimiter)) depth++;
    else if (')]}'.includes(delimiter)) depth--;
    else if (depth === 0) {
      parenthesizedClause.lastIndex = token.index + 1;
      if (parenthesizedClause.test(unquoted)) return true;
    }
  }
  return false;
}

// The `*ngFor` expressions that name no trackBy. A loop over a literal array never reorders, so it
// costs nothing.
function untrackedLoops(template: string): string[] {
  const loops: string[] = [];
  // Angular drops HTML comments, so a commented-out loop renders nothing.
  for (const match of template.replaceAll(HTML_COMMENT, '').matchAll(NG_FOR_ATTRIBUTE)) {
    const expression = match[1] ?? match[2];
    if (!hasTrackByBinding(expression) && !STATIC_ARRAY_SOURCE.test(expression)) loops.push(expression.trim());
  }
  return loops;
}

function metadataProperty(metadata: ObjectLiteralExpression, name: string): PropertyAssignment | undefined {
  const property = effectiveProperty(metadata, name);
  if (property && property !== 'unknown' && ts.isPropertyAssignment(property)) return property;
}

// The template file when it stays inside the repository or standalone project after resolving links; `../`
// segments or a link leading out are read like a missing file.
function containedTemplatePath(sourceFileName: string, url: string): string | undefined {
  const directory = path.dirname(path.resolve(sourceFileName));
  const root = findRepositoryRoot(directory, findProjectRoot(directory));
  const file = path.resolve(directory, url);
  try {
    if (!isPathInside(root, file)) return undefined;
    const target = realTarget(file);
    return isPathInside(realTarget(root), target) ? target : undefined;
  } catch {
    return undefined;
  }
}

// A `templateUrl` is relative to its component; an absolute or UNC path would make the scan read an
// arbitrary location, including a network share.
function externalTemplate(property: PropertyAssignment, sourceFileName: string) {
  const url = stringValueOf(property.initializer);
  if (!url || !HTML_FILE.test(url) || path.isAbsolute(url) || path.win32.isAbsolute(url)) return;
  const file = containedTemplatePath(sourceFileName, url);
  const text = file === undefined ? undefined : bundled.sys.readFile(file);
  return text === undefined ? undefined : { url, text };
}

function reportUntracked(
  property: PropertyAssignment,
  loops: string[],
  context: PerformanceRuleContext,
  templateText: string,
  templateUrl?: string,
) {
  const more = loops.length > 1 ? ` (and ${loops.length - 1} more in this template)` : '';
  const location = templateUrl ? ` in \`${templateUrl}\`` : '';
  const loop = loops[0].replaceAll(CONTROL_CHARACTERS, ' ');
  // An external template can be shared by classes that lack the proposed tracking method.
  const candidate = !templateUrl && loops.length === 1 ? angularTrackingCandidate(templateText, loops[0]) : undefined;
  context.report(
    property,
    'angular-ngfor-missing-trackby',
    `\`*ngFor="${loop}"\`${location}${more} has no \`trackBy\`, so when the list is replaced with new objects Angular destroys and recreates the DOM for every item instead of moving the ones that stayed. Add \`trackBy: trackById\` with a function returning a stable identifier, or migrate to \`@for (... ; track item.id)\`.`,
    undefined,
    candidate && { angularTracking: { expression: loops[0], ...candidate } },
  );
}

type ExternalTemplate = { url: string; text: string };

// The component's `templateUrl` file, read once per component so every template rule shares the text.
function componentExternalTemplate(metadata: ObjectLiteralExpression): ExternalTemplate | undefined {
  const external = metadataProperty(metadata, 'templateUrl');
  return external && externalTemplate(external, metadata.getSourceFile().fileName);
}

function checkNgForTrackBy(
  metadata: ObjectLiteralExpression,
  template: ExternalTemplate | undefined,
  context: PerformanceRuleContext,
) {
  const inline = metadataProperty(metadata, 'template');
  const inlineText = inline && stringValueOf(inline.initializer);
  if (inline && inlineText) {
    const loops = untrackedLoops(inlineText);
    if (loops.length) reportUntracked(inline, loops, context, inlineText);
  }
  const external = metadataProperty(metadata, 'templateUrl');
  if (!external || !template) return;
  const loops = untrackedLoops(template.text);
  if (loops.length) reportUntracked(external, loops, context, template.text, template.url);
}

export type { ExternalTemplate };
export {
  HTML_COMMENT,
  QUOTED_TEXT,
  checkComponentInComponent,
  checkNgForTrackBy,
  componentExternalTemplate,
  isFunctionNode,
  metadataProperty,
  stringValueOf,
};
