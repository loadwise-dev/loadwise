// The public surface of the template element parser: the markup factories the accessibility and security rules call,
// the errors they handle, the tag tables they read and the position helper the line-based rules need. The tokenizer
// itself lives in template-parser.ts.
import type { TemplateDialect } from './template-attributes.js';
import { TemplateBraceBudgetError } from './template-braces.js';
import { TemplateNestingLimitError } from './template-element-model.js';
import type { RawHtmlBinding, TemplateObservers } from './template-element-model.js';
import { mappedAngularDocument, templateDocument, vueBlockDocument } from './template-parser.js';
import { lineStartOffsets } from './template-source.js';
import { voidElements } from './template-tag-tables.js';

export type { RawHtmlBinding, TemplateDialect, TemplateObservers };

export {
  TemplateBraceBudgetError,
  TemplateNestingLimitError,
  lineStartOffsets,
  templateDocument,
  mappedAngularDocument,
  voidElements,
  vueBlockDocument,
};
