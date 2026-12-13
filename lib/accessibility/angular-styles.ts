import path from 'node:path';
import * as bundled from 'typescript';
import type { Expression, ObjectLiteralExpression } from 'typescript';

const styleProperties = new Set(['styles', 'styleUrl', 'styleUrls']);

function hasContent(value: Expression, syntax: typeof bundled): boolean {
  const expression = syntax.skipOuterExpressions(value);
  if (syntax.isStringLiteralLike(expression)) return expression.text.trim().length > 0;
  if (syntax.isArrayLiteralExpression(expression)) return expression.elements.some((item) => hasContent(item, syntax));
  return expression.kind !== syntax.SyntaxKind.NullKeyword;
}

function hasComponentStyles(options: ObjectLiteralExpression, syntax: typeof bundled): boolean {
  return options.properties.some((property) => {
    if (syntax.isSpreadAssignment(property)) {
      const spread = syntax.skipOuterExpressions(property.expression);
      return !syntax.isObjectLiteralExpression(spread) || hasComponentStyles(spread, syntax);
    }
    const { name } = property;
    if (!name || !(syntax.isIdentifier(name) || syntax.isStringLiteral(name)) || !styleProperties.has(name.text))
      return false;
    return !syntax.isPropertyAssignment(property) || hasContent(property.initializer, syntax);
  });
}

// Read the style metadata from the same component as templateUrl, even for a multi-component file.
function collectTemplateUrls(file: string, text: string, styles: Map<string, boolean>): void {
  if (!text.includes('templateUrl')) return;
  const source = bundled.createSourceFile(file, text, bundled.ScriptTarget.Latest);
  function visit(node: bundled.Node): void {
    if (bundled.isObjectLiteralExpression(node)) {
      for (const property of node.properties) {
        if (!bundled.isPropertyAssignment(property) || !bundled.isStringLiteralLike(property.initializer)) continue;
        const { name } = property;
        if (!(bundled.isIdentifier(name) || bundled.isStringLiteral(name)) || name.text !== 'templateUrl') continue;
        const template = path.win32.normalize(property.initializer.text);
        if (path.win32.dirname(template) !== '.') continue;
        styles.set(template, styles.get(template) === true || hasComponentStyles(node, bundled));
      }
    }
    bundled.forEachChild(node, visit);
  }
  visit(source);
}

export { collectTemplateUrls, hasComponentStyles };
