// `loadwise check --watch`: the check runs again after every change, in a process of its own.
import path from 'node:path';
import type { parseCheckArgs } from './check-args.js';
import { configFileName, loadConfig } from './config.js';
import { resolveBaselineFile } from './reporting/baseline.js';
import { watchCheck } from './check-watch.js';

async function runWatchedCheck(args: readonly string[], options: ReturnType<typeof parseCheckArgs>): Promise<number> {
  const { values, format, directory } = options;
  const endOfOptions = args.indexOf('--');
  const scanArgs = args.filter(
    (argument, index) => argument !== '--watch' || (endOfOptions !== -1 && index > endOfOptions),
  );
  const inputFiles = [
    options.settings.filename ?? path.join(directory, configFileName),
    options.baselineOptions.baseline && resolveBaselineFile(options.baselineOptions.baseline, directory),
  ];
  let validInheritedFiles: readonly string[] = [];
  return watchCheck({
    args: scanArgs,
    directory,
    format: format === 'json' || format === 'editor' ? format : 'text',
    dependencyFiles: inputFiles.filter((item): item is string => typeof item === 'string'),
    inheritedConfigFiles: () => {
      const attempted: string[] = [];
      try {
        loadConfig({ directory, explicit: values.config, onParent: (filename) => attempted.push(filename) });
        validInheritedFiles = attempted;
        return attempted;
      } catch {
        // Preserve the last valid chain and keep watching new parents so their repair triggers a scan.
        return [...validInheritedFiles, ...attempted];
      }
    },
  });
}

export { runWatchedCheck };
