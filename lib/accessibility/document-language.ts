// Note a missing <html lang> when an early classic inline script sets the document language.
import { ts } from '../shared/analysis/compiler.js';
import type { Finding } from '../shared/types.js';
import { wellFormedLanguageTag } from './language-tags.js';
import { attributeNamed, serverTemplateMarker } from './markup.js';
import type { MarkupDocument, MarkupElement } from './markup.js';
import { offsetOf } from './site-fixes/source-position.js';
import { htmlCommentEnd, openingTagEnd } from './template-source.js';
import type {
  ArrowFunction,
  Expression,
  ExpressionStatement,
  FunctionExpression,
  IfStatement,
  Node,
  ParameterDeclaration,
  SourceFile,
  Statement,
  VariableStatement,
} from 'typescript';

const plainHtmlFile = /\.html?$/i;
const documentLanguageReason =
  'An inline script sets the document language. Verify that it runs before content appears and provides the page language.';
const javascriptTypes: ReadonlySet<string> = new Set([
  '',
  'application/ecmascript',
  'application/javascript',
  'application/x-ecmascript',
  'application/x-javascript',
  'text/ecmascript',
  'text/javascript',
  'text/javascript1.0',
  'text/javascript1.1',
  'text/javascript1.2',
  'text/javascript1.3',
  'text/javascript1.4',
  'text/javascript1.5',
  'text/jscript',
  'text/livescript',
  'text/x-ecmascript',
  'text/x-javascript',
]);
const nonVisibleBodyTags: ReadonlySet<string> = new Set([
  'base',
  'link',
  'meta',
  'noscript',
  'script',
  'style',
  'template',
]);
const rawTextTags: ReadonlySet<string> = new Set(['script', 'style', 'textarea', 'title']);
const maxInlineScriptLength = 100_000;

function skipParentheses(expression: Expression): Expression {
  let current = expression;
  while (ts.isParenthesizedExpression(current)) current = current.expression;
  return current;
}

function identifierNamed(expression: Expression, name: string): boolean {
  const value = skipParentheses(expression);
  return ts.isIdentifier(value) && value.text === name;
}

function languageLiteral(expression: Expression): boolean {
  const value = skipParentheses(expression);
  if (!ts.isStringLiteral(value) && !ts.isNoSubstitutionTemplateLiteral(value)) return false;
  const language = value.text.trim();
  return language.length > 0 && wellFormedLanguageTag(language);
}

function provenLanguage(expression: Expression, known: ReadonlyMap<string, boolean>): boolean {
  if (languageLiteral(expression)) return true;
  const value = skipParentheses(expression);
  if (
    ts.isBinaryExpression(value) &&
    (value.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
      value.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken)
  )
    return provenLanguage(value.right, known);
  return ts.isIdentifier(value) && known.get(value.text) === true;
}

function isDocumentElement(expression: Expression): boolean {
  const elementAccess = skipParentheses(expression);
  if (
    !ts.isPropertyAccessExpression(elementAccess) ||
    elementAccess.questionDotToken ||
    elementAccess.name.text !== 'documentElement'
  )
    return false;
  const owner = skipParentheses(elementAccess.expression);
  return ts.isIdentifier(owner) && owner.text === 'document';
}

function isDocumentLanguageTarget(expression: Expression): boolean {
  const langAccess = skipParentheses(expression);
  return (
    ts.isPropertyAccessExpression(langAccess) &&
    !langAccess.questionDotToken &&
    langAccess.name.text === 'lang' &&
    isDocumentElement(langAccess.expression)
  );
}

function isDocumentSetAttributeLang(expression: Expression, known: ReadonlyMap<string, boolean>): boolean {
  const call = skipParentheses(expression);
  if (!ts.isCallExpression(call) || call.questionDotToken || call.arguments.length < 2) return false;
  const callee = skipParentheses(call.expression);
  if (
    !ts.isPropertyAccessExpression(callee) ||
    callee.questionDotToken ||
    callee.name.text !== 'setAttribute' ||
    !isDocumentElement(callee.expression)
  )
    return false;
  const attrName = skipParentheses(call.arguments[0]);
  if (!ts.isStringLiteral(attrName) && !ts.isNoSubstitutionTemplateLiteral(attrName)) return false;
  return attrName.text.toLowerCase() === 'lang' && provenLanguage(call.arguments[1], known);
}

