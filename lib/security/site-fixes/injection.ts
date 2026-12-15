// Rule id -> build({ finding, node, sourceFile, text, load }) => { edits, note } | undefined; see
// lib/performance/site-fix.js.
import { ts, textOf, replaceNode, requireReview } from '../../performance/site-fixes/helpers.js';
import type {
  CallExpression,
  Node,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  SourceFile,
  TemplateExpression,
} from 'typescript';
import type { FixResult, SiteFixBuilder, SiteFixInput } from '../../shared/types.js';

const equalityNote =
  '`$eq` matches the value literally, so an object sent by a caller no longer acts as query operators. A scalar value matches exactly as before.';

function filterProperty(
  node: Node,
  sourceFile: SourceFile,
): PropertyAssignment | ShorthandPropertyAssignment | undefined {
  for (let current: Node = node; current?.parent; current = current.parent) {
    const parent = current.parent;
    if (ts.isPropertyAssignment(parent) && parent.initializer === current) return parent;
    if (ts.isShorthandPropertyAssignment(parent) && parent.name === current) return parent;
    if (parent.getStart(sourceFile) !== current.getStart(sourceFile)) return;
  }
}

function wrapInEquality({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  const property = node && sourceFile && filterProperty(node, sourceFile);
  if (!property || !ts.isObjectLiteralExpression(property.parent)) return;
  if (textOf(property.name).replaceAll(/['"]/g, '').startsWith('$')) return;
  if (ts.isShorthandPropertyAssignment(property)) {
    const name = textOf(property.name);
    return { edits: [replaceNode(property, `${name}: { $eq: ${name} }`)], note: equalityNote };
  }
  return { edits: [replaceNode(property.initializer, `{ $eq: ${textOf(property.initializer)} }`)], note: equalityNote };
}

function regexFromInputFix({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  // The scanner reports the pattern, which may itself contain a call or sit inside another constructor.
  let patternArg = node;
  while (patternArg.parent && patternArg.parent.getStart(sourceFile) === node.getStart(sourceFile)) {
    patternArg = patternArg.parent;
  }
  const owner = patternArg.parent;
  if (!(ts.isNewExpression(owner) || ts.isCallExpression(owner)) || owner.arguments?.[0] !== patternArg) return;
  const callee = ts.skipOuterExpressions(owner.expression);
  const method = ts.isPropertyAccessExpression(callee)
    ? callee.name.text
    : ts.isElementAccessExpression(callee) && ts.isStringLiteralLike(callee.argumentExpression)
      ? callee.argumentExpression.text
      : undefined;
  const supported =
    (ts.isIdentifier(callee) && callee.text === 'RegExp') ||
    (ts.isCallExpression(owner) && method !== undefined && ['match', 'matchAll', 'search'].includes(method));
  if (!supported || ts.isSpreadElement(patternArg)) return;
  if (ts.isStringLiteralLike(patternArg) || ts.isRegularExpressionLiteral(patternArg)) return;
  const exprText = patternArg.getText(sourceFile);
  return {
    edits: [replaceNode(patternArg, `String(${exprText}).replace(/[.*+?^\${}()|[\\]\\\\]/g, '\\\\$&')`)],
    note: 'Escapes RegExp metacharacters, so the input now matches as literal text instead of as a pattern.',
  };
}

// Only a complete single-quoted value can be unquoted when inserting a placeholder.
// Track where the literal opened so an escaped quote cannot be mistaken for its start.
function openSqlQuote(text: string): number {
  let open = -1;
  for (let index = 0; index < text.length; index++) {
    const char = text[index];
    if (open < 0) {
      // Decline SQL comments. A placeholder inside one would consume no parameter.
      if (text.startsWith('--', index) || text.startsWith('/*', index) || char === '#') return index;
      if (char === "'" || char === '"' || char === '`') open = index;
    } else if (char === '\\' || (char === text[open] && text[index + 1] === char)) index++;
    else if (char === text[open]) open = -1;
  }
  return open;
}

// The scanner reports the SQL text argument, and the fix engine passes the innermost node at its
// start, so the call is the parent of the outermost node starting there.
function textArgumentCall(node: Node, sourceFile: SourceFile): CallExpression | undefined {
  const start = node.getStart(sourceFile);
  let argument = node;
  while (argument.parent && !ts.isCallExpression(argument.parent) && argument.parent.getStart(sourceFile) === start)
    argument = argument.parent;
  const call = argument.parent;
  return call && ts.isCallExpression(call) && call.arguments[0] === argument ? call : undefined;
}

function parameterizeTemplate(
  template: TemplateExpression,
  sourceFile: SourceFile,
  placeholderFor: (index: number) => string,
): { sql: string; params: string[] } | undefined {
  // MySQL also substitutes question marks inside quoted text and comments.
  if (template.head.text.includes('?') || template.templateSpans.some((span) => span.literal.text.includes('?')))
    return;
  let sql = template.head.text;
  const params: string[] = [];
  for (let index = 0; index < template.templateSpans.length; index++) {
    const span = template.templateSpans[index];
    let nextLiteral = span.literal.text;
    if (/["`]$/.test(sql) || /^["`]/.test(nextLiteral)) return;
    const open = openSqlQuote(sql);
    if (open >= 0) {
      if (open !== sql.length - 1 || nextLiteral.startsWith("''")) return;
      if (!sql.endsWith("'") || !nextLiteral.startsWith("'")) return;
      sql = sql.slice(0, -1);
      nextLiteral = nextLiteral.slice(1);
    } else if (nextLiteral.startsWith("'")) {
      return;
    }
    sql += placeholderFor(index + 1) + nextLiteral;
    const expression = span.expression;
    const text = expression.getText(sourceFile);
    const comma = ts.isBinaryExpression(expression) && expression.operatorToken.kind === ts.SyntaxKind.CommaToken;
    params.push(comma ? `(${text})` : text);
  }
  if (!params.length || openSqlQuote(sql) >= 0) return;
  return { sql: JSON.stringify(sql), params };
}

function sqlParameterizeFix(
  { node, sourceFile }: SiteFixInput,
  placeholderFor: (index: number) => string,
  note: string,
): FixResult | undefined {
  if (!node || !sourceFile) return;
  const call = textArgumentCall(node, sourceFile);
  if (!call || call.arguments.length !== 1) return;
  const arg = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isTemplateExpression(arg)) return;
  const parameterized = parameterizeTemplate(arg, sourceFile, placeholderFor);
  if (!parameterized) return;
  return {
    edits: [replaceNode(call.arguments[0], `${parameterized.sql}, [${parameterized.params.join(', ')}]`)],
    note,
  };
}

// Prisma binds each interpolation of the tagged template as a parameter, which inside quotes would
// become literal placeholder text.
function hasQuotedInterpolation(template: TemplateExpression) {
  let before = template.head.text;
  return template.templateSpans.some((span) => {
    const quoted = openSqlQuote(before) >= 0 || /['"`]$/.test(before) || /^['"`]/.test(span.literal.text);
    before = span.literal.text;
    return quoted;
  });
}

function prismaRawSafeFix({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  const call = textArgumentCall(node, sourceFile);
  if (!call || call.arguments.length !== 1) return;
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || ts.isOptionalChain(call) || ts.isOptionalChain(callee)) return;
  const method = callee.name.text;
  if (method !== '$queryRawUnsafe' && method !== '$executeRawUnsafe') return;
  const arg = ts.skipOuterExpressions(call.arguments[0]);
  if (!ts.isTemplateExpression(arg) || hasQuotedInterpolation(arg)) return;
  const safeMethod = method === '$queryRawUnsafe' ? '$queryRaw' : '$executeRaw';
  const typeArguments = call.typeArguments
    ? `<${sourceFile.text.slice(call.typeArguments.pos, call.typeArguments.end)}>`
    : '';
  return {
    edits: [
      replaceNode(
        call,
        `${callee.expression.getText(sourceFile)}.${safeMethod}${typeArguments}${arg.getText(sourceFile)}`,
      ),
    ],
    note: 'Replaces `$queryRawUnsafe` / `$executeRawUnsafe` with a tagged template literal so Prisma parameterizes interpolated values.',
  };
}

const builders: Record<string, SiteFixBuilder> = {
  'nosql-operator-injection': requireReview(
    'A caller that sends query operators in this field now matches nothing, so intended operator use breaks.',
    wrapInEquality,
  ),
  'regex-from-input': requireReview(
    'A caller that sends a pattern on purpose, such as a wildcard or alternation search, now gets a literal match.',
    regexFromInputFix,
  ),
  'mysql-dynamic-query-text': requireReview(
    'Verify interpolated expressions are column values rather than SQL identifiers or keywords.',
    (input) => sqlParameterizeFix(input, () => '?', 'Parameterizes template interpolations with `?` placeholders.'),
  ),
  'prisma-raw-unsafe-dynamic': requireReview(
    'Verify interpolated expressions are SQL values rather than table or column identifiers.',
    prismaRawSafeFix,
  ),
};

export default builders;
