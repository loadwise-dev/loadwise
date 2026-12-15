// Azure Pipelines checks for `azure-pipelines.yml` and `.azure-pipelines/*.yml`: commit messages and
// branch names that a `$(...)` macro or `${{ }}` template expression pastes into script text.
import type { YAMLMap } from 'yaml';
import type { FileFinding } from '../types/file-finding.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { listItemMaps, mapNode, parseCiDocuments, sortFindings, stringNode } from './ci-shared.js';
import type { Report } from './ci-shared.js';

const azurePipelinesPath = /(?:^|\/)(?:azure-pipelines\.ya?ml|\.azure-pipelines\/[^/]+\.ya?ml)$/i;
// Macros are replaced in the script text before the task starts, so the value becomes code.
const untrustedMacro =
  /\$\((Build\.SourceVersion(?:Message|Author)|Build\.SourceBranch(?:Name)?|System\.PullRequest\.SourceBranch(?:Name)?)\)/gi;
// Stops at the next `${{`, so an unterminated expression cannot make the scan quadratic.
const expression = /\$\{\{((?:[^}$]|\}(?!\})|\$(?!\{\{))*)\}\}/g;
// Only the branch variables exist when templates are expanded; a function call such as eq()
// expands to a boolean instead of the branch name.
const untrustedTemplateVariable = /^\s*variables\[\s*'(Build\.SourceBranch(?:Name)?)'\s*\]\s*$/i;
const scriptStepKeys = ['script', 'bash', 'powershell', 'pwsh'];
// Shell and inline-script tasks, with the input that holds the script.
const scriptTaskInputs: Record<string, string[]> = {
  azurecli: ['inlinescript'],
  azurepowershell: ['inline'],
  bash: ['script'],
  cmdline: ['script'],
  powershell: ['script'],
  pythonscript: ['script'],
};

function isAzurePipelinesFile(file: string): boolean {
  return azurePipelinesPath.test(normalizeSlashes(file));
}

function taskScripts(step: YAMLMap): unknown[] {
  const task = stringNode(step.get('task', true))?.value.split('@')[0].trim().toLowerCase();
  const inputNames = task && Object.hasOwn(scriptTaskInputs, task) ? scriptTaskInputs[task] : undefined;
  const inputs = mapNode(step.get('inputs', true));
  if (!inputNames || !inputs) return [];
  return inputs.items
    .filter(({ key }) => inputNames.includes(String(stringNode(key)?.value).toLowerCase()))
    .map(({ value }) => value);
}

function scriptsOf(step: YAMLMap): unknown[] {
  if (step.has('task')) return taskScripts(step);
  return scriptStepKeys.map((key) => step.get(key, true));
}

function report(reportAt: Report, offset: number, variable: string, form: string): void {
  reportAt(
    'azure-pipelines-script-injection',
    offset,
    `\`${form}\` pastes ${variable}, text the commit or branch author controls, into the script before it runs, so the author can inject commands. Map it to an environment variable with \`env:\` and read that variable instead.`,
  );
}

function reportScript(node: unknown, text: string, reportAt: Report): void {
  const script = stringNode(node);
  if (!script?.range) return;
  // Macros and expressions sit on one source line, so the raw scalar text keeps their positions.
  const [start, end] = script.range;
  const source = text.slice(start, end);
  for (const match of source.matchAll(untrustedMacro)) report(reportAt, start + match.index, match[1], match[0]);
  for (const match of source.matchAll(expression)) {
    const variable = untrustedTemplateVariable.exec(match[1]);
    if (variable) report(reportAt, start + match.index, variable[1], match[0]);
  }
}

function checkAzurePipelines(file: string, text: string): FileFinding[] {
  if (!isAzurePipelinesFile(file)) return [];
  const parsed = parseCiDocuments(text);
  if (!parsed) return [];
  for (const step of parsed.roots.flatMap(listItemMaps)) {
    for (const script of scriptsOf(step)) reportScript(script, text, parsed.report);
  }
  return sortFindings(parsed.findings);
}

export { checkAzurePipelines, isAzurePipelinesFile };
