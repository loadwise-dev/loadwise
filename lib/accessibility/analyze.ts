// The accessibility analyzer of the shared source pass: JSX and inline Angular templates in program files. Markup files
// outside the program (.html, .vue, .svelte) are read by template-file.ts.
import type { SourceFile } from 'typescript';
import { isVendoredMinified, testPathKindInProject } from '../shared/analysis/execution-context.js';
import { relativeToProject, reviewedReason, reviewMarkers } from '../performance/analysis/review-context.js';
import type { Finding, ProgramAdapter } from '../shared/types.js';
import { jsxDocument } from './jsx-elements.js';
import { inlineAngularTemplates } from './angular-inline.js';
import { frameSpreadFindings } from './frame-spread-analysis.js';
import { contextualizeFrameViewports } from './frame-viewport.js';
import { checkMarkup } from './rules.js';

function analyzeFile(program: ProgramAdapter, sourceFile: SourceFile): Finding[] {
  if (
    sourceFile.isDeclarationFile ||
    isVendoredMinified(sourceFile.fileName) ||
    testPathKindInProject(sourceFile.fileName)
  )
    return [];
  const hasJsx = /\.[jt]sx$/i.test(sourceFile.fileName);
  const hasAngularComponent = sourceFile.text.includes('@angular/core') && sourceFile.text.includes('template');
  if (!hasJsx && !hasAngularComponent) return [];
  const file = relativeToProject(sourceFile.fileName).split('\\').join('/');
  const documents = [
    ...(hasJsx ? [jsxDocument(sourceFile, file, program.getTypeChecker())] : []),
    ...(hasAngularComponent ? inlineAngularTemplates(sourceFile, file, program.getTypeChecker()) : []),
  ];
  const findings = documents.flatMap((document) => checkMarkup(document));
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
