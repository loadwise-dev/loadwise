import { lineStartsOf } from '../../shared/fix/fix-hunks.js';
import type { FixResult, SiteFixBuilder, SiteFixInput } from '../../shared/types.js';
import { attributeNamed, walkElements } from '../markup.js';
import { isControlledAutoplayReview } from '../media-rules.js';
import { checkMarkup } from '../rules.js';
import { markupDocument } from '../template-file.js';

const htmlFile = /\.html?$/i;
const autoplayAttribute =
  /autoplay(?:[\t\n\f\r ]*=[\t\n\f\r ]*(?:"[^"]*"|'[^']*'|[^\t\n\f\r "'=<>`]+))?(?=[\t\n\f\r />])/iy;
const initializer = /[\t\n\f\r ]*=/y;
const maxPreviewCharacters = 4096;

interface AutoplayOffset {
  lineStart: number;
  offset: number;
}

interface AutoplayIndex {
  source: string;
  offsets: ReadonlyMap<string, AutoplayOffset>;
}

const indexesByLoad = new WeakMap<SiteFixInput['load'], Map<string, AutoplayIndex>>();

function indexAutoplayOffsets(file: string, source: string): ReadonlyMap<string, AutoplayOffset> {
  const offsets = new Map<string, AutoplayOffset>();
  const document = markupDocument(file, source);
  if (!document) return offsets;
  const locations = new Set(
    checkMarkup(document)
      .filter(isControlledAutoplayReview)
      .map(({ line, column }) => `${line}:${column}`),
  );
  if (!locations.size) return offsets;
  const starts = lineStartsOf(source);
  for (const element of walkElements(document.roots)) {
    const location = `${element.line}:${element.column}`;
    if (!locations.has(location)) continue;
    const autoplay = attributeNamed(element, 'autoplay');
    if (!autoplay) continue;
    const lineStart = starts[autoplay.line - 1];
    if (lineStart !== undefined) offsets.set(location, { lineStart, offset: lineStart + autoplay.column - 1 });
  }
  return offsets;
}

function autoplayOffsets(
  file: string,
  source: string,
  load: SiteFixInput['load'],
): ReadonlyMap<string, AutoplayOffset> {
  let files = indexesByLoad.get(load);
  if (!files) indexesByLoad.set(load, (files = new Map()));
  const cached = files.get(file);
  if (cached?.source === source) return cached.offsets;
  const offsets = indexAutoplayOffsets(file, source);
  files.set(file, { source, offsets });
  return offsets;
}

function autoplayFix({ finding, text, load }: SiteFixInput): FixResult | undefined {
  if (!isControlledAutoplayReview(finding)) return;
  const { file, line, column } = finding;
  if (!file || line === undefined || column === undefined || !htmlFile.test(file)) return;
  const entry = load(file);
  const source = text ?? entry?.text;
  if (source === undefined) return;
  const target = autoplayOffsets(entry?.absolute ?? file, source, load).get(`${line}:${column}`);
  if (!target) return;
  const { lineStart, offset } = target;
  // The shared preview renders complete touched lines. Bound their size before it materializes the hunk.
  const limit = lineStart + maxPreviewCharacters;
  const previewEnd = source.length <= limit ? source.length : source.lastIndexOf('\n', limit);
  if (previewEnd <= offset) return;
  autoplayAttribute.lastIndex = offset;
  const token = autoplayAttribute.exec(source)?.[0];
  if (!token) return;
  const end = offset + token.length;
  if (end > previewEnd) return;
  initializer.lastIndex = end;
  if (!token.includes('=') && initializer.test(source)) return;
  let start = offset;
  // A slash next to an unquoted value becomes part of that value in HTML.
  if (source[end] !== '/') {
    while (start > lineStart && /[ \t]/.test(source[start - 1])) start--;
  }
  return {
    edits: [{ start, end, text: '' }],
    note: 'Verify users can still start playback using the existing controls.',
    requiresReview: true,
  };
}

const builders: Record<string, SiteFixBuilder> = { 'a11y-media-autoplay': autoplayFix };

export default builders;
