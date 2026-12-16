import type { Expression, JsxAttribute } from 'typescript';
import { ts } from '../shared/analysis/compiler.js';
import type { MarkupAttributeValue } from './markup.js';
import { decodeCharacterReferences } from './template-binding-scope.js';
import { staticStyleText } from './jsx-style-text.js';

function unwrapExpression(expression: Expression): Expression {
  return ts.isParenthesizedExpression(expression) ? unwrapExpression(expression.expression) : expression;
}

function staticExpressionText(expression: Expression): string | undefined {
  const inner = unwrapExpression(expression);
  if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner) || ts.isNumericLiteral(inner)) {
    return inner.text;
  }
  if (ts.isPrefixUnaryExpression(inner) && ts.isNumericLiteral(inner.operand)) {
    if (inner.operator === ts.SyntaxKind.MinusToken) return `-${inner.operand.text}`;
    if (inner.operator === ts.SyntaxKind.PlusToken) return inner.operand.text;
  }
  return undefined;
}

function attributeValue(attribute: JsxAttribute, name: string): MarkupAttributeValue {
  const initializer = attribute.initializer;
  // A valueless JSX attribute is `true`; React writes an ARIA one out as "true". Native booleans keep the empty
  // string, which the rules already read as present.
  if (!initializer) return { kind: 'static', text: name.startsWith('aria-') ? 'true' : '' };
  if (ts.isStringLiteral(initializer)) {
    const text =
      name === 'tabindex' && initializer.text.includes('&')
        ? decodeCharacterReferences(initializer.text)
        : initializer.text;
    return { kind: 'static', text };
  }
  if (!ts.isJsxExpression(initializer) || !initializer.expression) return { kind: 'dynamic' };
  const value = unwrapExpression(initializer.expression);
  const styleText = name === 'style' && staticStyleText(value, staticExpressionText);
  if (typeof styleText === 'string') return { kind: 'static', text: styleText };
  // Native boolean false is omitted by the caller; ARIA booleans are serialized as explicit tokens.
  if (value.kind === ts.SyntaxKind.TrueKeyword) return { kind: 'static', text: 'true' };
  if (name.startsWith('aria-') && value.kind === ts.SyntaxKind.FalseKeyword) return { kind: 'static', text: 'false' };
  const text = staticExpressionText(value);
  if (text === undefined && name === 'value') {
    if (ts.isIdentifier(value)) return { kind: 'dynamic', valueField: value.text };
    if (ts.isPropertyAccessExpression(value)) return { kind: 'dynamic', valueField: value.name.text };
  }
  return text === undefined ? { kind: 'dynamic' } : { kind: 'static', text };
}

export { attributeValue, staticExpressionText, unwrapExpression };
