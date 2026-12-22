// `loadwise sec polyglot`, and `sec dockerfile` where Node runs it: only the named files.
import { parseArgs } from 'node:util';
import { loadSettings } from '../shared/config.js';
import { resolveFormat } from '../shared/formats/index.js';
import { parseMinImpact } from '../shared/reporting/impact-levels.js';
import { exitCodeWithSkips } from '../shared/reporting/exit-code-with-skips.js';
import * as report from '../shared/reporting/source-report.js';
import { contractRules } from '../shared/rules/security/rule-ids.js';
import { specializedUsage } from '../shared/usage/security.js';
import { checkSecurityPolyglot } from './polyglot.js';
import type { ScanResult } from '../shared/types.js';
import type { LoadwiseSettings } from '../shared/types/settings.js';
import type { SourceReportPillar, SourceReportResult } from '../shared/types/source-report.js';

// ast-grep's scan keeps a numeric zero where it skipped nothing.
type NamedFileScan = Pick<ScanResult, 'scannedFiles' | 'findings'> & { skippedFiles?: ScanResult['skippedFiles'] | 0 };

async function runSpecializedFiles(
  command: 'polyglot' | 'dockerfile',
  args: readonly string[],
  pillar: SourceReportPillar,
  scan: (positionals: string[], settings: LoadwiseSettings, directory: string) => Promise<NamedFileScan>,
): Promise<number> {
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
    console.log(specializedUsage(command));
    return 0;
  }
  resolveFormat(values);
  parseMinImpact(values['min-impact']);
  if (!positionals.length)
    throw new Error(
      command === 'dockerfile' ? 'Pass at least one Dockerfile.' : 'Pass at least one file or directory to polyglot.',
    );
  const directory = process.cwd();
  const settings = loadSettings({ directory, explicit: values['loadwise-config'] });
  const result = await scan(positionals, settings, directory);
  const printable: SourceReportResult = {
    scannedFiles: result.scannedFiles,
    findings: result.findings,
    ...(result.skippedFiles ? { skippedFiles: result.skippedFiles } : {}),
  };
  const code = await report.printResult(
    printable,
    { ...values, ignore: [], settings, projectDirectory: directory },
    pillar,
  );
  return exitCodeWithSkips(printable, code);
}

const scanPolyglotFiles = (positionals: string[], settings: LoadwiseSettings) =>
  checkSecurityPolyglot(positionals, settings.isIgnored, settings.isRuleOffEverywhere);

// No security rule has a site fix for these languages, so the report needs no fix builders.
function runSecurityPolyglot(args: readonly string[]): Promise<number> {
  return runSpecializedFiles('polyglot', args, { command: 'sec', contractRules }, scanPolyglotFiles);
}

export { runSecurityPolyglot, runSpecializedFiles, scanPolyglotFiles };
