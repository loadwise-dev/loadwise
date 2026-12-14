import ts from 'typescript';
import { hasCommentBetween } from '../../performance/site-fixes/helpers.js';
import { applyEdits } from '../../shared/fix/fix-hunks.js';
import { importBindingsOf, unusedImportBindings } from '../unused/unused-bindings.js';
import { walkNodes } from '../analysis/walk.js';
import { hasModifier } from '../quality/modifiers.js';
import type { Node, SourceFile, VariableStatement } from 'typescript';
import type { FixChange, FixResult, SiteFixBuilder, SiteFixInput, TextEdit } from '../../shared/types.js';
import type { ProjectSiteFixInput } from '../types/site-fix-loader.js';

// A statement alone on its line goes together with one line break, so no blank line is left behind.
// The fix hunks are whole lines, so the break before it is dropped; on the first line the
// following line's indentation is. Anything else sharing the line (a trailing comment, another
// statement) would be orphaned by the removal, so there is no edit.
function statementRemoval(sourceFile: SourceFile, node: Node): TextEdit | undefined {
  const { text } = sourceFile;
  const start = node.getStart(sourceFile);
  const lineStart = text.lastIndexOf('\n', start - 1) + 1;
  const nextBreak = text.indexOf('\n', node.end);
  const lineEnd = nextBreak === -1 ? text.length : nextBreak;
  const aloneOnLine = text.slice(lineStart, start).trim() === '' && text.slice(node.end, lineEnd).trim() === '';
  if (!aloneOnLine) return;
  if (lineStart > 0) {
    const breakStart = text[lineStart - 2] === '\r' ? lineStart - 2 : lineStart - 1;
    return { start: breakStart, end: node.end, text: '' };
  }
  const following = /^[ \t]*\r?\n[ \t]*/.exec(text.slice(node.end));
  if (!following) return { start, end: node.end, text: '' };
  // The next line's first character is rewritten in place so the edit reaches that row.
  const reachedEnd = node.end + following[0].length;
  // Nothing follows the line break, so there is no character to rewrite and the edit stops at the end.
  if (reachedEnd >= text.length) return { start, end: text.length, text: '' };
  return { start, end: reachedEnd + 1, text: text.slice(reachedEnd, reachedEnd + 1) };
}

const sharedLineNote =
  'Not applied: the statement shares its line with a comment or another statement that removing it would orphan.';

// The binding a finding sits on: a named or namespace specifier, or the default import's name.
function importBindingAt(node: Node): Node | undefined {
  const specifier = ts.findAncestor(
    node,
    (candidate) => ts.isImportSpecifier(candidate) || ts.isNamespaceImport(candidate),
  );
  if (specifier) return specifier;
  return ts.isIdentifier(node) && ts.isImportClause(node.parent) && node.parent.name === node ? node : undefined;
}

// The unused-import findings of one file are judged against the same set, so one parse serves them all.
const unusedAnchorsBySourceFile = new WeakMap<SourceFile, ReadonlySet<Node>>();

// Siblings are judged without the project's compiler options, so a configured `jsxFactory` that only
// JSX reads looks unused. In a fix run, only siblings the scan also reported under those options go.
function unusedAnchorsOf(sourceFile: SourceFile, file: string, reported: ReadonlySet<string>) {
  const cached = unusedAnchorsBySourceFile.get(sourceFile);
  if (cached) return cached;
  const confirmed = (anchor: Node) => {
    const { line, character } = sourceFile.getLineAndCharacterOfPosition(anchor.getStart(sourceFile));
    return reported.has(`${file}:${line + 1}:${character + 1}`);
  };
  const anchors: ReadonlySet<Node> = new Set<Node>(
    unusedImportBindings(sourceFile, {})
      .map((binding) => binding.anchor)
      .filter(confirmed),
  );
  unusedAnchorsBySourceFile.set(sourceFile, anchors);
  return anchors;
}

// What the clause keeps once its unused parts are gone: the default name, then the namespace or the
// remaining named imports.
function keptClauseParts(clause: ts.ImportClause, unused: ReadonlySet<Node>): string[] {
  const parts: string[] = [];
  if (clause.name && !unused.has(clause.name)) parts.push(clause.name.text);
  const named = clause.namedBindings;
  if (!named) return parts;
  if (ts.isNamespaceImport(named)) {
    if (!unused.has(named)) parts.push(named.getText());
    return parts;
  }
  const keptElements = named.elements.filter((element) => !unused.has(element));
  if (keptElements.length) parts.push(`{ ${keptElements.map((element) => element.getText()).join(', ')} }`);
  return parts;
}

