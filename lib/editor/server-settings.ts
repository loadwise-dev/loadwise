// The `loadwise` settings an editor sends for each workspace folder, read defensively because any
// client can send any shape.
import { isRecord } from '../shared/system/is-record.js';
import type { LoadwiseSettings } from './scan-session.js';

const severities = new Set(['default', 'error', 'warning', 'information', 'hint']);
export const defaultSettings: LoadwiseSettings = {
  enabled: true,
  project: '',
  cli: '',
  severity: 'default',
  codeLens: true,
  inlineRecommendations: true,
  useProjectCheckers: false,
};
// Only these change what the checkers report; severity and code lenses only change how it is shown.
const scanSettingNames = ['enabled', 'project', 'cli', 'useProjectCheckers'] as const;

export function settingsFrom(value: unknown): Partial<LoadwiseSettings> {
  const section = isRecord(value) && isRecord(value.loadwise) ? value.loadwise : value;
  if (!isRecord(section)) return {};
  const settings: Partial<LoadwiseSettings> = {};
  if (typeof section.enabled === 'boolean') settings.enabled = section.enabled;
  if (typeof section.project === 'string') settings.project = section.project;
  if (typeof section.cli === 'string') settings.cli = section.cli;
  if (typeof section.severity === 'string' && severities.has(section.severity)) settings.severity = section.severity;
  if (typeof section.codeLens === 'boolean') settings.codeLens = section.codeLens;
  if (typeof section.tabAutofix === 'boolean') settings.tabAutofix = section.tabAutofix;
  if (typeof section.inlineRecommendations === 'boolean')
    settings.inlineRecommendations = section.inlineRecommendations;
  if (typeof section.useProjectCheckers === 'boolean') settings.useProjectCheckers = section.useProjectCheckers;
  return settings;
}

export function scanSettingsKey(settings: LoadwiseSettings): string {
  return JSON.stringify(scanSettingNames.map((name) => settings[name]));
}
