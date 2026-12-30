// `loadwise check --watch`: the check runs again after every change, in a process of its own.
import type { parseCheckArgs } from './check-args.js';
import { resolveBaselineFile } from './reporting/baseline.js';
import { watchCheck } from './check-watch.js';
import { watchConfig } from './watch-config.js';

async function runWatchedCheck(args: readonly string[], options: ReturnType<typeof parseCheckArgs>): Promise<number> {
  const { values, format, directory } = options;
  const endOfOptions = args.indexOf('--');
  const scanArgs = args.filter(
    (argument, index) => argument !== '--watch' || (endOfOptions !== -1 && index > endOfOptions),
  );
  const settings = watchConfig(directory, values.config);
  const mayUseCoveringConfig =
    !values.workspace.length &&
    ((values.only === undefined && values.skip === undefined) || options.selected.some(({ name }) => name !== 'maint'));
  const { baseline } = options.baselineOptions;
  return watchCheck({
    args: scanArgs,
    directory,
    format: format === 'json' || format === 'editor' ? format : 'text',
    dependencyFiles: baseline ? [...settings.files, resolveBaselineFile(baseline, directory)] : settings.files,
    inheritedConfigFiles: mayUseCoveringConfig ? settings.dependenciesForCheck : settings.dependencies,
  });
}

export { runWatchedCheck };
