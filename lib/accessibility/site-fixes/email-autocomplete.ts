import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { jsxDocument } from '../jsx-elements.js';
import { serverTemplateMarker, staticAttributeText, walkElements } from '../markup.js';
import { templateDocument } from '../template-elements.js';
import { isAngularTemplate } from '../template-file.js';
import type { LoadedFile, SiteFixBuilder } from '../../shared/types.js';
import { ts } from '../../performance/engine/compiler.js';
import type { Node } from 'typescript';

const ambiguousPurpose =
  /confirm|invit|recipient|third[\s_-]*party|admin|search|lookup|colleague|coworker|teammate|friend|other[\s_-]*(?:person|user|email)/i;
const emailName = /^e[-_]?mail(?:[-_]?address)?$/i;
const emailLabel = /^(?:your\s+)?e-?mail(?:\s+address)?$/i;
const fieldAttributes = new Set(['type', 'name', 'id', 'aria-label', 'required', 'class']);
const neutralCopy =
  /^(?:(?:your |my )?(?:e-?mail(?: address)?|account|profile)|sign[ -]?(?:in|up)|register|login|save|submit|continue)[:.]?$/i;
const contextAttributes = new Set(['title', 'aria-label', 'name', 'id', 'action', 'role']);
const cachedEdits = new WeakMap<LoadedFile, number | null>();

function unclearJsx(node: Node): boolean {
  if (ts.isJsxExpression(node)) return true;
  if (ts.isJsxText(node) && node.text.trim()) return !neutralCopy.test(node.text.trim());
  return ts.forEachChild(node, unclearJsx) === true;
}

// Only the part of the path below the project (or the temp directory) names the page; a user or checkout directory such
// as the Windows CI account "runneradmin" says nothing about who owns the field. On Windows, os.tmpdir() can be the 8.3
// short form (RUNNER~1) of the long path a project was created under, so the resolved long form is tried too.
function pagePathSegments(entry: LoadedFile): string[] {
  for (const base of [process.cwd(), os.tmpdir(), fs.realpathSync.native(os.tmpdir())]) {
    const relative = path.relative(base, entry.absolute);
    if (relative && !relative.startsWith('..') && !path.isAbsolute(relative)) return relative.split(/[/\\]+/);
  }
  return entry.filename.split(/[/\\]+/);
}

// A preview is deliberately limited to a single, static email control. The broad diagnostic still covers other forms.
function insertionOffset(entry: LoadedFile): number | null {
  if (
    pagePathSegments(entry).some((segment) => ambiguousPurpose.test(segment)) ||
    ambiguousPurpose.test(entry.text) ||
    serverTemplateMarker.test(entry.text)
  )
    return null;
  const jsx = /\.[jt]sx$/i.test(entry.filename);
  if (
    jsx
      ? !entry.sourceFile || unclearJsx(entry.sourceFile)
      : !/\.html?$/i.test(entry.filename) || isAngularTemplate(entry.absolute)
  )
    return null;
  // Additional wording can identify a different owner even when all input attributes say "email".
  if (
    !jsx &&
    Array.from(('>' + entry.text).matchAll(/>([^<]+)/g), (match) => match[1].trim()).some(
      (copy) => copy && !neutralCopy.test(copy),
    )
  )
    return null;
  const document =
    jsx && entry.sourceFile
      ? jsxDocument(entry.sourceFile, entry.filename)
      : templateDocument(entry.filename, entry.text, 'html');
  let offset: number | null = null;
  for (const element of walkElements(document.roots)) {
    const names = element.attributes.map((attribute) => attribute.name);
    if (
      !element.isIntrinsic ||
      element.hasSpreadAttributes ||
      element.isConditional ||
      element.tagName === 'script' ||
      element.tagName === 'template' ||
      new Set(names).size !== names.length ||
      element.attributes.some(({ name, value }) => value.kind === 'dynamic' || name.startsWith('on'))
    )
      return null;
    if (
      element.tagName !== 'input' &&
      element.attributes.some(
        ({ name, value }) =>
          contextAttributes.has(name) && (value.kind !== 'static' || !neutralCopy.test(value.text.trim())),
      )
    )
      return null;
    if (element.tagName === 'form' && staticAttributeText(element, 'autocomplete')?.trim().toLowerCase() === 'off')
      return null;
    if (element.tagName !== 'input' || staticAttributeText(element, 'type')?.toLowerCase() !== 'email') continue;
    if (
      offset !== null ||
      names.some((name) => !fieldAttributes.has(name)) ||
      !emailName.test(staticAttributeText(element, 'name') ?? '') ||
      !emailLabel.test(staticAttributeText(element, 'aria-label')?.trim() ?? '')
    )
      return null;
    const id = staticAttributeText(element, 'id');
    if (id !== undefined && !emailName.test(id)) return null;
    offset = entry.lineStarts[element.line - 1] + element.column - 1;
  }
  return offset;
}

const emailAutocomplete: SiteFixBuilder = ({ finding, load }) => {
  const { file, line, column } = finding;
  if (!file || !line || !column) return;
  const entry = load(file);
  if (!entry) return;
  if (!cachedEdits.has(entry)) cachedEdits.set(entry, insertionOffset(entry));
  const offset = cachedEdits.get(entry);
  if (
    offset == null ||
    offset !== entry.lineStarts[line - 1] + column - 1 ||
    !/^<input(?=[\s/>])/i.test(entry.text.slice(offset, offset + 7))
  )
    return;
  const at = offset + '<input'.length;
  return {
    edits: [{ start: at, end: at, text: /\.[jt]sx$/i.test(file) ? ' autoComplete="email"' : ' autocomplete="email"' }],
    note: 'Verify that this field collects the user’s own email address before enabling email autofill.',
    requiresExplicitSelection: true,
  };
};

export default { 'a11y-input-missing-autocomplete': emailAutocomplete };
