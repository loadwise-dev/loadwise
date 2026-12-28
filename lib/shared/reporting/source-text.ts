import type { Finding } from '../types.js';
import { hiddenFindingsLine, printFindingSections } from './needs-review.js';
import { printFindings } from './finding-text.js';

type PrintLine = (line: string) => void;

/** The result a polyglot check prints. */
interface SourceReport {
  scannedFiles: number;
  findings: Finding[];
  contextualFindingCount?: number;
}

function printFullReport(result: SourceReport, includeContextual: boolean, print: PrintLine): void {
  printFindingSections(result.findings, includeContextual, (shown) => printFindings(shown, undefined, print), print);
  print(`${result.scannedFiles} file(s) checked, ${result.findings.length} finding(s).`);
  if (result.contextualFindingCount && !includeContextual) {
    print(hiddenFindingsLine(result.contextualFindingCount, { triage: true }));
  }
}

export { printFullReport };
