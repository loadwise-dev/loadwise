// The query policy a source check reads: an explicit --policy file, else the "performance" section of the config.
import path from 'node:path';
import { loadConfig } from './config.js';
import { loadQueryPolicy, validateQueryPolicy } from './query-policy.js';
import { errorMessage } from './system/error-code.js';
import type { PerformancePolicy } from '../performance/types/performance-policy.js';
import type { ScanSettings } from '../performance/types/source-scan-values.js';

/** Where a scan reads its policy from, and how to read it again in watch mode. */
interface PolicySource {
  filename: string | undefined;
  read(): PerformancePolicy | undefined;
}

// The "performance" section of loadwise.config.json holds the query policy.
function configPolicySource(filename: string): PolicySource {
  return {
    filename,
    read() {
      try {
        return validateQueryPolicy(loadConfig({ directory: process.cwd(), explicit: filename })?.config.performance);
      } catch (error) {
        throw new Error('Cannot load the "performance" section of ' + filename + ': ' + errorMessage(error));
      }
    },
  };
}

// The explicit --policy file wins, then the "performance" section of loadwise.config.json.
function sourcePolicy(explicit: string | undefined, settings: ScanSettings): PolicySource {
  if (explicit === undefined && settings.performance && settings.filename !== undefined) {
    return configPolicySource(settings.filename);
  }
  const filename = explicit === undefined ? undefined : path.resolve(explicit);
  return {
    filename,
    read() {
      if (filename === undefined) return;
      try {
        return loadQueryPolicy(filename);
      } catch (error) {
        throw new Error('Cannot load query policy ' + filename + ': ' + errorMessage(error));
      }
    },
  };
}

export { sourcePolicy };
