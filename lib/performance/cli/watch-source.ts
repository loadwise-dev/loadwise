// `perf --watch`, `rel --watch` and `a11y --watch`: one incremental Program re-analysed after every edit or
// settings change, printed like the one-shot report of the invoked checker.
import path from 'node:path';
import { configFileName, loadSourceSettings } from '../../shared/config.js';
import { resolveFormat } from '../../shared/formats/index.js';
import { withReviewFixes } from '../../shared/fix/review-fix-mode.js';
import { isEditorScan } from '../../shared/system/environment.js';
import { terminalSafe } from '../../shared/system/terminal-safe.js';
import { takePillar } from '../analysis/source-pillars.js';
import { errorMessage } from '../../shared/cli-arguments.js';
import { appendPrismaSchemaFindings } from './prisma-schema-findings.js';
import { printWatchReport, watchSecurity } from './watch-security.js';
import type { EngineCommand } from '../analysis/source-pillars.js';
import type { SourceAnalyzer } from '../types/source-analyzer.js';
import type { PerformanceScanResult, PolicySource, ScanValues } from './cli-types.js';

interface WatchedChecker {
  pillar: EngineCommand;
  analyzers: SourceAnalyzer[];
}

function selectWatchFindings(
  result: Pick<PerformanceScanResult, 'findings'>,
  project: string,
  pillar: EngineCommand,
  allCheckers: boolean,
): void {
  if (allCheckers || pillar.command === 'perf') appendPrismaSchemaFindings(result, [project]);
  if (!allCheckers) result.findings = takePillar(result.findings, pillar.jsonKey);
}

async function watchSource(
  values: ScanValues,
  { pillar, analyzers }: WatchedChecker,
  policyFilename: string | undefined,
  policyForSettings: (settings: ScanValues['settings']) => ReturnType<PolicySource['read']>,
  initialPolicy: ReturnType<PolicySource['read']>,
): Promise<number> {
  const { watchProject } = await import('./watch.js');
  let current = { settings: values.settings, policy: initialPolicy };
  const settingsFilename = current.settings.filename ?? path.join(values.projectDirectory, configFileName);
  const requiredSettings = settingsFilename === policyFilename ? settingsFilename : values['loadwise-config'];
  const logError = (error: unknown) => {
    const message = typeof error === 'object' && error !== null && 'message' in error ? error.message : error;
    // The editor must distinguish an unusable refresh from ordinary stderr coverage notes.
    if (process.env.LOADWISE_EDITOR_WATCH_EVENTS === '1' && values.json) {
      console.log(JSON.stringify({ watchError: terminalSafe(String(message)) }));
    } else {
      console.error(typeof message === 'string' ? terminalSafe(message) : message);
    }
  };
  const { securityAnalyzer, policyForSettings: watchPolicy } = watchSecurity(values, policyForSettings);
  // The editor shows every checker's findings from one watch; a terminal watch shows the invoked checker's.
  const allCheckers = isEditorScan();
  const watcher = withReviewFixes(resolveFormat(values) !== 'text', () =>
    watchProject(values.project ?? '.', {
      securityAnalyzer,
      analyzers: allCheckers ? undefined : analyzers,
      policySource: {
        filename: policyFilename,
        settingsFilename,
        read() {
          let candidateSettings: ScanValues['settings'] | undefined;
          try {
            candidateSettings = loadSourceSettings(
              { ignore: values.ignore, 'loadwise-config': requiredSettings },
              values.projectDirectory,
            );
            const policy = watchPolicy(candidateSettings);
            current = { settings: candidateSettings, policy };
            return policy;
          } catch (error) {
            // Keep the existing error behavior for the original query-policy inputs.
            if (settingsFilename === policyFilename || (values.policy !== undefined && candidateSettings)) throw error;
            console.error('Keeping previous watch settings: ' + terminalSafe(errorMessage(error)));
            return values.policy === undefined ? current.policy : watchPolicy(current.settings);
          }
        },
      },
      onResult(result, securityResult) {
        selectWatchFindings(result, values.project ?? '.', pillar, allCheckers);
        void printWatchReport(result, securityResult, { ...values, settings: current.settings }).catch(logError);
      },
      onError: logError,
    }),
  );
  const closeWatcher = () => {
    watcher.close();
  };
  process.once('SIGINT', closeWatcher);
  process.once('SIGTERM', closeWatcher);
  return 0;
}

export { selectWatchFindings, watchSource };
