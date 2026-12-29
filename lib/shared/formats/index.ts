// Output formats shared by `loadwise check`, `loadwise perf` and `loadwise maint`. Text and json
// are printed by each checker; the others are built from the same report objects json prints.
import type { OutputFormat, ReportEntry } from '../types/report-formats.js';
import { formatCheckstyle, formatGitlab, formatJunit } from './ci-consumers.js';
import { formatCompact, formatGrouped, formatHtml, formatMarkdown } from './readable.js';
import { formatSarif } from './sarif.js';
import { formatGithub } from './github.js';
import { formatEditor } from './editor.js';

type RenderedFormat = Exclude<OutputFormat, 'text' | 'json'>;
type FormatRenderer = (entries: readonly ReportEntry[]) => string;

const formatNames: readonly OutputFormat[] = ['text', 'json', 'sarif', 'github'];
const combinedFormatNames: readonly OutputFormat[] = [
  ...formatNames,
  'gitlab',
  'junit',
  'checkstyle',
  'markdown',
  'html',
  'compact',
  'grouped',
  'editor',
];
const renderers: Record<RenderedFormat, FormatRenderer> = {
  sarif: formatSarif,
  github: formatGithub,
  gitlab: formatGitlab,
  junit: formatJunit,
  checkstyle: formatCheckstyle,
  markdown: formatMarkdown,
  html: formatHtml,
  compact: formatCompact,
  grouped: formatGrouped,
  editor: formatEditor,
};

// --json is an alias of --format json.
function isOutputFormat(value: string, allowed: readonly OutputFormat[]): value is OutputFormat {
  return allowed.some((name) => name === value);
}

function isRenderedFormat(value: string): value is RenderedFormat {
  return Object.hasOwn(renderers, value);
}

function resolveFormat({ format, json }: { format?: string; json?: boolean }, combined = false): OutputFormat {
  const allowed = combined ? combinedFormatNames : formatNames;
  if (format !== undefined && !isOutputFormat(format, allowed)) {
    throw new Error(`--format must be ${allowed.join(', ')}.`);
  }
  if (json && format !== undefined && format !== 'json')
    throw new Error('--json cannot be combined with --format ' + format + '.');
  return format ?? (json ? 'json' : 'text');
}

// entries: [{ pillar: 'performance' | 'maintainability', root, report }]
function renderReports(format: string, entries: readonly ReportEntry[]): string {
  if (!isRenderedFormat(format)) throw new Error(`No renderer for the ${format} format.`);
  return renderers[format](entries);
}

export { resolveFormat, renderReports };
