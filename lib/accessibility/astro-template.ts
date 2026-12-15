import { createRequire } from 'node:module';
import type { parse as parseAstro } from '@astrojs/compiler/sync';
import type { AttributeNode, ElementNode, Node, Point } from '@astrojs/compiler/types';
import { intrinsicTagPattern } from './markup.js';
import type { MarkupAttribute, MarkupDocument, MarkupElement } from './markup.js';
import { textTrackedTags } from './template-element-model.js';
import { normalizeAttribute } from './template-attributes.js';

const require = createRequire(import.meta.url);
const maximumMarkupDepth = 500;
const errorSeverity = 1;
const contentDirectives = new Set(['set:html', 'set:text']);

function contentDirective(attributes: readonly AttributeNode[]): string | undefined {
  return attributes.find(({ name }) => contentDirectives.has(name.toLowerCase()))?.name.toLowerCase();
}

// Flow across an expression or a component is unknown. Keep its position in the outline
// without exposing any attributes or descendants to static rules.
function opaqueMarkup(point: Pick<Point, 'line' | 'column'> | undefined): MarkupElement[] {
  if (!point || point.line < 1 || point.column < 1) return [];
  return [
    {
      tagName: 'astro-opaque',
      isIntrinsic: false,
      attributes: [],
      hasSpreadAttributes: false,
      mayContainLabels: true,
      children: [],
      line: point.line,
      column: point.column,
    },
  ];
}

function parseTemplate(text: string) {
  try {
    const { parse }: { parse: typeof parseAstro } = require('@astrojs/compiler/sync');
    return parse(text, { position: true });
  } catch {
    return undefined;
  }
}

function astroDocument(file: string, text: string): MarkupDocument | undefined {
  const parsed = parseTemplate(text);
  if (!parsed) return;
  const { ast, diagnostics } = parsed;
  if (diagnostics.some(({ severity }) => severity === errorSeverity)) return;
  const lineStarts = [0, ...Array.from(text.matchAll(/\n/g), (match) => match.index + 1)];

  // The parser can add implicit HTML nodes. Use only locations that correspond to an actual token in the file.
  function location(point: Point | undefined, token: string): { line: number; column: number } | undefined {
    if (!point || point.line < 1 || point.column < 1) return;
    const start = lineStarts[point.line - 1];
    if (start === undefined || !text.startsWith(token, start + point.column - 1)) return;
    return { line: point.line, column: point.column };
  }

  function staticElements(nodes: readonly Node[], depth: number): MarkupElement[] {
    if (depth > maximumMarkupDepth) return [];
    const elements: MarkupElement[] = [];
    for (const node of nodes) {
      for (const element of staticNode(node, depth)) elements.push(element);
    }
    return elements;
  }

  function staticNode(node: Node, depth: number): readonly MarkupElement[] {
    switch (node.type) {
      case 'expression':
      case 'component':
      case 'custom-element':
        return opaqueMarkup(node.position?.start);
      case 'fragment':
        return staticChildren(node, depth, contentDirective(node.attributes));
      case 'element': {
        if (!intrinsicTagPattern.test(node.name.toLowerCase())) return opaqueMarkup(node.position?.start);
        const elementLocation = location(node.position?.start, '<' + node.name);
        return elementLocation ? [staticElement(node, elementLocation, depth)] : [];
      }
      default:
        return [];
    }
  }

  function staticChildren(
    node: Pick<ElementNode, 'attributes' | 'children' | 'position'>,
    depth: number,
    directive: string | undefined,
  ): MarkupElement[] {
    if (directive === 'set:html') return opaqueMarkup(node.position?.start);
    if (directive === 'set:text') return [];
    return staticElements(node.children, depth + 1);
  }

  function staticElement(
    node: ElementNode,
    elementLocation: Pick<Point, 'line' | 'column'>,
    depth: number,
  ): MarkupElement {
    const attributes: MarkupAttribute[] = [];
    const tagName = node.name.toLowerCase();
    let hasSpreadAttributes = false;
    for (const attribute of node.attributes) {
      const at = location(attribute.position?.start, attribute.name);
      if (attribute.kind === 'spread' || !at) {
        hasSpreadAttributes = true;
        continue;
      }
      // The compiler includes inner whitespace in the name and starts the column just after the opening brace.
      const name = attribute.kind === 'shorthand' ? attribute.name.trim() : attribute.name;
      if (name.toLowerCase() === 'onclick' && (attribute.kind === 'quoted' || attribute.kind === 'empty')) {
        const click = normalizeAttribute('html', name, attribute.value, false);
        if (click.kind === 'attribute') attributes.push({ ...click, ...at });
        continue;
      }
      attributes.push({
        name: name.toLowerCase(),
        value:
          attribute.kind === 'quoted' || attribute.kind === 'empty'
            ? { kind: 'static', text: attribute.value }
            : { kind: 'dynamic' },
        ...at,
      });
    }
    const directive = contentDirective(node.attributes);
    const staticText =
      !directive &&
      (tagName === 'a' || tagName === 'title' || tagName === 'caption') &&
      node.children.every((child) => child.type === 'text')
        ? node.children.map((child) => (child.type === 'text' ? child.value : '')).join('')
        : undefined;
    // Only element children are evidence of an icon-only button; an expression child stays an opaque element, which
    // keeps a button it may name unreported, and an Astro button with no children at all stays open.
    const hasOnlyElementChildren =
      !directive &&
      textTrackedTags.has(tagName) &&
      (tagName !== 'button' || node.children.some((child) => child.type === 'element')) &&
      !node.children.some((child) => child.type === 'text' && child.value.trim());
    return {
      tagName,
      isIntrinsic: true,
      attributes,
      hasSpreadAttributes,
      ...(staticText === undefined ? {} : { staticText }),
      ...(hasOnlyElementChildren && { hasOnlyElementChildren: true }),
      children: staticChildren(node, depth, directive),
      ...elementLocation,
    };
  }

  return { file, text, roots: staticElements(ast.children, 0) };
}

export { astroDocument };
