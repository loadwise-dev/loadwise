import { formatImpact } from '../../shared/reporting/impact-text.js';
import { parseCommand, showHelp } from '../../shared/cli-arguments.js';
import { CliUsageError } from '../../shared/system/sentry.js';
import { readEvidenceJson } from './read-evidence-file.js';

export async function checkPlan(args: readonly string[]): Promise<number> {
  const { values, positionals } = parseCommand(args, { json: { type: 'boolean' } });
  if (values.help)
    return showHelp('Usage: loadwise perf plan <explain.json> [--json]\nInspect an executed query plan.');
  if (positionals.length !== 1) throw new CliUsageError('Pass exactly one executed query plan to plan.');
  const result = (await import('./plans.js')).inspectPlan(readEvidenceJson(positionals[0], 'Plan'));
  if (values.json) console.log(JSON.stringify(result, null, 2));
  else {
    for (const { path, ruleId, message, ...metrics } of result.findings) {
      console.log(`${path} [${ruleId}] ${message} ${JSON.stringify(metrics)}`);
    }
    console.log(`${result.engine} execution plan, ${result.findings.length} finding(s).`);
  }
  return result.findings.length ? 1 : 0;
}

export async function checkTraces(args: readonly string[]): Promise<number> {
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
  const result = (await import('./traces.js')).inspectTraces(document, { threshold });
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
