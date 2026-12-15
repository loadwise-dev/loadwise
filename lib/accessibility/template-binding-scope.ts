import ts from 'typescript';

const unknownVueBinding = '*';
const syntaxEntities: Readonly<Record<string, string>> = {
  amp: '&',
  apos: "'",
  bsol: '\\',
  colon: ':',
  dollar: '$',
  grave: '`',
  gt: '>',
  lbrace: '{',
  lcub: '{',
  lt: '<',
  nbsp: '\u00a0',
  NewLine: '\n',
  quot: '"',
  rbrace: '}',
  rcub: '}',
  sol: '/',
  Tab: '\t',
};
const legacyEntities: ReadonlySet<string> = new Set(['amp', 'gt', 'lt', 'nbsp', 'quot']);

function bindingNames(pattern: string | undefined): string[] {
  if (!pattern?.trim()) return [];
  return parameterNames(`bindings(${pattern})`);
}

// Parameters accept annotated destructuring and defaults without turning type names into runtime bindings.
function parameterNames(signature: string): string[] {
  const script = ts.createSourceFile('bindings.ts', `function ${signature} {}`, ts.ScriptTarget.Latest);
  const [declaration] = script.statements;
  if (!declaration || !ts.isFunctionDeclaration(declaration)) return [];
  const names: string[] = [];
  function collect(name: ts.BindingName): void {
    if (ts.isIdentifier(name)) names.push(name.text);
    else for (const element of name.elements) if (ts.isBindingElement(element)) collect(element.name);
  }
  for (const parameter of declaration.parameters) collect(parameter.name);
  return names;
}

function vueScopeNames(attribute: string, value: string | undefined): string[] {
  const isLoop = attribute === 'v-for';
  const isSlot = attribute === 'v-slot' || attribute.startsWith('v-slot:') || attribute.startsWith('#');
  if ((!isLoop && !isSlot) || !value) return [];
  const expression = decodeVueExpression(value);
  if (expression === undefined) return [unknownVueBinding];
  if (!isLoop) return bindingNames(expression);
  for (const { token, start } of topLevelTokens(expression)) {
    if (token !== ts.SyntaxKind.InKeyword && token !== ts.SyntaxKind.OfKeyword) continue;
    const parameters = expression.slice(0, start).trim();
    if (parameters) return bindingNames(parameters.replace(/^\(([\s\S]*)\)$/, '$1'));
  }
  return [unknownVueBinding];
}

function* topLevelTokens(expression: string) {
  const scanner = ts.createScanner(ts.ScriptTarget.Latest, true, ts.LanguageVariant.Standard, expression);
  let depth = 0;
  for (let token = scanner.scan(); token !== ts.SyntaxKind.EndOfFileToken; token = scanner.scan()) {
    if (depth === 0) yield { token, start: scanner.getTokenStart(), end: scanner.getTokenEnd() };
    if (
      token === ts.SyntaxKind.OpenParenToken ||
      token === ts.SyntaxKind.OpenBraceToken ||
      token === ts.SyntaxKind.OpenBracketToken
    )
      depth++;
    if (
      token === ts.SyntaxKind.CloseParenToken ||
      token === ts.SyntaxKind.CloseBraceToken ||
      token === ts.SyntaxKind.CloseBracketToken
    )
      depth = Math.max(0, depth - 1);
  }
}

function eachBindingPattern(expression: string): string | undefined {
  let bindingStart = -1;
  for (const { token, start, end } of topLevelTokens(expression)) {
    if (
      token === ts.SyntaxKind.AsKeyword &&
      /\s/.test(expression[start - 1] ?? '') &&
      /\s/.test(expression[end] ?? '')
    ) {
      bindingStart = end;
    }
    if (bindingStart !== -1 && token === ts.SyntaxKind.OpenParenToken) {
      const bindings = expression.slice(bindingStart, start).trim();
      if (bindings) return bindings;
    }
  }
  return bindingStart === -1 ? undefined : expression.slice(bindingStart);
}

function svelteScopeNames(block: string, expression: string): string[] {
  if (block === 'each') return bindingNames(eachBindingPattern(expression));
  if (block === 'snippet') return parameterNames(expression.trim());
  if (block === 'await') return bindingNames(/\s(?:then|catch)\s([\s\S]+)/.exec(expression)?.[1]);
  if (block === 'then' || block === 'catch') return bindingNames(expression);
  return [];
}

function decodeCodePoint(body: string): string {
  const code = /^[xX]/.test(body) ? Number.parseInt(body.slice(1), 16) : Number(body);
  if (code === 0 || code > 0x10ffff || (code >= 0xd800 && code <= 0xdfff)) return '\ufffd';
  return String.fromCodePoint(code);
}

// Decode only one pass, as HTML does.
function decodeCharacterReferences(value: string, unknownReference?: () => void): string {
  return value.replaceAll(
    /&(?:#([xX][0-9a-fA-F]+|\d+);?|([A-Za-z][A-Za-z0-9]*)(;?))/g,
    (reference: string, body: string | undefined, name: string | undefined, semicolon: string, offset: number) => {
      if (body) return decodeCodePoint(body);
      if (!name) return reference;
      const canonical = /^(?:AMP|GT|LT|QUOT)$/.test(name) ? name.toLowerCase() : name;
      const replacement = Object.hasOwn(syntaxEntities, canonical) ? syntaxEntities[canonical] : undefined;
      if (!semicolon && (!legacyEntities.has(canonical) || value[offset + reference.length] === '=')) return reference;
      if (replacement !== undefined) return replacement;
      unknownReference?.();
      return reference;
    },
  );
}

function decodeVueExpression(value: string): string | undefined {
  let complete = true;
  const decoded = decodeCharacterReferences(value, () => {
    complete = false;
  });
  return complete ? decoded : undefined;
}

// Svelte URL analysis only needs named references that can contribute to an active scheme.
// All other names decode to text outside those schemes, or stay literal as an ampersand.
function decodeSvelteAttributePrefix(value: string): string {
  return decodeCharacterReferences(value);
}

export {
  bindingNames,
  decodeCharacterReferences,
  decodeSvelteAttributePrefix,
  decodeVueExpression,
  svelteScopeNames,
  unknownVueBinding,
  vueScopeNames,
};
