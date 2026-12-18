// Text checks for the packed-tarball smoke: placeholders in documented commands and stack traces in output.
const STACK_FRAME_LOCATION = /:\d+:\d+\)/g;
const LINE_TERMINATOR = /[\n\r\u2028\u2029]/;
const PLACEHOLDER_ID = 'FINDING_ID';

// An `<angle>` group: `<`, at least one character that is not `>`, then `>`. Plain string search stays linear on
// text with many unclosed `<`.
function hasAngleGroup(token: string): boolean {
  for (let open = token.indexOf('<'); open >= 0; open = token.indexOf('<', open + 1)) {
    const close = token.indexOf('>', open + 1);
    if (close < 0) return false;
    if (close > open + 1) return true;
  }
  return false;
}

export const isPlaceholder = (token: string): boolean => token.includes(PLACEHOLDER_ID) || hasAngleGroup(token);

// An indented `at name (location:line:column)` line. Blank lines before the `at` count as its indentation.
function isStackFrame(line: string, previousBlank: boolean): boolean {
  const indent = line.length - line.trimStart().length;
  if ((indent === 0 && !previousBlank) || !line.startsWith('at ', indent)) return false;
  const frame = line.slice(indent + 'at '.length);
  const nameEnd = frame.indexOf('(', 1);
  if (nameEnd < 0) return false;
  STACK_FRAME_LOCATION.lastIndex = nameEnd + 2;
  return STACK_FRAME_LOCATION.test(frame);
}

export function hasStackTrace(output: string): boolean {
  if (output.includes('node:internal')) return true;
  let previousBlank = false;
  for (const line of output.split(LINE_TERMINATOR)) {
    if (isStackFrame(line, previousBlank)) return true;
    previousBlank = line.trim() === '';
  }
  return false;
}
