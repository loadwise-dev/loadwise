// Finds the inline `template:` strings of Angular @Component decorators in a source file.
import type { Node, SourceFile, StringLiteralLike } from 'typescript';
import { ts } from '../shared/analysis/compiler.js';
import { walkNodes } from '../reliability/walk.js';
import type { MarkupDocument } from './markup.js';
import { angularLiteralDocument } from './angular-literal.js';

import { ANGULAR_MODULES, importedName } from '../performance/frontend/frontend-helpers.js';
import type { CheckerAdapter } from '../shared/types.js';

function componentOptions(node: Node, checker: CheckerAdapter): Node | undefined {
  if (!ts.isDecorator(node) || !ts.isCallExpression(node.expression)) return undefined;
  const call = node.expression;
  if (importedName(call.expression, checker, ANGULAR_MODULES) !== 'Component') return undefined;
  return call.arguments[0];
}

function templateLiteral(options: Node): StringLiteralLike | undefined {
  if (!ts.isObjectLiteralExpression(options)) return undefined;
  for (const property of options.properties) {
    if (!ts.isPropertyAssignment(property)) continue;
    const isTemplate = ts.isIdentifier(property.name) && property.name.text === 'template';
    if (!isTemplate) continue;
    // A template with `${}` substitutions is not static markup.
    const { initializer } = property;
    return ts.isStringLiteral(initializer) || ts.isNoSubstitutionTemplateLiteral(initializer) ? initializer : undefined;
  }
  return undefined;
}

function inlineAngularTemplates(sourceFile: SourceFile, file: string, checker: CheckerAdapter): MarkupDocument[] {
  const documents: MarkupDocument[] = [];
  walkNodes(sourceFile, (node) => {
    const options = componentOptions(node, checker);
    const literal = options && templateLiteral(options);
    if (!literal) return;
    const document = angularLiteralDocument(file, sourceFile, literal);
    if (!document || !options || !ts.isObjectLiteralExpression(options)) return;
    document.componentStyles = options.properties.some(
      ({ name }) =>
        name &&
        (ts.isIdentifier(name) || ts.isStringLiteral(name)) &&
        ['styles', 'styleUrl', 'styleUrls'].includes(name.text),
    );
    documents.push(document);
  });
  return documents;
}

export { inlineAngularTemplates };
