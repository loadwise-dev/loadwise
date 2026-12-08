import ts from 'typescript';
import { readComponentBindings } from '../../accessibility/template-file.js';
import type { RawHtmlBinding } from '../../accessibility/template-elements.js';
import { unknownVueBinding } from '../../accessibility/template-binding-scope.js';
import type { FileFinding } from '../types/file-finding.js';
import { checkServerTemplateMarkup, isServerTemplateFile } from './server-template-markup.js';

const ruleId = 'template-raw-html-binding';

function provenSanitizers(scripts: readonly string[]): Set<string> {
  const imported = new Set<string>();
  for (const source of scripts) {
    const script = ts.createSourceFile('component.ts', source, ts.ScriptTarget.Latest, true);
    for (const statement of script.statements) {
      if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
      const clause = statement.importClause;
      if (!clause?.name || clause.isTypeOnly) continue;
      const module = statement.moduleSpecifier.text;
      if (module === 'dompurify' || module === 'isomorphic-dompurify') imported.add(clause.name.text);
    }
  }
  return imported;
}

function isKnownSafe({ expression, scopes }: RawHtmlBinding, sanitizers: ReadonlySet<string>): boolean {
  if (expression === undefined) return false;
  const parsed = ts.createSourceFile('binding.ts', `const value = (${expression});`, ts.ScriptTarget.Latest, true);
  if (parsed.parseDiagnostics?.length) return false;
  const [statement] = parsed.statements;
  if (parsed.statements.length !== 1 || !ts.isVariableStatement(statement)) return false;
  const initializer = statement.declarationList.declarations[0]?.initializer;
  if (!initializer) return false;
  const value = ts.skipOuterExpressions(initializer);
  if (ts.isStringLiteralLike(value)) return true;
  return (
    ts.isCallExpression(value) &&
    value.arguments.length === 1 &&
    ts.isPropertyAccessExpression(value.expression) &&
    value.expression.name.text === 'sanitize' &&
    ts.isIdentifier(value.expression.expression) &&
    isVisibleSanitizer(value.expression.expression.text, sanitizers, scopes)
  );
}

function isVisibleSanitizer(name: string, sanitizers: ReadonlySet<string>, scopes: RawHtmlBinding['scopes']): boolean {
  return sanitizers.has(name) && !scopes.some((names) => names.has(name) || names.has(unknownVueBinding));
}

function checkComponentMarkup(file: string, text: string): { findings: FileFinding[]; skipReason?: string } {
  if (isServerTemplateFile(file)) return { findings: checkServerTemplateMarkup(ruleId, file, text) };
  // A component without a raw HTML token has nothing to review, so an unsupported template
  // preprocessor in it is not a coverage gap.
  const rawHtmlToken = file.toLowerCase().endsWith('.svelte') ? '{@html' : 'v-html';
  if (!text.includes(rawHtmlToken)) return { findings: [] };
  const { bindings, scripts, skipReason } = readComponentBindings(file, text);
  const sanitizers = provenSanitizers(scripts);
  const findings = bindings
    .filter((binding) => !isKnownSafe(binding, sanitizers))
    .map(({ line, column }) => ({
      ruleId,
      line,
      column,
      message:
        'This template binding renders HTML directly. Review the value source and sanitization before rendering it.',
      contextualReason: 'The trust or sanitization of the value could not be established from this component.',
    }));
  return { findings, ...(skipReason && { skipReason }) };
}

export { checkComponentMarkup, ruleId as templateRawHtmlRule };
