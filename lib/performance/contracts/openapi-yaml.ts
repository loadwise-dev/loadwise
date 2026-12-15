// Reads YAML OpenAPI documents into the same value-plus-locator shape the JSON reader produces, so
// the comparison does not care which format a revision uses.
import { LineCounter, isAlias, isMap, isNode, isPair, isScalar, isSeq, parseDocument } from 'yaml';
import type { Document } from 'yaml';
import type { SourcePosition } from '../types/source-position.js';

const MAX_YAML_DOCUMENT_BYTES = 10 * 1024 * 1024;
// Aliases share one parsed object, so the document stays small but every later walk visits the shared
// nodes once per use. This caps the total nodes a document may expand to, whatever its byte size.
const MAX_YAML_EXPANDED_NODES = 2_000_000;
// The yaml library's own work grows quadratically with the number of alias uses, so they are capped too.
const MAX_YAML_ALIAS_USES = 20_000;
// Each alias the library resolves also scans every anchored node before it, so anchors times aliases is
// capped at the alias-against-alias work the cap above already allows.
const MAX_YAML_ANCHOR_ALIAS_PAIRS = (MAX_YAML_ALIAS_USES * MAX_YAML_ALIAS_USES) / 2;
const yamlDocumentName = /\.ya?ml$/i;

function isYamlDocumentName(file: string) {
  return yamlDocumentName.test(file);
}

type AliasTargets = ReadonlyMap<unknown, unknown>;

function childOf(aliasTargets: AliasTargets, node: unknown, segment: string) {
  const parent = isAlias(node) ? aliasTargets.get(node) : node;
  if (isMap(parent)) {
    const pair = parent.items.find(({ key }) => isScalar(key) && String(key.value) === segment);
    return pair ? { value: pair.value, anchor: pair.key } : undefined;
  }
  if (isSeq(parent)) {
    const item = parent.items[Number(segment)];
    return item === undefined ? undefined : { value: item, anchor: item };
  }
  return undefined;
}

// Walks in document order, so an alias finds the nearest anchor defined before it without the library's
// per-alias search of the whole document. The same walk records each alias's target for the locator.
function indexAliases(document: Document.Parsed) {
  const anchors = new Map<string, { node: unknown; size: number }>();
  const aliasTargets = new Map<unknown, unknown>();
  let aliasUses = 0;
  let anchoredNodes = 0;
  const sizeOf = (node: unknown): number => {
    if (isAlias(node)) {
      aliasUses += 1;
      const anchor = anchors.get(node.source);
      if (anchor?.size === 0) throw new Error('Recursive YAML alias. Compare a JSON export instead.');
      aliasTargets.set(node, anchor?.node);
      return anchor?.size ?? 1;
    }
    if (isPair(node)) return sizeOf(node.key) + sizeOf(node.value);
    // A zero size marks an anchor whose children are still being indexed.
    if (isNode(node) && node.anchor) anchors.set(node.anchor, { node, size: 0 });
    let size = 1;
    if (isMap(node) || isSeq(node)) for (const item of node.items) size += sizeOf(item);
    if (isNode(node) && node.anchor) {
      anchoredNodes += 1;
      if (anchors.get(node.anchor)?.node === node) anchors.set(node.anchor, { node, size });
    }
    return size;
  };
  const expandedNodes = sizeOf(document.contents);
  return { expandedNodes, aliasUses, anchoredNodes, aliasTargets };
}

function startOffset(node: unknown) {
  return isNode(node) ? node.range?.[0] : undefined;
}

// A map key is where a reader looks for a field; a sequence item is located by its own start.
function createYamlLocator(document: Document.Parsed, lineCounter: LineCounter, aliasTargets: AliasTargets) {
  return function locate(segments: readonly string[]): SourcePosition {
    let node: unknown = document.contents;
    let offset = startOffset(node) ?? 0;
    for (const segment of segments) {
      const child = childOf(aliasTargets, node, segment);
      if (!child) break;
      node = child.value;
      offset = startOffset(child.anchor) ?? offset;
    }
    const { line, col } = lineCounter.linePos(offset);
    return { line, column: col };
  };
}

function parseYamlOpenApi(text: string) {
  const bytes = Buffer.byteLength(text, 'utf8');
  if (bytes > MAX_YAML_DOCUMENT_BYTES) {
    throw new Error(
      `YAML document is ${bytes} bytes, over the ${MAX_YAML_DOCUMENT_BYTES} byte limit. Compare a JSON export instead.`,
    );
  }
  const lineCounter = new LineCounter();
  // The core schema and no custom tags keep tagged values as plain data, never as constructed objects.
  const document = parseDocument(text, {
    lineCounter,
    prettyErrors: false,
    schema: 'core',
    customTags: [],
    merge: true,
    uniqueKeys: true,
  });
  const [firstError] = document.errors;
  if (firstError) throw new Error(`invalid YAML: ${firstError.message}`);
  const { expandedNodes, aliasUses, anchoredNodes, aliasTargets } = indexAliases(document);
  if (aliasUses > MAX_YAML_ALIAS_USES) {
    throw new Error(
      `YAML document uses ${aliasUses} aliases, over the ${MAX_YAML_ALIAS_USES} alias limit. Compare a JSON export instead.`,
    );
  }
  if (anchoredNodes * aliasUses > MAX_YAML_ANCHOR_ALIAS_PAIRS) {
    throw new Error(
      `YAML document has ${anchoredNodes} anchors and ${aliasUses} aliases, over the ${MAX_YAML_ANCHOR_ALIAS_PAIRS} ` +
        'anchor-times-alias limit. Compare a JSON export instead.',
    );
  }
  if (expandedNodes > MAX_YAML_EXPANDED_NODES) {
    throw new Error(
      `YAML aliases expand to ${expandedNodes} nodes, over the ${MAX_YAML_EXPANDED_NODES} node limit. Compare a JSON export instead.`,
    );
  }
  // The expanded-node cap above is the exact bound, so the library's own alias-count heuristic is off.
  const value: unknown = document.toJS({ maxAliasCount: -1 });
  return { value, locate: createYamlLocator(document, lineCounter, aliasTargets) };
}

export { isYamlDocumentName, parseYamlOpenApi, MAX_YAML_ANCHOR_ALIAS_PAIRS };
