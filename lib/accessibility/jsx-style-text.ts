import { ts } from '../shared/analysis/compiler.js';
import type { Expression } from 'typescript';

// React ignores a style value with a priority or a second declaration in it, so such an object stays unread.
const unreadableStyleValue = /[!;]/;

// `backgroundColor` is written `background-color` in CSS; a custom property (`--gap`) keeps its spelling.
function cssPropertyName(key: string): string {
  return key.startsWith('--') ? key : key.replaceAll(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`);
}

/**
 * The CSS text of a JSX `style={{ display: 'none' }}` object whose keys and values are all literal, so rules read it
 * like an HTML style attribute. Undefined for a computed key or value, a spread, a shorthand or a method.
 */
function staticStyleText(
  expression: Expression,
  literalText: (value: Expression) => string | undefined,
): string | undefined {
  if (!ts.isObjectLiteralExpression(expression)) return undefined;
  const declarations: string[] = [];
  for (const property of expression.properties) {
    if (!ts.isPropertyAssignment(property)) return undefined;
    const key = ts.isIdentifier(property.name) || ts.isStringLiteral(property.name) ? property.name.text : undefined;
    const value = literalText(property.initializer);
    if (key === undefined || value === undefined || unreadableStyleValue.test(value)) return undefined;
    if (key === 'display' && value.includes('(')) return undefined;
    declarations.push(`${cssPropertyName(key)}: ${value}`);
  }
  return declarations.join('; ');
}

export { staticStyleText };
