// Comments of server-side templates (ejs, eta, Handlebars, Mustache, Nunjucks, Pug), which hold the detection
// markers of template-raw-html-binding cases, so marker-shaped template text is fixture content, not a case.
import path from 'node:path';

interface TextRange {
  pos: number;
  end: number;
}

const handlebarsComment = /\{\{~?!--[\s\S]*?--~?\}\}|\{\{~?![\s\S]*?\}\}/g;
const pugComment = /^[ \t]*\/\/-.*/gm;
const templateComments: Record<string, RegExp> = {
  '.ejs': /<%#[\s\S]*?%>/g,
  '.eta': /<%\/\*[\s\S]*?\*\/%>/g,
  '.handlebars': handlebarsComment,
  '.hbs': handlebarsComment,
  '.jade': pugComment,
  '.mustache': /\{\{![\s\S]*?\}\}/g,
  '.njk': /\{#[\s\S]*?#\}/g,
  '.nunjucks': /\{#[\s\S]*?#\}/g,
  '.pug': pugComment,
};

const TEMPLATE_MARKER_EXTENSION = new RegExp(
  String.raw`\.(?:${Object.keys(templateComments)
    .map((extension) => extension.slice(1))
    .join('|')})$`,
);

// The comment ranges of a server template, or undefined when the file is not one.
function templateCommentRanges(file: string, text: string): TextRange[] | undefined {
  const extension = path.extname(file).toLowerCase();
  if (!Object.hasOwn(templateComments, extension)) return undefined;
  return [...text.matchAll(templateComments[extension])].map((match) => ({
    pos: match.index,
    end: match.index + match[0].length,
  }));
}

export { TEMPLATE_MARKER_EXTENSION, templateCommentRanges };
