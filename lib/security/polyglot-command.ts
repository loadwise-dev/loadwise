// `loadwise sec polyglot`: only the named files.
import { parseArgs } from 'node:util';
import { loadSettings } from '../shared/config.js';
import { resolveFormat } from '../shared/formats/index.js';
import { parseMinImpact } from '../shared/reporting/impact-levels.js';
import { exitCodeWithSkips } from '../shared/reporting/exit-code-with-skips.js';
import { printResult } from '../shared/reporting/source-report.js';
import { contractRules } from '../shared/rules/security/rule-ids.js';
import { specializedUsage } from '../shared/usage/security.js';
import { checkSecurityPolyglot } from './polyglot.js';
import type { SourceReportResult } from '../shared/types/source-report.js';

async function runSecurityPolyglot(args: readonly string[]): Promise<number> {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      json: { type: 'boolean' },
      format: { type: 'string' },
      'min-impact': { type: 'string' },
      'include-contextual': { type: 'boolean', default: false },
      'loadwise-config': { type: 'string' },
    },
  });
  if (values.help) {
    console.log(specializedUsage('polyglot'));
    return 0;
  }
  resolveFormat(values);
  parseMinImpact(values['min-impact']);
  if (!positionals.length) throw new Error('Pass at least one file or directory to polyglot.');
  const directory = process.cwd();
  const settings = loadSettings({ directory, explicit: values['loadwise-config'] });
  const result = await checkSecurityPolyglot(positionals, settings.isIgnored, settings.isRuleOffEverywhere);
  const printable: SourceReportResult = {
    scannedFiles: result.scannedFiles,
    findings: result.findings,
    // ast-grep's scan keeps a numeric zero where it skipped nothing.
    ...(result.skippedFiles ? { skippedFiles: result.skippedFiles } : {}),
  };
  const code = printResult(printable, { ...values, ignore: [], settings, projectDirectory: directory }, contractRules);
  return exitCodeWithSkips(printable, code);
}

export { runSecurityPolyglot };
