// Nunjucks tag and comment lexing shared by raw-output checks and benchmark marker discovery.
import {
  type IncompleteTemplate,
  type RawOutput,
  type TemplateComment,
  unquotedIndexOf,
  withoutStrings,
} from './server-template-text.js';

const nunjucksTagStart = /\{[{%#]/g;
const nunjucksLiteralBlock = /^-?\s*(raw|verbatim)\s*-?$/;

// The end of a `{% %}` statement, or of the `{% raw %}`/`{% verbatim %}` block it opens; -1 when it never closes.
function nunjucksStatementEnd(text: string, bodyStart: number): number {
  const close = unquotedIndexOf(text, '%}', bodyStart);
  if (close < 0) return -1;
  const literalBlock = nunjucksLiteralBlock.exec(text.slice(bodyStart, close))?.[1];
  if (!literalBlock) return close + 2;
  const endTag = new RegExp(String.raw`\{%-?\s*end${literalBlock}\s*-?%\}`, 'g');
  endTag.lastIndex = close + 2;
  const end = endTag.exec(text);
  return end ? end.index + end[0].length : -1;
}

// One forward pass over `{{ }}` output, `{% %}` statements and `{# #}` comments, as Nunjucks' lexer reads
// them: a tag-shaped string inside a statement or comment is not output, and `}}` in a quoted string does
// not end a tag.
function readNunjucks(text: string, onComment?: TemplateComment, onIncomplete?: IncompleteTemplate): RawOutput[] {
  const outputs: RawOutput[] = [];
  nunjucksTagStart.lastIndex = 0;
  for (let open = nunjucksTagStart.exec(text); open; open = nunjucksTagStart.exec(text)) {
    const bodyStart = open.index + 2;
    if (open[0] !== '{{') {
      const comment = open[0] === '{#';
      const end = comment ? text.indexOf('#}', bodyStart) : nunjucksStatementEnd(text, bodyStart);
      if (end < 0) {
        onIncomplete?.(open.index);
        break;
      }
      const resume = comment ? end + 2 : end;
      if (comment) onComment?.(open.index, resume);
      nunjucksTagStart.lastIndex = resume;
      continue;
    }
    const close = unquotedIndexOf(text, '}}', bodyStart);
    if (close < 0) {
      onIncomplete?.(open.index);
      break;
    }
    nunjucksTagStart.lastIndex = close + 2;
    const body = text.slice(bodyStart, close).replace(/^-/, '').replace(/-$/, '');
    const safeFilter = /\|\s*safe\b/.exec(withoutStrings(body));
    if (safeFilter) outputs.push({ offset: open.index, expression: body.slice(0, safeFilter.index).trim() });
  }
  return outputs;
}

export { readNunjucks };