// Selected names of one import share a rewrite so their edits do not overlap.
function clauseRewrite(
  clause: ts.ImportClause,
  unused: ReadonlySet<Node>,
  sourceFile: SourceFile,
): TextEdit | undefined {
  const firstBinding = clause.name ?? clause.namedBindings;
  if (!firstBinding) return;
  return {
    start: firstBinding.getStart(sourceFile),
    end: clause.end,
    text: keptClauseParts(clause, unused).join(', '),
  };
}

function removeUnusedImport({ finding, node, sourceFile, load }: ProjectSiteFixInput): FixResult | undefined {
  if (!node || !sourceFile || typeof finding.file !== 'string') return;
  const target = importBindingAt(node);
  const declaration = target && ts.findAncestor(target, ts.isImportDeclaration);
  if (!target || !declaration) return;
  const selected = load.reportedUnusedImports;
  const location = `${finding.file}:${finding.line}:${finding.column}`;
  const unused = new Set<Node>(selected?.has(location) ? unusedAnchorsOf(sourceFile, finding.file, selected) : []);
  unused.add(target);
  return removeImportBindings(sourceFile, declaration, unused);
}

function removeImportBindings(
  sourceFile: SourceFile,
  declaration: ts.ImportDeclaration,
  unused: ReadonlySet<Node>,
): FixResult | undefined {
  const clause = declaration.importClause;
  if (!clause) return;
  if (keptClauseParts(clause, unused).length === 0) {
    const removal = unusedDeclarationRemoval(sourceFile, declaration);
    if (!removal) return { edits: [], note: sharedLineNote };
    // Dropping a whole import also drops whatever running the module did, unless it only held types.
    return {
      edits: [removal],
      omitWhyComment: true,
      ...(!clause.isTypeOnly && {
        requiresReview: true,
        note: 'Removes the whole import. If the module is loaded for its side effects, keep it as a bare `import "module"` instead.',
      }),
    };
  }
  const edit = clauseRewrite(clause, unused, sourceFile);
  if (!edit) return;
  // The rewrite regenerates the clause from its names, so a comment inside it would be lost.
  if (hasCommentBetween(sourceFile.text, edit.start, edit.end)) {
    return { edits: [], note: 'Not applied: the import clause contains comments that rewriting it would remove.' };
  }
  const named = clause.namedBindings;
  if (
    !clause.isTypeOnly &&
    named &&
    ts.isNamedImports(named) &&
    (!clause.name || unused.has(clause.name)) &&
    named.elements.every((element) => unused.has(element) || element.isTypeOnly) &&
    (clause.name || named.elements.some((element) => !element.isTypeOnly))
  ) {
    return {
      edits: [edit],
      requiresReview: true,
      note: 'Removes the last value binding. Depending on the transpiler, the module may stop running for its side effects.',
    };
  }
  return { edits: [edit], note: 'Removes only the unused name from the import.' };
}

// Work from the exact previews the user approved. Two individually safe removals can
// jointly drop the last value import, which needs a separate review.
export function combineImportRemovals(changes: readonly FixChange[]): void {
  const { before } = changes[0];
  const source = ts.createSourceFile('imports.ts', before, ts.ScriptTarget.Latest, true);
  if (source.parseDiagnostics?.length) return;
  const [declaration] = source.statements;
  if (source.statements.length !== 1 || !ts.isImportDeclaration(declaration) || !declaration.importClause) return;
  const approved = new Set(changes.map((change) => change.after));
  const removed = new Set<Node>();
  const bindings = importBindingsOf(declaration);
  for (const { anchor } of bindings) {
    const edit = clauseRewrite(declaration.importClause, new Set([anchor]), source);
    if (edit && approved.has(applyEdits(before, [edit]))) removed.add(anchor);
  }
  if (removed.size !== changes.length) return;
  const combined = removeImportBindings(source, declaration, removed);
  if (!combined?.edits?.length || combined.requiresReview) return;
  // The preview omits adjacent statements, so a whole type import must keep a boundary for ASI.
  const edits =
    removed.size === bindings.length
      ? [{ start: declaration.getStart(source), end: declaration.end, text: ';' }]
      : combined.edits;
  const after = applyEdits(before, edits);
  for (const change of changes) change.after = after;
}

// A simple identifier still needs a separate check for a potentially observable read.
function pureInitializer(initializer: ts.Expression | undefined): boolean {
  if (!initializer) return true;
  if (ts.isPrefixUnaryExpression(initializer)) return ts.isNumericLiteral(initializer.operand);
  return (
    ts.isNumericLiteral(initializer) ||
    ts.isBigIntLiteral(initializer) ||
    ts.isStringLiteral(initializer) ||
    ts.isNoSubstitutionTemplateLiteral(initializer) ||
    ts.isRegularExpressionLiteral(initializer) ||
    ts.isIdentifier(initializer) ||
    ts.isArrowFunction(initializer) ||
    ts.isFunctionExpression(initializer) ||
    initializer.kind === ts.SyntaxKind.TrueKeyword ||
    initializer.kind === ts.SyntaxKind.FalseKeyword ||
    initializer.kind === ts.SyntaxKind.NullKeyword
  );
}

