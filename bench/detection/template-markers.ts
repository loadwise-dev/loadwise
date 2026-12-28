// Comments of server-side templates (ejs, eta, Handlebars, Mustache, Nunjucks, Pug), which hold the detection
// markers of template-raw-html-binding cases, so marker-shaped template text is fixture content, not a case.
import path from 'node:path';

interface TextRange {
  pos: number;
  end: number;
}

// Each pattern matches, in order of preference, whatever can hide marker-shaped text: a `comment` (the only group
// read), a literal block, a tag with its quoted strings, and last an opener that none of those could close.
const quoted = String.raw`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`;
const handlebarsTokens = new RegExp(
  [
    String.raw`\\\{\{`,
    String.raw`\{\{\{\{\s*(?<block>[\w$-]+)[\s\S]*?\{\{\{\{/\k<block>\}\}\}\}`,
    String.raw`(?<comment>\{\{~?!(?:--[\s\S]*?--~?\}\}|(?!--)[\s\S]*?\}\}))`,
    String.raw`\{\{(?!\{\{|~?!)(?:${quoted}|(?!\}\})[^"'])*\}\}`,
    String.raw`(?<unclosed>\{\{)`,
  ].join('|'),
  'g',
);
const nunjucksTokens = new RegExp(
  [
    String.raw`(?<comment>\{#[\s\S]*?#\})`,
    String.raw`\{%-?\s*(?<block>raw|verbatim)\s*-?%\}[\s\S]*?\{%-?\s*end\k<block>\s*-?%\}`,
    String.raw`\{%(?!-?\s*(?:raw|verbatim)\s*-?%\})(?:${quoted}|(?!%\})[^"'])*%\}`,
    String.raw`\{\{(?:${quoted}|(?!\}\})[^"'])*\}\}`,
    String.raw`(?<unclosed>\{[{%#])`,
  ].join('|'),
  'g',
);

const ejsComment = /(?<comment><%#[\s\S]*?%>)/g;
const pugComment = /(?<comment>^[ \t]*\/\/-.*)/gm;

const templateComments: Record<string, RegExp> = {
  '.ejs': ejsComment,
  '.eta': /(?<comment><%\/\*[\s\S]*?\*\/%>)/g,
  '.handlebars': handlebarsTokens,
  '.hbs': handlebarsTokens,
  '.jade': pugComment,
  '.mustache': /(?<comment>\{\{![\s\S]*?\}\})/g,
  '.njk': nunjucksTokens,
  '.nunjucks': nunjucksTokens,
  '.pug': pugComment,
};

const TEMPLATE_MARKER_EXTENSION = new RegExp(
  String.raw`\.(?:${Object.keys(templateComments)
    .map((extension) => extension.slice(1))
    .join('|')})$`,
  'i',
);

// The comment ranges of a server template, or undefined when the file is not one.
function templateCommentRanges(file: string, text: string): TextRange[] | undefined {
  const extension = path.extname(file).toLowerCase();
  if (!Object.hasOwn(templateComments, extension)) return undefined;
  const ranges: TextRange[] = [];
  for (const match of text.matchAll(templateComments[extension])) {
    if (match.groups?.unclosed) {
      const line = text.slice(0, match.index).split('\n').length;
      throw new Error(`${file}:${line}: Unclosed or unsupported template tag while reading detection markers.`);
    }
    if (match.groups?.comment) ranges.push({ pos: match.index, end: match.index + match[0].length });
  }
  return ranges;
}

export { TEMPLATE_MARKER_EXTENSION, templateCommentRanges };
