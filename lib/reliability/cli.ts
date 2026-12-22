// `loadwise rel ...`: the reliability checker. Source checks run the shared perf engine and report the
// reliability findings; migrations, contracts and polyglot keep their own scanners.

async function main(args: readonly string[]): Promise<number> {
  // Resolve subcommand dependencies only after selecting the command.
  switch (args[0]) {
    case 'migrations':
      return (await import('../performance/migrations/cli.js')).run(args.slice(1));
    case 'contracts':
      return (await import('../performance/contracts/cli.js')).run(args.slice(1));
    case 'polyglot':
      return (await import('../performance/polyglot-command.js')).runPolyglot(args.slice(1), 'reliability');
  }
  const [{ extractBaselineFlags }, { checkCode }, { printResult }, { reliabilityCommand }] = await Promise.all([
    import('../shared/reporting/baseline.js'),
    import('../performance/cli/cli-scan.js'),
    import('../performance/cli/cli-output.js'),
    import('../performance/analysis/source-pillars.js'),
  ]);
  const { args: sourceArgs, ...baselineOptions } = extractBaselineFlags(args);
  return checkCode(sourceArgs, printResult, baselineOptions, reliabilityCommand);
}

export { main };
