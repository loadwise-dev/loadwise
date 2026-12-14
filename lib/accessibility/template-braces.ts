import ts from 'typescript';

const blockClose = /\/(?:if|each|await|key|snippet)\s*}/y;
const regexPrefixes = new Set([
  ts.SyntaxKind.OpenParenToken,
  ts.SyntaxKind.OpenBracketToken,
  ts.SyntaxKind.OpenBraceToken,
  ts.SyntaxKind.CommaToken,
  ts.SyntaxKind.SemicolonToken,
  ts.SyntaxKind.TemplateHead,
  ts.SyntaxKind.TemplateMiddle,
  ts.SyntaxKind.ReturnKeyword,
  ts.SyntaxKind.IfKeyword,
  ts.SyntaxKind.ElseKeyword,
  ts.SyntaxKind.ThrowKeyword,
  ts.SyntaxKind.CaseKeyword,
  ts.SyntaxKind.TypeOfKeyword,
  ts.SyntaxKind.VoidKeyword,
  ts.SyntaxKind.DeleteKeyword,
  ts.SyntaxKind.AwaitKeyword,
  ts.SyntaxKind.YieldKeyword,
  ts.SyntaxKind.InKeyword,
  ts.SyntaxKind.InstanceOfKeyword,
]);

const statementHeaders = new Set([
  ts.SyntaxKind.IfKeyword,
  ts.SyntaxKind.ForKeyword,
  ts.SyntaxKind.WhileKeyword,
  ts.SyntaxKind.WithKeyword,
]);

function expectsOperand(token: ts.SyntaxKind, previous: ts.SyntaxKind): boolean {
  if (previous === ts.SyntaxKind.DotToken || previous === ts.SyntaxKind.QuestionDotToken) return false;
  if (regexPrefixes.has(token)) return true;
  return (
    token >= ts.SyntaxKind.FirstBinaryOperator &&
    token <= ts.SyntaxKind.LastBinaryOperator &&
    token !== ts.SyntaxKind.PlusPlusToken &&
    token !== ts.SyntaxKind.MinusMinusToken
  );
}

const defaultBracePasses = 4;

class TemplateBraceBudgetError extends Error {
  constructor() {
    super('Template expression analysis exceeded its processing budget.');
  }
}

function scanToken(scanner: ts.Scanner, canReadRegex: boolean, consumeWork?: (work: number) => void): ts.SyntaxKind {
  const token = scanner.scan();
  if (!canReadRegex || (token !== ts.SyntaxKind.SlashToken && token !== ts.SyntaxKind.SlashEqualsToken)) return token;
  const afterSlash = scanner.getTokenEnd();
  const regex = scanner.reScanSlashToken();
  if (!scanner.isUnterminated()) return regex;
  consumeWork?.(scanner.getTokenEnd() - afterSlash);
  scanner.setTextPos(afterSlash);
  return token;
}

function isDirectiveToken(text: string, from: number, scanner: ts.Scanner, previous: ts.SyntaxKind): boolean {
  return (
    (scanner.getTokenStart() === from && text[from] === '#') ||
    (previous === ts.SyntaxKind.AtToken && text[from] === '@')
  );
}

/** Offset of the interpolation's closing brace. The scanner skips JavaScript comments and parses regex literals. */
function svelteBraceEnd(text: string, open: number, end = text.length, consumeWork?: (work: number) => void): number {
  return scanExpressionEnd(text, open, end, consumeWork);
}

/** Record inner pairs too so malformed Angular conditions cannot force a second pass over the same text. */
function angularConditionEnd(text: string, open: number, end: number, pairs: Map<number, number>): number {
  const parentheses = [open];
  const close = scanExpressionEnd(text, open, end, undefined, (token, scanner) => {
    if (token === ts.SyntaxKind.OpenParenToken) parentheses.push(scanner.getTokenStart());
    if (token !== ts.SyntaxKind.CloseParenToken) return false;
    const start = parentheses.pop();
    if (start !== undefined) pairs.set(start, scanner.getTokenEnd());
    return start === open;
  });
  return close === -1 ? end : close + 1;
}

function scanExpressionEnd(
  text: string,
  open: number,
  end: number,
  consumeWork?: (work: number) => void,
  closesCondition?: (token: ts.SyntaxKind, scanner: ts.Scanner) => boolean,
): number {
  let localWorkLeft = (end - open) * defaultBracePasses;
  const trackWork =
    consumeWork ??
    ((work: number) => {
      localWorkLeft -= work;
      if (localWorkLeft < 0) throw new TemplateBraceBudgetError();
    });
  let from = open + 1;
  while (from < end && /\s/.test(text[from])) from++;
  blockClose.lastIndex = from;
  if (!closesCondition && blockClose.exec(text) && blockClose.lastIndex <= end) {
    trackWork(blockClose.lastIndex - open);
    return blockClose.lastIndex - 1;
  }
  const scanner = ts.createScanner(
    ts.ScriptTarget.Latest,
    true,
    ts.LanguageVariant.Standard,
    text,
    undefined,
    from,
    end - from,
  );
  const templateDepths: number[] = [];
  const statementParentheses: boolean[] = [];
  let depth = 1;
  let previous = ts.SyntaxKind.Unknown;
  let canReadRegex = true;
  let startsStatementHeader = false;
  let cursor = open;
  for (;;) {
    let token = scanToken(scanner, canReadRegex, trackWork);
    if (token === ts.SyntaxKind.EndOfFileToken) break;
    if (token === ts.SyntaxKind.CloseBraceToken && templateDepths.at(-1) === depth - 1) {
      token = scanner.reScanTemplateToken(false);
      if (token === ts.SyntaxKind.TemplateTail) {
        templateDepths.pop();
        depth--;
      }
    } else if (token === ts.SyntaxKind.TemplateHead) {
      templateDepths.push(depth);
      depth++;
    } else if (token === ts.SyntaxKind.OpenBraceToken) depth++;
    else if (token === ts.SyntaxKind.CloseBraceToken) depth--;
    const after = scanner.getTokenEnd();
    trackWork(after - cursor);
    cursor = after;
    if (closesCondition ? closesCondition(token, scanner) : depth === 0) return scanner.getTokenStart();
    if (token === ts.SyntaxKind.OpenParenToken) statementParentheses.push(startsStatementHeader);
    const closesHeader = token === ts.SyntaxKind.CloseParenToken && statementParentheses.pop();
    startsStatementHeader =
      statementHeaders.has(token) && previous !== ts.SyntaxKind.DotToken && previous !== ts.SyntaxKind.QuestionDotToken;
    canReadRegex =
      Boolean(closesHeader) || expectsOperand(token, previous) || isDirectiveToken(text, from, scanner, previous);
    previous = token;
  }
  trackWork(end - cursor);
  return -1;
}

export { angularConditionEnd, TemplateBraceBudgetError, svelteBraceEnd };