function bindingDeclares(name: Node, declared: string): boolean {
  if (ts.isIdentifier(name)) return name.text === declared;
  if (ts.isObjectBindingPattern(name) || ts.isArrayBindingPattern(name))
    return name.elements.some((element) => !ts.isOmittedExpression(element) && bindingDeclares(element.name, declared));
  return false;
}

function scriptBindsDocument(file: SourceFile): boolean {
  let bound = false;
  const visit = (node: Node): void => {
    if (bound) return;
    if (
      ((ts.isVariableDeclaration(node) || ts.isParameter(node) || ts.isBindingElement(node)) &&
        bindingDeclares(node.name, 'document')) ||
      ((ts.isFunctionDeclaration(node) ||
        ts.isFunctionExpression(node) ||
        ts.isClassDeclaration(node) ||
        ts.isClassExpression(node)) &&
        node.name?.text === 'document') ||
      (ts.isIdentifier(node) &&
        node.text === 'document' &&
        ts.isBinaryExpression(node.parent) &&
        node.parent.left === node &&
        node.parent.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
        node.parent.operatorToken.kind <= ts.SyntaxKind.LastAssignment)
    ) {
      bound = true;
      return;
    }
    ts.forEachChild(node, visit);
  };
  visit(file);
  return bound;
}

function invokedFunction(statement: Statement): FunctionExpression | ArrowFunction | undefined {
  if (!ts.isExpressionStatement(statement)) return;
  const call = skipParentheses(statement.expression);
  if (!ts.isCallExpression(call) || call.questionDotToken) return;
  const callee = skipParentheses(call.expression);
  if (!ts.isFunctionExpression(callee) && !ts.isArrowFunction(callee)) return;
  if (
    callee.asteriskToken ||
    callee.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword) ||
    !callee.body ||
    !ts.isBlock(callee.body)
  )
    return;
  return callee;
}

function parametersBindDocument(parameters: readonly ParameterDeclaration[]): boolean {
  return parameters.some((parameter) => bindingDeclares(parameter.name, 'document'));
}

// `location` or `window.location`.
function isLocationObject(expression: Expression): boolean {
  const value = skipParentheses(expression);
  if (identifierNamed(value, 'location')) return true;
  return (
    ts.isPropertyAccessExpression(value) &&
    value.name.text === 'location' &&
    identifierNamed(value.expression, 'window')
  );
}

// `location = …`, `location.href = …`, `window.location.href = …` or `window.location = …`.
function isLocationAssignmentTarget(target: Expression): boolean {
  const left = skipParentheses(target);
  if (identifierNamed(left, 'location')) return true;
  if (!ts.isPropertyAccessExpression(left)) return false;
  if (left.name.text === 'href') return isLocationObject(left.expression);
  return left.name.text === 'location' && identifierNamed(left.expression, 'window');
}

function isLocationRedirect(statement: Statement): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const expr = skipParentheses(statement.expression);
  if (ts.isBinaryExpression(expr) && expr.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return isLocationAssignmentTarget(expr.left);
  if (!ts.isCallExpression(expr)) return false;
  const callee = skipParentheses(expr.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    (callee.name.text === 'replace' || callee.name.text === 'assign') &&
    isLocationObject(callee.expression)
  );
}

function isRedirectAndReturnBranch(statement: Statement): boolean {
  const stmts = ts.isBlock(statement) ? statement.statements : [statement];
  if (stmts.length === 0) return false;
  const last = stmts[stmts.length - 1];
  if (!ts.isReturnStatement(last)) return false;
  return stmts.slice(0, -1).some(isLocationRedirect);
}

function statementMayExit(statement: Statement): boolean {
  let exits = false;
  const visit = (node: Node): void => {
    if (exits) return;
    if (ts.isFunctionLike(node) || ts.isClassLike(node)) return;
    if (ts.isReturnStatement(node) || ts.isThrowStatement(node)) {
      exits = true;
      return;
    }
    ts.forEachChild(node, visit);
  };
  visit(statement);
  return exits;
}

function singleStatement(statement: Statement): Statement | undefined {
  if (!ts.isBlock(statement)) return statement;
  const nonEmpty = statement.statements.filter((s) => !ts.isEmptyStatement(s));
  return nonEmpty.length === 1 ? nonEmpty[0] : undefined;
}

