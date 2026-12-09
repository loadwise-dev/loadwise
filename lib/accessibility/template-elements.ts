// The public surface of the template element parser: the markup factories the accessibility and security rules call,
// the errors they handle, and the tag tables they read. The tokenizer itself lives in template-parser.ts.
import type { TemplateDialect } from './template-attributes.js';
import { TemplateBraceBudgetError } from './template-braces.js';
import { TemplateNestingLimitError } from './template-element-model.js';
import type { RawHtmlBinding } from './template-element-model.js';
import { mappedAngularDocument, templateDocument, vueBlockDocument } from './template-parser.js';
import { voidElements } from './template-tag-tables.js';

export type { RawHtmlBinding, TemplateDialect };

export {
  TemplateBraceBudgetError,
  TemplateNestingLimitError,
  templateDocument,
  mappedAngularDocument,
  voidElements,
  vueBlockDocument,
};
