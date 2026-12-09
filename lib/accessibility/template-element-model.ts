// The values the template parser reads one element into: the frame of an element that is still open, the attributes
// of one start tag, and the observers a caller can supply while the region is parsed.
import type { MarkupAttribute, MarkupElement } from './markup.js';

// Rules and the tree walks recurse once per nesting level; deeper tags of a pathological file become siblings so the
// recursion stays shallow.
const maxOpenElements = 500;
// Buttons, and the icon elements whose emptiness decides a button's name.
const textTrackedTags: ReadonlySet<string> = new Set(['button', 'i', 'span']);

type PositionAt = (offset: number) => { line: number; column: number };

class TemplateNestingLimitError extends Error {
  constructor() {
    super('Raw HTML template analysis exceeded its element nesting limit.');
  }
}

interface OpenElement {
  tagName: string;
  matchKey: string;
  isIntrinsic: boolean;
  isTransparent: boolean;
  attributes: MarkupAttribute[];
  hasSpreadAttributes: boolean;
  isConditional: boolean;
  vuePre?: boolean;
  vueLiteral: boolean;
  scopedNames: Set<string>;
  templateScopes?: ReadonlySet<string>;
  staticText?: string;
  hasPossibleDirectText?: true;
  children: MarkupElement[];
  line: number;
  column: number;
}

interface OpenElementInit {
  tagName: string;
  matchKey: string;
  offset: number;
  attributes: MarkupAttribute[];
  hasSpreadAttributes: boolean;
  isConditional: boolean;
  isTransparent: boolean;
  vueLiteral?: boolean;
  scopedNames?: string[];
}

interface ParsedAttributes {
  attributes: MarkupAttribute[];
  hasSpreadAttributes: boolean;
  isConditional: boolean;
  isSelfClosing: boolean;
  vuePre?: boolean;
  next: number;
  scopedNames?: string[];
  rawHtml?: { expression: string | undefined; offset: number }[];
}

interface RawHtmlBinding {
  expression: string | undefined;
  line: number;
  column: number;
  scopes: readonly ReadonlySet<string>[];
}

interface TemplateObservers {
  rawHtml?: (binding: RawHtmlBinding) => void;
  script?: (source: string, attributes: readonly MarkupAttribute[]) => void;
}

export { maxOpenElements, TemplateNestingLimitError, textTrackedTags };
export type { OpenElement, OpenElementInit, ParsedAttributes, PositionAt, RawHtmlBinding, TemplateObservers };
