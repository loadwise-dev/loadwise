import { CliUsageError } from '../shared/system/sentry.js';
import { extractBaselineFlags } from '../shared/reporting/baseline.js';
import { runAgentCommand } from '../shared/agent/agent-init.js';
import { checkPlan, checkTraces } from './evidence/commands.js';
import { printResult } from './cli/cli-output.js';
import { checkCode } from './cli/cli-scan.js';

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
      return (await import('./polyglot-command.js')).runPolyglot(args.slice(1));
  }
  const { args: sourceArgs, ...baselineOptions } = extractBaselineFlags(args);
  return checkCode(sourceArgs, printResult, baselineOptions);
}

export { main };