function literalInitializer(initializer: ts.Expression): boolean {
  return (
    !ts.isIdentifier(initializer) &&
    !ts.isRegularExpressionLiteral(initializer) &&
    !ts.isArrowFunction(initializer) &&
    !ts.isFunctionExpression(initializer) &&
    pureInitializer(initializer)
  );
}

// `const check: Expected = value;` can exist only to make the compiler test that `value` is assignable
// to `Expected`; deleting it still compiles but drops the check.
function mayAssertType(declaration: ts.VariableDeclaration): boolean {
  return (
    declaration.type !== undefined &&
    declaration.initializer !== undefined &&
    !literalInitializer(declaration.initializer)
  );
}

function onlyStatementOf(declaration: ts.VariableDeclaration): VariableStatement | undefined {
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || statement.declarationList.declarations.length !== 1) return;
  const container = statement.parent;
  return ts.isBlock(container) || ts.isSourceFile(container) || ts.isCaseClause(container) ? statement : undefined;
}

function readsParameter(statement: VariableStatement, name: string): boolean {
  const scope = statement.parent;
  if (!ts.isBlock(scope) || !ts.isFunctionLike(scope.parent)) return false;
  return scope.parent.parameters.some((parameter) => ts.isIdentifier(parameter.name) && parameter.name.text === name);
}

