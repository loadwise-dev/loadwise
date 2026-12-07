// The JS engine's side of the Vue and Svelte script blocks: their virtual scripts count toward neither the scanned
// files nor the unresolved packages, since the markup pass counts the component, and a script that does not parse
// skips only that component's script blocks.
import ts from 'typescript';
import type { Program, SourceFile } from 'typescript';
import {
  componentOfScript,
  recordSkippedComponent,
  toComponentFinding,
} from '../../shared/analysis/component-scripts.js';
import { relativeToWorkingDirectory } from '../../shared/system/posix-path.js';
import type { Finding, SkippedFile } from '../../shared/types.js';

/**
 * Adds the findings of a component's virtual script to `findings`, moved to the component. False for any other
 * source, which the caller analyzes as usual.
 */
function addComponentScriptFindings(
  findings: Finding[],
  program: Program,
  source: SourceFile,
  skippedFiles: SkippedFile[] | undefined,
  analyze: (file: string) => Finding[],
): boolean {
  const component = componentOfScript(source.fileName);
  if (component === undefined) return false;
  const file = relativeToWorkingDirectory(component);
  const [syntaxError] = program.getSyntacticDiagnostics(source);
  if (syntaxError) {
    const { line, character } = source.getLineAndCharacterOfPosition(syntaxError.start ?? 0);
    const message = ts.flattenDiagnosticMessageText(syntaxError.messageText, '\n');
    recordSkippedComponent(skippedFiles, component, `${file}(${line + 1},${character + 1}): ${message}`);
    return true;
  }
  for (const finding of analyze(file)) findings.push(toComponentFinding(finding, source.fileName));
  return true;
}

export { addComponentScriptFindings };
