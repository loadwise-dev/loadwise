import path from 'node:path';

const jobsBlock = /^jobs:\s*(?:#.*)?$/;
const stepsBlock = /^steps:\s*(?:#.*)?$/;
const jobBlock = /^[\w-]+:\s*(?:#.*)?$/;
const runKey = /^run:\s+(\S.*)$/;
const literalBlock = /^\|[+-]?\s*(?:#.*)?$/;
const workflowDefaults = /^(?:['"]?defaults['"]?|<<)\s*:/;
const stepOverrides = /^(?:['"]?(?:working-directory|shell|uses)['"]?|<<)\s*:/;
const nodeCommand = /^node +([\w./='"@:-]+(?: +[\w./='"@:-]+)*)(?: +&)?(?: +#.*)?$/;
const preloadFlags = new Set(['-r', '--require', '--import', '--loader', '--experimental-loader', '--env-file']);
const runtimeFlags = new Set([
  '--experimental-strip-types',
  '--experimental-transform-types',
  '--no-warnings',
  '--enable-source-maps',
  '--trace-warnings',
  '--test',
]);
const sourceExtension = /\.[cm]?[jt]sx?$/;

interface WorkflowLine {
  indentation: number;
  text: string;
}

interface WorkflowBlock {
  indentation: number;
  header: string;
  children: WorkflowLine[];
}

// Only the workflow's block structure is needed. A block is one header followed by its indented
// children.
function* directBlocks(lines: readonly WorkflowLine[]): Generator<WorkflowBlock> {
  if (!lines.length) return;
  const indentation = lines.reduce((minimum, line) => Math.min(minimum, line.indentation), lines[0].indentation);
  for (let start = 0; start < lines.length;) {
    let end = start + 1;
    while (end < lines.length && lines[end].indentation > indentation) end++;
    yield { indentation, header: lines[start].text, children: lines.slice(start + 1, end) };
    start = end;
  }
}

function nodeScript(command: string): string | undefined {
  const args = nodeCommand.exec(command)?.[1].split(/ +/);
  if (!args) return;
  for (let index = 0; index < args.length; index++) {
    const token = args[index];
    if (token === '--') return args[index + 1];
    if (runtimeFlags.has(token)) continue;
    if (preloadFlags.has(token)) {
      index++;
      continue;
    }
    if (token.includes('=') && preloadFlags.has(token.split('=')[0])) continue;
    // In particular, -e and -p run expressions. A later filename is just an argument.
    if (token.startsWith('-')) return;
    return token;
  }
}

function literalNodePath(step: WorkflowBlock): string | undefined {
  const firstField = { indentation: step.indentation + 2, text: step.header.slice(2) };
  const fields = [...directBlocks([firstField, ...step.children])];
  if (fields.some(({ header }) => stepOverrides.test(header))) return;
  const [run, extraRun] = fields.filter(({ header }) => runKey.test(header));
  if (!run || extraRun) return;
  const runMatch = runKey.exec(run.header);
  if (!runMatch) return;
  const value = runMatch[1];
  // Ignore compound shell scripts, folded YAML and expressions rather than guessing which file
  // runs.
  const command = literalBlock.test(value) && run.children.length === 1 ? run.children[0].text : undefined;
  if (!command && run.children.length) return;
  const script = nodeScript(command ?? value);
  const target = script?.replace(/^(['"])(.*)\1$/, '$2');
  if (!target || target.startsWith('-') || !sourceExtension.test(target)) return;
  const relative = path.posix.normalize(target);
  if (!path.posix.isAbsolute(relative) && !relative.startsWith('../')) return relative;
}

function* workflowNodeEntries(text: string): Generator<string> {
  if (!text) return;
  const lines: WorkflowLine[] = [];
  for (const line of text.split(/\r?\n/)) {
    const matched = /^( *)([^ \t#].*)$/.exec(line);
    if (matched) lines.push({ indentation: matched[1].length, text: matched[2].trimEnd() });
  }
  const workflow = [...directBlocks(lines)];
  if (workflow.some(({ header }) => workflowDefaults.test(header))) return;
  const jobs = workflow.find(({ header }) => jobsBlock.test(header));
  if (!jobs) return;
  for (const job of directBlocks(jobs.children)) {
    if (!jobBlock.test(job.header)) continue;
    const settings = [...directBlocks(job.children)];
    if (settings.some(({ header }) => workflowDefaults.test(header))) continue;
    const steps = settings.find(({ header }) => stepsBlock.test(header));
    if (!steps) continue;
    for (const step of directBlocks(steps.children)) {
      if (!step.header.startsWith('- ')) continue;
      const entry = literalNodePath(step);
      if (entry) yield entry;
    }
  }
}

export { workflowNodeEntries };
