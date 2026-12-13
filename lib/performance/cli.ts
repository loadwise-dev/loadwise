import { parseMinImpact } from '../shared/reporting/impact-levels.js';
import { CliUsageError } from '../shared/system/sentry.js';
import { loadSettings } from '../shared/config.js';
import { extractBaselineFlags } from '../shared/reporting/baseline.js';
import type { PolyglotScan } from './polyglot.js';
import { formatImpact } from './cli/impact.js';
import { notifyEditor } from './cli/editor-signal.js';
import { runAgentCommand } from '../shared/agent/agent-init.js';
import { parseCommand, showHelp } from './cli/cli-arguments.js';
import { readEvidenceJson } from './evidence/read-evidence-file.js';
import { printResult } from './cli/cli-output.js';
import { checkCode } from './cli/cli-scan.js';
import { terminalSafe } from '../shared/system/terminal-safe.js';

async function checkPlan(args: readonly string[]): Promise<number> {
  const { values, positionals } = parseCommand(args, { json: { type: 'boolean' } });
  if (values.help)
    return showHelp('Usage: loadwise perf plan <explain.json> [--json]\nInspect an executed query plan.');
  if (positionals.length !== 1) throw new CliUsageError('Pass exactly one executed query plan to plan.');
  const result = (await import('./evidence/plans.js')).inspectPlan(readEvidenceJson(positionals[0], 'Plan'));
  if (values.json) console.log(JSON.stringify(result, null, 2));
  else {
    for (const { path, ruleId, message, ...metrics } of result.findings) {
      console.log(`${path} [${ruleId}] ${message} ${JSON.stringify(metrics)}`);
    }
    console.log(`${result.engine} execution plan, ${result.findings.length} finding(s).`);
  }
  return result.findings.length ? 1 : 0;
}

async function checkTraces(args: readonly string[]): Promise<number> {
  const { values, positionals } = parseCommand(args, {
    json: { type: 'boolean' },
    threshold: { type: 'string', default: '5' },
  });
  if (values.help)
    return showHelp(
      'Usage: loadwise perf traces <trace.json> [--threshold <count>] [--json]\n' +
        'Find repeated sibling database calls in an OTLP, Jaeger, or Zipkin JSON trace. The default threshold is 5.',
    );
  if (positionals.length !== 1) throw new CliUsageError('Pass exactly one JSON trace export to traces.');
  const threshold = Number(values.threshold);
  if (!/^\d+$/.test(values.threshold) || !Number.isSafeInteger(threshold) || threshold < 2) {
    throw new CliUsageError('--threshold must be an integer of at least 2.');
  }
  const document = readEvidenceJson(positionals[0], 'Trace');
  const result = (await import('./evidence/traces.js')).inspectTraces(document, { threshold });
  const { findings, scannedSpans, eligibleDbSpans } = result;
  if (values.json) console.log(JSON.stringify(result, null, 2));
  else {
    for (const finding of findings) {
      console.log(
        `${finding.traceId} parent ${finding.parentSpanId || '(root)'} [${finding.ruleId}] ${finding.message}`,
      );
      const impact = formatImpact(finding.impact);
      if (impact) console.log(`  ${impact}`);
    }
    console.log(
      `${eligibleDbSpans} distinct eligible DB span(s) across ${scannedSpans} input span(s), ${findings.length} finding(s).`,
    );
  }
  return findings.length ? 1 : 0;
}

// `pillar` picks the rule set: `loadwise perf polyglot` or `loadwise rel polyglot`.
async function runPolyglot(
  args: readonly string[],
  pillar: 'performance' | 'reliability' = 'performance',
): Promise<number> {
  const { values, positionals } = parseCommand(args, {
    json: { type: 'boolean' },
    'min-impact': { type: 'string' },
    'loadwise-config': { type: 'string' },
    'include-contextual': { type: 'boolean', default: false },
  });
  if (values.help) {
    const checker = pillar === 'reliability' ? 'rel' : 'perf';
    return showHelp(
      `Usage: loadwise ${checker} polyglot <paths...> [--json] [--include-contextual] [--min-impact <level>] [--loadwise-config <file>]\n` +
        'Check non-JavaScript files or directories. Requires the optional ast-grep binary.',
    );
  }
  parseMinImpact(values['min-impact']);
  if (!positionals.length) throw new CliUsageError('Pass at least one file or directory to polyglot.');
  const settings = loadSettings({ directory: process.cwd(), explicit: values['loadwise-config'] });
  const advisoryEnabled = (ruleId: string) => Boolean(values['include-contextual']) && settings.mayEnableRule(ruleId);
  const result = await (
    await import('./polyglot.js')
  ).checkPolyglot(positionals, pillar, settings.isIgnored, advisoryEnabled);
  // The renderer checks skipped-file arrays for exit status. Successful polyglot JSON retains its numeric zero.
  const printable: Omit<PolyglotScan, 'skippedFiles'> = result;
  if (!values.json) {
    for (const { file, reason } of result.skippedFiles || []) {
      console.error(terminalSafe(`Note: ${file} was skipped (${reason}).`));
    }
  }
  const code = await printResult(printable, { ...values, ignore: [], settings, sourcePillar: pillar });
  notifyEditor(positionals.length === 1 ? positionals[0] : process.cwd());
  return code;
}

async function main(args: readonly string[]): Promise<number> {
  // Resolve subcommand dependencies only after selecting the command.
  switch (args[0]) {
    case 'editor':
      throw new CliUsageError(
        '`loadwise perf editor` was removed. Use the language server, `loadwise lsp`, in your editor.',
      );
    case 'agent':
      return runAgentCommand(args.slice(1));
    case 'migrations':
    case 'contracts':
      console.error(`Note: \`loadwise perf ${args[0]}\` is now \`loadwise rel ${args[0]}\`.`);
      return (await import('../reliability/cli.js')).main(args);
    case 'db':
      return (await import('./db/cli.js')).run(args.slice(1));
    case 'traces':
      return checkTraces(args.slice(1));
    case 'plan':
      return checkPlan(args.slice(1));
    case 'polyglot':
      return runPolyglot(args.slice(1));
  }
  const { args: sourceArgs, ...baselineOptions } = extractBaselineFlags(args);
  return checkCode(sourceArgs, printResult, baselineOptions);
}

export { main, runPolyglot };
