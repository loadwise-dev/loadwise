// Rule id -> build({ finding, node, sourceFile, text, load }) => { edits, note } | undefined; see
// lib/performance/site-fix.cjs.
import { calleeName } from '../../performance/analysis/call-syntax.js';
import { ts, ancestor, calleeCall, addProperty, addOptionsArgument } from '../../performance/site-fixes/helpers.js';
import { removeListItem } from './list-edits.js';
import type { CallExpression, Node, ObjectLiteralExpression } from 'typescript';
import type { FixResult, SiteFixBuilder, SiteFixInput } from '../../shared/types.js';

const expiryPlaceholder = "expiresIn: '15m'";
const expiryNote =
  'The 15 minute lifetime is a placeholder: set it from how long this token may stay valid, and check that clients refresh or re-authenticate when it ends. Tokens already issued keep their old lifetime. Only an object-literal payload is edited: jsonwebtoken rejects `expiresIn` for a string payload.';
const noneNote =
  'Unsigned tokens are no longer accepted by this algorithm list. Check that nothing still issues or sends tokens with the none algorithm.';
const jsonwebtokenOptionsIndex = 2;
const nestOptionsIndex = 1;

function isPlainLiteral(literal: ObjectLiteralExpression) {
  return literal.properties.every(
    (property) => !ts.isSpreadAssignment(property) && !(property.name && ts.isComputedPropertyName(property.name)),
  );
}

// Which library signs here decides which argument holds the options; a file using both is left
// alone.
function optionsIndexFor(call: CallExpression) {
  const libraries = new Set<string>();
  function visit(node: Node): void {
    if (ts.isImportDeclaration(node) && !node.importClause?.isTypeOnly && ts.isStringLiteral(node.moduleSpecifier))
      libraries.add(node.moduleSpecifier.text);
    if (
      ts.isCallExpression(node) &&
      ts.isIdentifier(node.expression) &&
      node.expression.text === 'require' &&
      node.arguments.length === 1 &&
      ts.isStringLiteral(node.arguments[0])
    )
      libraries.add(node.arguments[0].text);
    ts.forEachChild(node, visit);
  }
  visit(call.getSourceFile());
  const usesJsonwebtoken = libraries.has('jsonwebtoken');
  const usesNest = libraries.has('@nestjs/jwt');
  if (usesJsonwebtoken === usesNest) return;
  const name = calleeName(call);
  if (usesJsonwebtoken) return name === 'sign' ? jsonwebtokenOptionsIndex : undefined;
  return name === 'sign' || name === 'signAsync' ? nestOptionsIndex : undefined;
}

function expiryFix({ node, text }: SiteFixInput): FixResult | undefined {
  if (text === undefined) return;
  const call = node && calleeCall(node);
  const optionsIndex = call && optionsIndexFor(call);
  if (!call || optionsIndex === undefined || call.arguments.length < optionsIndex) return;
  const payload = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isObjectLiteralExpression(payload) || !isPlainLiteral(payload)) return;
  const result = { requiresReview: true, note: expiryNote };
  if (call.arguments.length === optionsIndex)
    return { ...result, edits: [addOptionsArgument(call, expiryPlaceholder, text)] };
  const options = ts.skipOuterExpressions(call.arguments[optionsIndex]);
  const hasCallback =
    optionsIndex === jsonwebtokenOptionsIndex &&
    call.arguments.length === optionsIndex + 2 &&
    ts.isObjectLiteralExpression(options) &&
    !ts.isSpreadElement(call.arguments[optionsIndex + 1]);
  if (call.arguments.length > optionsIndex + 1 && !hasCallback) return;
  if (ts.isObjectLiteralExpression(options) && isPlainLiteral(options))
    return { ...result, edits: [addProperty(options, expiryPlaceholder, text)] };
  if (optionsIndex === jsonwebtokenOptionsIndex && (ts.isArrowFunction(options) || ts.isFunctionExpression(options))) {
    const at = call.arguments[optionsIndex].getStart();
    return { ...result, edits: [{ start: at, end: at, text: `{ ${expiryPlaceholder} }, ` }] };
  }
}

// Only the `algorithms: [..., 'none']` form is mechanical: a signing call needs a real algorithm
// that matches its key.
function noneFix({ node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const literal = ancestor(node, ts.isStringLiteralLike);
  const list = literal?.parent;
  if (!literal || !list || !ts.isArrayLiteralExpression(list)) return;
  const property = list.parent;
  if (
    !ts.isPropertyAssignment(property) ||
    !(ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) ||
    property.name.text !== 'algorithms'
  )
    return;
  const kept = list.elements.filter(
    (element) => !ts.isStringLiteralLike(element) || element.text.toLowerCase() !== 'none',
  );
  if (!kept.length) return;
  if (kept.length < list.elements.length - 1) {
    if (list.elements.some((element) => !ts.isStringLiteralLike(element)) || /\/[*/]/.test(list.getText())) return;
    return {
      edits: [
        {
          start: list.getStart(),
          end: list.end,
          text: '[' + kept.map((element) => element.getText()).join(', ') + ']',
        },
      ],
      note: noneNote,
    };
  }
  const edit = removeListItem(list.elements, literal);
  return edit && { edits: [edit], note: noneNote };
}

const builders: Record<string, SiteFixBuilder> = {
  'jwt-none-algorithm': noneFix,
  'jwt-sign-without-expiry': expiryFix,
};

export default builders;