function handleIfFallback(statement: IfStatement, known: Map<string, boolean>): boolean {
  if (statement.elseStatement) return !statementMayExit(statement);
  if (isRedirectAndReturnBranch(statement.thenStatement)) return true;
  if (statementMayExit(statement.thenStatement)) return false;
  // Recognize `if (!x) x = <proven>` or `if (x === 'auto') x = <proven>`.
  const cond = skipParentheses(statement.expression);
  const body = singleStatement(statement.thenStatement);
  if (
    body &&
    ts.isExpressionStatement(body) &&
    ts.isBinaryExpression(body.expression) &&
    body.expression.operatorToken.kind === ts.SyntaxKind.EqualsToken
  ) {
    const left = skipParentheses(body.expression.left);
    if (ts.isIdentifier(left) && left.text !== 'document') {
      const isFalsyGuard =
        ts.isPrefixUnaryExpression(cond) &&
        cond.operator === ts.SyntaxKind.ExclamationToken &&
        identifierNamed(cond.operand, left.text);
      if (isFalsyGuard && provenLanguage(body.expression.right, known)) {
        known.set(left.text, true);
      } else if (!provenLanguage(body.expression.right, known)) {
        known.set(left.text, false);
      }
    }
  }
  return true;
}

// The outcome of one statement: true when it sets a proven language, false when the scan must stop
// without one, and undefined when the next statement decides.
type LanguageStep = boolean | undefined;

// False when a declaration shadows `document`.
function declareVariables(statement: VariableStatement, known: Map<string, boolean>): boolean {
  for (const declaration of statement.declarationList.declarations) {
    if (!ts.isIdentifier(declaration.name)) continue;
    if (declaration.name.text === 'document') return false;
    known.set(declaration.name.text, declaration.initializer ? provenLanguage(declaration.initializer, known) : false);
  }
  return true;
}

function expressionStep(statement: ExpressionStatement, known: Map<string, boolean>): LanguageStep {
  const expr = skipParentheses(statement.expression);
  if (isDocumentSetAttributeLang(expr, known)) return true;
  if (ts.isBinaryExpression(expr) && expr.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    const left = skipParentheses(expr.left);
    if (isDocumentLanguageTarget(left)) return provenLanguage(expr.right, known);
    if (ts.isIdentifier(left) && left.text !== 'document') {
      known.set(left.text, provenLanguage(expr.right, known));
      return undefined;
    }
  }
  const invoked = invokedFunction(statement);
  if (
    invoked?.body &&
    ts.isBlock(invoked.body) &&
    !parametersBindDocument(invoked.parameters) &&
    statementsSetLanguage(invoked.body.statements, known)
  )
    return true;
  return undefined;
}

function languageStep(statement: Statement, known: Map<string, boolean>): LanguageStep {
  if (ts.isEmptyStatement(statement) || ts.isFunctionDeclaration(statement)) return undefined;
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return false;
  if (ts.isVariableStatement(statement)) return declareVariables(statement, known) ? undefined : false;
  if (ts.isIfStatement(statement)) return handleIfFallback(statement, known) ? undefined : false;
  if (ts.isExpressionStatement(statement)) return expressionStep(statement, known);
  return statementMayExit(statement) ? false : undefined;
}

function statementsSetLanguage(statements: readonly Statement[], inherited?: ReadonlyMap<string, boolean>): boolean {
  const known = new Map<string, boolean>(inherited);
  for (const statement of statements) {
    const step = languageStep(statement, known);
    if (step !== undefined) return step;
  }
  return false;
}

function scriptSetsDocumentLanguage(source: string): boolean {
  if ((!source.includes('.lang') && !source.includes('setAttribute')) || source.length > maxInlineScriptLength)
    return false;
  const file = ts.createSourceFile('inline-language.js', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.JS);
  if (file.parseDiagnostics?.length || scriptBindsDocument(file)) return false;
  return statementsSetLanguage(file.statements);
}

function isClassicInlineScript(script: MarkupElement): boolean {
  if (script.tagName !== 'script' || script.hasSpreadAttributes || script.isConditional) return false;
  if (attributeNamed(script, 'src') || attributeNamed(script, 'async') || attributeNamed(script, 'defer')) return false;
  const type = attributeNamed(script, 'type');
  if (!type) return true;
  if (type.value.kind !== 'static') return false;
  return javascriptTypes.has(type.value.text.trim().toLowerCase().split(';', 1)[0].trim());
}

