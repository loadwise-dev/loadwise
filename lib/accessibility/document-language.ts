// Note a missing <html lang> when an early classic inline script sets the document language.
import { ts } from '../shared/analysis/compiler.js';
import { wellFormedLanguageTag } from './language-tags.js';
import { attributeNamed, serverTemplateMarker } from './markup.js';
import type { MarkupDocument, MarkupElement } from './markup.js';
import { htmlCommentEnd } from './template-source.js';
import type {
  ArrowFunction,
  Expression,
  FunctionExpression,
  IfStatement,
  Node,
  ParameterDeclaration,
  SourceFile,
  Statement,
  SyntaxKind,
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

function offsetOf(text: string, line: number, column: number): number | undefined {
  let offset = 0;
  for (let currentLine = 1; currentLine < line; currentLine++) {
    const newline = text.indexOf('\n', offset);
    if (newline === -1) return;
    offset = newline + 1;
  }
  return offset + column - 1;
}

function openingTagEnd(text: string, tagStart: number): number {
  let quote = '';
  for (let index = tagStart; index < text.length; index++) {
    const character = text[index];
    if (quote) {
      if (character === quote) quote = '';
    } else if (character === '"' || character === "'") quote = character;
    else if (character === '>') return index + 1;
  }
  return -1;
}

function skipParentheses(expression: Expression): Expression {
  let current = expression;
  while (ts.isParenthesizedExpression(current)) current = current.expression;
  return current;
}

function isIdentifierNamed(expression: Expression, name: string): boolean {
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

function isLocationRedirect(statement: Statement): boolean {
  if (!ts.isExpressionStatement(statement)) return false;
  const expr = skipParentheses(statement.expression);
  if (ts.isBinaryExpression(expr) && expr.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
    const left = skipParentheses(expr.left);
    if (ts.isIdentifier(left) && left.text === 'location') return true;
    if (ts.isPropertyAccessExpression(left)) {
      const obj = skipParentheses(left.expression);
      if (left.name.text === 'href') {
        if (ts.isIdentifier(obj) && obj.text === 'location') return true;
        if (
          ts.isPropertyAccessExpression(obj) &&
          obj.name.text === 'location' &&
          isIdentifierNamed(obj.expression, 'window')
        )
          return true;
      }
      if (left.name.text === 'location' && ts.isIdentifier(obj) && obj.text === 'window') return true;
    }
  }
  if (ts.isCallExpression(expr)) {
    const callee = skipParentheses(expr.expression);
    if (ts.isPropertyAccessExpression(callee) && (callee.name.text === 'replace' || callee.name.text === 'assign')) {
      const obj = skipParentheses(callee.expression);
      if (ts.isIdentifier(obj) && obj.text === 'location') return true;
      if (
        ts.isPropertyAccessExpression(obj) &&
        obj.name.text === 'location' &&
        isIdentifierNamed(obj.expression, 'window')
      )
        return true;
    }
  }
  return false;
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

function isAssignmentOperator(kind: SyntaxKind): boolean {
  return kind >= ts.SyntaxKind.FirstAssignment && kind <= ts.SyntaxKind.LastAssignment;
}

// An assignment target: a name or a destructuring pattern.
function markTargets(target: Node, known: Map<string, boolean>): void {
  if (ts.isIdentifier(target)) known.set(target.text, false);
  else if (ts.isParenthesizedExpression(target) || ts.isSpreadElement(target) || ts.isSpreadAssignment(target))
    markTargets(target.expression, known);
  else if (ts.isBinaryExpression(target)) markTargets(target.left, known);
  else if (ts.isShorthandPropertyAssignment(target)) markTargets(target.name, known);
  else if (ts.isPropertyAssignment(target)) markTargets(target.initializer, known);
  else if (ts.isArrayLiteralExpression(target)) for (const element of target.elements) markTargets(element, known);
  else if (ts.isObjectLiteralExpression(target)) for (const property of target.properties) markTargets(property, known);
}

function writtenTarget(node: Node): Node | undefined {
  if (ts.isBinaryExpression(node)) return isAssignmentOperator(node.operatorToken.kind) ? node.left : undefined;
  if (ts.isPrefixUnaryExpression(node)) {
    const writes = node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken;
    return writes ? node.operand : undefined;
  }
  if (ts.isPostfixUnaryExpression(node)) return node.operand;
  if (ts.isForInStatement(node) || ts.isForOfStatement(node)) return node.initializer;
  if (ts.isVariableDeclaration(node) || ts.isBindingElement(node))
    return ts.isIdentifier(node.name) ? node.name : undefined;
  return undefined;
}

// Drops the proof of every identifier the node writes, nested functions included. It covers code that is
// not modelled exactly, where any of those writes may have run.
function markAssigned(root: Node, known: Map<string, boolean>): void {
  const visit = (node: Node): void => {
    const target = writtenTarget(node);
    if (target) markTargets(target, known);
    ts.forEachChild(node, visit);
  };
  visit(root);
}

// Matches a branch that is exactly `name = value`.
function singleAssignment(statement: Statement): { name: string; value: Expression } | undefined {
  const body = singleStatement(statement);
  if (!body || !ts.isExpressionStatement(body)) return;
  const expr = skipParentheses(body.expression);
  if (!ts.isBinaryExpression(expr) || expr.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const left = skipParentheses(expr.left);
  if (!ts.isIdentifier(left) || left.text === 'document') return;
  return { name: left.text, value: expr.right };
}

function handleIfFallback(statement: IfStatement, known: Map<string, boolean>): boolean {
  if (statement.elseStatement) {
    markAssigned(statement, known);
    return !statementMayExit(statement);
  }
  if (isRedirectAndReturnBranch(statement.thenStatement)) {
    markAssigned(statement.expression, known);
    return true;
  }
  if (statementMayExit(statement.thenStatement)) return false;
  const assignment = singleAssignment(statement.thenStatement);
  if (!assignment) {
    markAssigned(statement, known);
    return true;
  }
  // Recognize `if (!x) x = <proven>`.
  const cond = skipParentheses(statement.expression);
  markAssigned(cond, known);
  markAssigned(assignment.value, known);
  const isFalsyGuard =
    ts.isPrefixUnaryExpression(cond) &&
    cond.operator === ts.SyntaxKind.ExclamationToken &&
    isIdentifierNamed(cond.operand, assignment.name);
  if (!provenLanguage(assignment.value, known)) known.set(assignment.name, false);
  else if (isFalsyGuard) known.set(assignment.name, true);
  return true;
}

// What an invoked function inherits: a parameter hides the outer variable of its name.
function withoutShadowed(
  known: ReadonlyMap<string, boolean>,
  parameters: readonly ParameterDeclaration[],
): Map<string, boolean> {
  return new Map(
    [...known].map(([name, proven]) => [
      name,
      proven && !parameters.some((parameter) => bindingDeclares(parameter.name, name)),
    ]),
  );
}

function statementsSetLanguage(statements: readonly Statement[], inherited?: ReadonlyMap<string, boolean>): boolean {
  const known = new Map<string, boolean>(inherited);
  for (const statement of statements) {
    if (ts.isEmptyStatement(statement)) continue;
    if (ts.isFunctionDeclaration(statement)) {
      markAssigned(statement, known);
      continue;
    }
    if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return false;
    if (ts.isVariableStatement(statement)) {
      for (const declaration of statement.declarationList.declarations) {
        if (!ts.isIdentifier(declaration.name)) {
          markAssigned(declaration, known);
          continue;
        }
        if (declaration.name.text === 'document') return false;
        const proven = declaration.initializer ? provenLanguage(declaration.initializer, known) : false;
        markAssigned(declaration, known);
        known.set(declaration.name.text, proven);
      }
      continue;
    }
    if (ts.isIfStatement(statement)) {
      if (!handleIfFallback(statement, known)) return false;
      continue;
    }
    if (ts.isExpressionStatement(statement)) {
      const expr = skipParentheses(statement.expression);
      if (isDocumentSetAttributeLang(expr, known)) return true;
      if (ts.isBinaryExpression(expr) && expr.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
        const left = skipParentheses(expr.left);
        if (isDocumentLanguageTarget(left)) return provenLanguage(expr.right, known);
        if (ts.isIdentifier(left) && left.text !== 'document') {
          const proven = provenLanguage(expr.right, known);
          markAssigned(statement, known);
          known.set(left.text, proven);
          continue;
        }
      }
      const invoked = invokedFunction(statement);
      if (invoked?.body && ts.isBlock(invoked.body) && !parametersBindDocument(invoked.parameters)) {
        if (statementsSetLanguage(invoked.body.statements, withoutShadowed(known, invoked.parameters))) return true;
      }
      markAssigned(statement, known);
      continue;
    }
    if (statementMayExit(statement)) return false;
    markAssigned(statement, known);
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
  const scripts: MarkupElement[] = [];
  for (const child of html.children) {
    if (child.tagName === 'head' && !child.isConditional) {
      for (const headChild of child.children) {
        if (isClassicInlineScript(headChild)) scripts.push(headChild);
      }
    }
  }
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

export { documentLanguageReason, inlineScriptSetsDocumentLanguage };
