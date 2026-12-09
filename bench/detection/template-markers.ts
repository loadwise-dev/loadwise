// Comments of server-side templates (ejs, eta, Handlebars, Mustache, Nunjucks, Pug), which hold the detection
// markers of template-raw-html-binding cases, so marker-shaped template text is fixture content, not a case.
import path from 'node:path';
import { readHandlebars } from '../../lib/security/files/server-template-handlebars.js';
import { readNunjucks } from '../../lib/security/files/server-template-nunjucks.js';
import type { IncompleteTemplate, TemplateComment } from '../../lib/security/files/server-template-text.js';

interface TextRange {
  pos: number;
  end: number;
}

const pugComment = /^[ \t]*\/\/-.*/gm;
type CommentReader = (text: string, onComment: TemplateComment, onIncomplete: IncompleteTemplate) => unknown;

const templateComments: Record<string, RegExp | CommentReader> = {
  '.ejs': /<%#[\s\S]*?%>/g,
  '.eta': /<%\/\*[\s\S]*?\*\/%>/g,
  '.handlebars': readHandlebars,
  '.hbs': readHandlebars,
  '.jade': pugComment,
  '.mustache': /\{\{![\s\S]*?\}\}/g,
  '.njk': readNunjucks,
  '.nunjucks': readNunjucks,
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
  const reader = templateComments[extension];
  if (typeof reader === 'function') {
    const ranges: TextRange[] = [];
    reader(
      text,
      (pos, end) => ranges.push({ pos, end }),
      (offset) => {
        const line = text.slice(0, offset).split('\n').length;
        throw new Error(`${file}:${line}: Unclosed or unsupported template tag while reading detection markers.`);
      },
    );
    return ranges;
  }
  return [...text.matchAll(reader)].map((match) => ({
    pos: match.index,
    end: match.index + match[0].length,
  }));
}

export { TEMPLATE_MARKER_EXTENSION, templateCommentRanges };