function scriptBody(document: MarkupDocument, script: MarkupElement): string | undefined {
  const start = offsetOf(document.text, script.line, script.column);
  if (start === undefined) return;
  const openEnd = openingTagEnd(document.text, start);
  if (openEnd < 0) return;
  const closer = /<\/script(?=[\s/>])/gi;
  closer.lastIndex = openEnd;
  const match = closer.exec(document.text);
  return document.text.slice(openEnd, match ? match.index : document.text.length);
}

function readTag(text: string, at: number): { name: string; closing: boolean; end: number } | undefined {
  if (text[at] !== '<') return;
  let index = at + 1;
  const closing = text[index] === '/';
  if (closing) index++;
  const nameStart = index;
  while (index < text.length && /[A-Za-z0-9:-]/.test(text[index])) index++;
  if (index === nameStart) return;
  const end = openingTagEnd(text, at);
  if (end < 0) return;
  return { name: text.slice(nameStart, index).toLowerCase(), closing, end };
}

function skipRawText(text: string, tagName: string, from: number): number {
  const closer = new RegExp(`</${tagName}(?=[\\s/>])`, 'gi');
  closer.lastIndex = from;
  const match = closer.exec(text);
  if (!match) return text.length;
  const end = openingTagEnd(text, match.index);
  return end < 0 ? text.length : end;
}

function rangeHasVisibleContent(text: string, from: number, to: number): boolean {
  let index = from;
  while (index < to) {
    const character = text[index];
    if (character === ' ' || character === '\n' || character === '\t' || character === '\r' || character === '\f') {
      index++;
      continue;
    }
    if (text.startsWith('<!--', index)) {
      const end = htmlCommentEnd(text, index);
      if (end === -1 || end > to) return true;
      index = end;
      continue;
    }
    if (character !== '<') return true;
    const tag = readTag(text, index);
    if (!tag || tag.end > to) return true;
    if (!tag.closing && rawTextTags.has(tag.name)) {
      index = skipRawText(text, tag.name, tag.end);
      continue;
    }
    if (!tag.closing && !nonVisibleBodyTags.has(tag.name)) return true;
    index = tag.end;
  }
  return false;
}

function leadingBodyScripts(body: MarkupElement, text: string): MarkupElement[] {
  const bodyStart = offsetOf(text, body.line, body.column);
  if (bodyStart === undefined || body.isConditional) return [];
  const contentStart = openingTagEnd(text, bodyStart);
  if (contentStart < 0) return [];
  const scripts: MarkupElement[] = [];
  for (const child of body.children) {
    const childStart = offsetOf(text, child.line, child.column);
    if (childStart === undefined || rangeHasVisibleContent(text, contentStart, childStart)) break;
    if (!nonVisibleBodyTags.has(child.tagName)) break;
    if (isClassicInlineScript(child)) scripts.push(child);
  }
  return scripts;
}

function earlyExecutableScripts(html: MarkupElement, text: string): MarkupElement[] {
  const scripts = html.children
    .filter((child) => child.tagName === 'head' && !child.isConditional)
    .flatMap((head) => head.children.filter(isClassicInlineScript));
  const body = html.children.find((child) => child.tagName === 'body');
  if (body) scripts.push(...leadingBodyScripts(body, text));
  return scripts;
}

function inlineScriptSetsDocumentLanguage(document: MarkupDocument): boolean {
  if (
    !plainHtmlFile.test(document.file) ||
    document.standaloneHtml !== true ||
    document.roots.length !== 1 ||
    serverTemplateMarker.test(document.text) ||
    (!document.text.includes('.lang') && !document.text.includes('setAttribute'))
  )
    return false;
  const [html] = document.roots;
  if (html.tagName !== 'html' || !html.isIntrinsic) return false;
  return earlyExecutableScripts(html, document.text).some((script) => {
    const body = scriptBody(document, script);
    return body !== undefined && scriptSetsDocumentLanguage(body);
  });
}

function noteInlineDocumentLanguage(document: MarkupDocument, finding: Finding): void {
  if (!finding.contextualReason && inlineScriptSetsDocumentLanguage(document))
    finding.contextualReason = documentLanguageReason;
}

export { documentLanguageReason, noteInlineDocumentLanguage };
