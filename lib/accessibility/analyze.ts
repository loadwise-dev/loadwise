// The accessibility analyzer of the shared source pass: JSX and inline Angular templates in program files. Markup files
// outside the program (.html, .vue, .svelte) are read by template-file.ts.
import type { SourceFile } from 'typescript';
import { isVendoredMinified } from '../shared/analysis/execution-context.js';
import { testPathKindInProject } from '../shared/test-paths.js';
import { relativeToProject, reviewedReason, reviewMarkers } from '../performance/analysis/review-context.js';
import type { Finding, ProgramAdapter, RulePolicy } from '../shared/types.js';
import { jsxDocument } from './jsx-elements.js';
import { inlineAngularTemplates } from './angular-inline.js';
import { frameSpreadFindings } from './frame-spread-analysis.js';
import { contextualizeFrameViewports } from './frame-viewport.js';
import { checkMarkup } from './rules.js';

const jsxExtension = /\.[jt]sx$/i;
// TypeScript parses every JavaScript file with JSX enabled, so React projects may keep components in `.js` files.
const javaScriptExtension = /\.[cm]?js$/i;

// The text test keeps JavaScript files without any closing tag from paying for a JSX walk.
function mayHoldJsx(sourceFile: SourceFile): boolean {
  if (jsxExtension.test(sourceFile.fileName)) return true;
  const { text } = sourceFile;
  return javaScriptExtension.test(sourceFile.fileName) && (text.includes('</') || text.includes('/>'));
}

function analyzeFile(program: ProgramAdapter, sourceFile: SourceFile, policy?: RulePolicy): Finding[] {
  if (
    sourceFile.isDeclarationFile ||
    isVendoredMinified(sourceFile.fileName) ||
    testPathKindInProject(sourceFile.fileName)
  )
    return [];
  const hasJsx = mayHoldJsx(sourceFile);
  const hasAngularComponent = sourceFile.text.includes('@angular/core') && sourceFile.text.includes('template');
  if (!hasJsx && !hasAngularComponent) return [];
  const file = relativeToProject(sourceFile.fileName).split('\\').join('/');
  const documents = [
    ...(hasJsx ? [jsxDocument(sourceFile, file, program.getTypeChecker(), policy?.accessibility?.components)] : []),
    ...(hasAngularComponent ? inlineAngularTemplates(sourceFile, file, program.getTypeChecker()) : []),
  ];
  const findings = documents.flatMap((document) => checkMarkup(document));
  // Markup references are always within this document. Frame witnesses added later may cross files.
  for (const finding of findings) {
    if (Array.isArray(finding.related))
      finding.related = finding.related.map((location) => ({ ...location, file: sourceFile.fileName }));
  }
  if (hasJsx) {
    contextualizeFrameViewports(findings, sourceFile, program);
    findings.push(...frameSpreadFindings(program, sourceFile));
  }
  const hasReviewComments = reviewMarkers.some((marker) => sourceFile.text.includes(marker));
  return findings.map((finding) => {
    const reason = hasReviewComments ? reviewedReason(sourceFile, (finding.line ?? 1) - 1, finding.ruleId) : undefined;
    return { ...finding, file: sourceFile.fileName, ...(reason && { contextualReason: reason }) };
  });
}

export { analyzeFile };
