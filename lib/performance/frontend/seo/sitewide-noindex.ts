// next-sitewide-noindex: the App Router root layout or the Pages Router `_app`/`_document` marks
// every route noindex with no condition around it, so a production deploy drops out of search.
import { ts } from '../../../shared/analysis/compiler.js';
import { staticPropertyName, unwrapExpression } from '../../../shared/analysis/ast-semantics.js';
import type { PerformanceRuleContext } from '../../../shared/types.js';
import type { Expression, JsxAttributes, Node, SourceFile } from 'typescript';
import { isSiteWideShell } from './next-routes.js';

const RULE_ID = 'next-sitewide-noindex';
const NOINDEX_DIRECTIVES = new Set(['noindex', 'none']);
const ROBOTS_META_NAMES = new Set(['robots', 'googlebot']);
const CONTEXTUAL_REASON =
  'Intentional for private, internal or staging-only apps; confirm this layout ships to the public production site.';
const MESSAGE =
  'This site-wide layout marks every route noindex with no environment condition, so search engines drop the whole production site. Set it only outside production (for example when `process.env.VERCEL_ENV !== "production"`), or only on the routes that must stay out of search.';

// Robots directives are comma-separated; `max-image-preview:none` must not read as `none`.
function hasNoindexDirective(content: string): boolean {
  return content.split(',').some((directive) => NOINDEX_DIRECTIVES.has(directive.trim().toLowerCase()));
}

function literalText(expression: Expression | undefined): string | undefined {
  const value = unwrapExpression(expression);
  if (value && ts.isStringLiteralLike(value)) return value.text;
}

function propertyValue(object: Expression, name: string): Expression | undefined {
  if (!ts.isObjectLiteralExpression(object)) return;
  for (const property of object.properties) {
    if (ts.isPropertyAssignment(property) && staticPropertyName(property.name) === name)
      return unwrapExpression(property.initializer);
  }
}

// `robots: 'noindex'` or `robots: { index: false }`, both written as literals.
function robotsNoindex(robots: Expression | undefined): boolean {
  if (!robots) return false;
  const text = literalText(robots);
  if (text !== undefined) return hasNoindexDirective(text);
  return propertyValue(robots, 'index')?.kind === ts.SyntaxKind.FalseKeyword;
}

function metadataRobots(sourceFile: SourceFile): Expression | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    if (!ts.getModifiers(statement)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (!ts.isIdentifier(declaration.name) || declaration.name.text !== 'metadata' || !declaration.initializer)
        continue;
      const robots = propertyValue(unwrapExpression(declaration.initializer), 'robots');
      if (robotsNoindex(robots)) return robots;
    }
  }
}

function attributeText(attributes: JsxAttributes, name: string): string | undefined {
  for (const attribute of attributes.properties) {
    if (!ts.isJsxAttribute(attribute) || !ts.isIdentifier(attribute.name) || attribute.name.text !== name) continue;
    const value = attribute.initializer;
    if (value && ts.isStringLiteral(value)) return value.text;
    if (value && ts.isJsxExpression(value)) return literalText(value.expression);
  }
}

// A branch, short-circuit or conditional render means the tag can be environment-gated.
function isConditional(node: Node): boolean {
  for (let current = node.parent; current && !ts.isSourceFile(current); current = current.parent) {
    if (ts.isConditionalExpression(current) || ts.isIfStatement(current) || ts.isSwitchStatement(current)) return true;
    if (
      ts.isBinaryExpression(current) &&
      [ts.SyntaxKind.AmpersandAmpersandToken, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.QuestionQuestionToken].includes(
        current.operatorToken.kind,
      )
    )
      return true;
  }
  return false;
}

function robotsMetaTags(sourceFile: SourceFile): Node[] {
  const tags: Node[] = [];
  (function walk(node: Node): void {
    if (ts.isJsxSelfClosingElement(node) || ts.isJsxOpeningElement(node)) {
      const tag = node.tagName;
      const name = attributeText(node.attributes, 'name')?.toLowerCase();
      const content = attributeText(node.attributes, 'content');
      if (
        ts.isIdentifier(tag) &&
        tag.text === 'meta' &&
        name &&
        ROBOTS_META_NAMES.has(name) &&
        content &&
        hasNoindexDirective(content) &&
        !isConditional(node)
      )
        tags.push(node);
    }
    ts.forEachChild(node, walk);
  })(sourceFile);
  return tags;
}

function checkSitewideNoindex(sourceFile: SourceFile, { report }: PerformanceRuleContext): void {
  if (!isSiteWideShell(sourceFile)) return;
  const robots = metadataRobots(sourceFile);
  if (robots) report(robots, RULE_ID, MESSAGE, CONTEXTUAL_REASON);
  for (const tag of robotsMetaTags(sourceFile)) report(tag, RULE_ID, MESSAGE, CONTEXTUAL_REASON);
}

export { checkSitewideNoindex, hasNoindexDirective, isConditional, literalText, propertyValue, robotsNoindex };