function removeUnusedLocal({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  const declaration = ts.findAncestor(node, ts.isVariableDeclaration);
  const statement = declaration && onlyStatementOf(declaration);
  if (!declaration || !statement || !pureInitializer(declaration.initializer)) return;
  const removal = unusedDeclarationRemoval(sourceFile, statement);
  if (!removal) return { edits: [], note: sharedLineNote };
  if (mayAssertType(declaration)) {
    return {
      edits: [removal],
      requiresReview: true,
      note: 'The type annotation may be a compile-time check that the value is assignable to it, as in type tests. Removing the variable drops that check; keep it if it is one.',
    };
  }
  // `const unused = register;` can be the only reference that keeps a value import from being elided.
  if (declaration.initializer && functionRemovalRisks(declaration.initializer, sourceFile).mayElideImport) {
    return {
      edits: [removal],
      requiresReview: true,
      note: 'Removing this variable may elide an import or JSX runtime dependency and skip the imported module’s side effects.',
    };
  }
  const initializer = declaration.initializer;
  if (initializer && ts.isIdentifier(initializer) && !readsParameter(statement, initializer.text)) {
    return {
      edits: [removal],
      requiresReview: true,
      note: 'Reading the identifier may invoke a global getter or throw if the binding is missing or uninitialized.',
    };
  }
  return {
    edits: [removal],
    note: 'Removes a variable that is never read; its initializer has no side effects.',
  };
}

const typescriptSource = /\.[cm]?tsx?$/i;

function mayEraseStatement(statement: ts.Statement | undefined): boolean {
  return (
    !!statement &&
    (ts.isInterfaceDeclaration(statement) ||
      ts.isTypeAliasDeclaration(statement) ||
      ts.isImportEqualsDeclaration(statement) ||
      ts.isExportDeclaration(statement) ||
      ts.isModuleDeclaration(statement) ||
      ts.isEnumDeclaration(statement) ||
      (ts.isFunctionDeclaration(statement) && !statement.body) ||
      hasModifier(statement, ts.SyntaxKind.DeclareKeyword))
  );
}

type StatementScope = ts.Block | ts.SourceFile | ts.CaseClause;

const retainedBoundaries = new WeakMap<StatementScope, ReadonlySet<ts.Statement>>();

function boundariesIn(scope: StatementScope): ReadonlySet<ts.Statement> {
  const cached = retainedBoundaries.get(scope);
  if (cached) return cached;
  const boundaries = new Set<ts.Statement>();
  const typed = typescriptSource.test(scope.getSourceFile().fileName);
  let needsBoundary = false;
  // Look past whole runs of declarations, which can be erased by TypeScript or removed together by Loadwise.
  for (let index = scope.statements.length - 1; index >= 0; index--) {
    const statement = scope.statements[index];
    if (
      ts.isVariableStatement(statement) ||
      ts.isFunctionDeclaration(statement) ||
      (ts.isImportDeclaration(statement) && !!statement.importClause) ||
      (typed && mayEraseStatement(statement))
    ) {
      if (needsBoundary) boundaries.add(statement);
      continue;
    }
    // Strings might enter the directive prologue. Some other expressions can join the preceding line via ASI.
    needsBoundary =
      ts.isExpressionStatement(statement) &&
      (ts.isStringLiteral(statement.expression) || /^(?:[([`/+\-<]|(?:as|satisfies)\b)/.test(statement.getText()));
  }
  retainedBoundaries.set(scope, boundaries);
  return boundaries;
}

function unusedDeclarationRemoval(
  sourceFile: SourceFile,
  declaration: ts.FunctionDeclaration | ts.ImportDeclaration | VariableStatement,
): TextEdit | undefined {
  const removal = statementRemoval(sourceFile, declaration);
  if (!removal) return;
  const scope = declaration.parent;
  const ownsStatements = ts.isBlock(scope) || ts.isSourceFile(scope) || ts.isCaseClause(scope);
  return ownsStatements && boundariesIn(scope).has(declaration)
    ? { start: declaration.getStart(sourceFile), end: declaration.end, text: ';' }
    : removal;
}

const durableModuleMarkers = new WeakMap<SourceFile, boolean>();

function hasDurableModuleMarker(sourceFile: SourceFile): boolean {
  const cached = durableModuleMarkers.get(sourceFile);
  if (cached !== undefined) return cached;
  // Use only markers that do not expose bindings another unused-code fix could remove.
  const marked = sourceFile.statements.some(
    (statement) =>
      (ts.isImportDeclaration(statement) && !statement.importClause) ||
      (ts.isExportDeclaration(statement) &&
        !statement.isTypeOnly &&
        !statement.moduleSpecifier &&
        !!statement.exportClause &&
        ts.isNamedExports(statement.exportClause) &&
        statement.exportClause.elements.length === 0),
  );
  durableModuleMarkers.set(sourceFile, marked);
  return marked;
}

// `removed` is the code a fix deletes: a function declaration or a variable's initializer.
function functionRemovalRisks(removed: ts.Node, sourceFile: SourceFile) {
  const typescript = typescriptSource.test(sourceFile.fileName);
  const names = new Set<string>();
  for (const statement of sourceFile.statements) {
    if (ts.isImportEqualsDeclaration(statement) && !statement.isTypeOnly) names.add(statement.name.text);
    if (!ts.isImportDeclaration(statement) || statement.importClause?.isTypeOnly) continue;
    for (const { anchor, name } of importBindingsOf(statement)) {
      if (!ts.isImportSpecifier(anchor) || !anchor.isTypeOnly) names.add(name);
    }
  }
  let mayElideImport = false;
  let containsImportMeta = false;
  walkNodes(removed, (node) => {
    // JSX can reference a configured classic factory or introduce an automatic runtime import.
    if (ts.isJsxElement(node) || ts.isJsxSelfClosingElement(node) || ts.isJsxFragment(node)) mayElideImport = true;
    if (typescript && ts.isIdentifier(node) && names.has(node.text)) mayElideImport = true;
    if (ts.isMetaProperty(node) && node.keywordToken === ts.SyntaxKind.ImportKeyword) containsImportMeta = true;
  });
  return { mayElideImport, mayTurnModuleIntoScript: containsImportMeta && !hasDurableModuleMarker(sourceFile) };
}

function removeUnusedFunction({ node, sourceFile }: SiteFixInput): FixResult | undefined {
  if (!node || !sourceFile) return;
  const declaration = ts.findAncestor(node, ts.isFunctionDeclaration);
  if (!declaration || declaration.name !== node || !declaration.body) return;
  const start = declaration.getStart(sourceFile);
  if (hasCommentBetween(sourceFile.text, declaration.getFullStart(), start)) {
    return { edits: [], note: 'Not applied: check the comment attached to this declaration before removing it.' };
  }
  const edit = unusedDeclarationRemoval(sourceFile, declaration);
  if (!edit) return { edits: [], note: sharedLineNote };
  const { mayElideImport, mayTurnModuleIntoScript } = functionRemovalRisks(declaration, sourceFile);
  // A batch of edits could remove every import.meta use. Without a durable marker, keep these declarations.
  if (mayTurnModuleIntoScript) {
    return { edits: [], note: 'Not applied: removing this import.meta could turn the module into a script.' };
  }
  if (mayElideImport) {
    return {
      edits: [edit],
      omitWhyComment: true,
      requiresReview: true,
      note: 'Removing this function may elide an import or JSX runtime dependency and skip the imported module’s side effects.',
    };
  }
  return { edits: [edit], omitWhyComment: true, note: 'Removes a private function with no references.' };
}

const builders: Record<string, SiteFixBuilder> = {
  'unused-import': removeUnusedImport,
  'unused-local-function': removeUnusedFunction,
  'unused-local-variable': removeUnusedLocal,
};

export default builders;
