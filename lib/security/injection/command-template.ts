// `command-injection` for the execa and zx `$` templates. Both pass each interpolated value as one
// quoted argument, so a value only reaches a shell parser as the script after `sh -c`
// (`` $`sh -c ${script}` ``), or, in execa, once the `shell` option joins the arguments into one
// command line.
import { ts } from '../../performance/engine/compiler.js';
import { importedFrom } from '../bindings.js';
import { commandFlags, reportShellInput, shellEnabled, shellPrograms } from './command.js';
import type { Expression, TaggedTemplateExpression, TemplateLiteral } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

const execaTags = new Set(['$', 'execa', 'execaSync']);
const zxModules = new Set(['zx', 'zx/core']);

// `library` runs the template; `options` are the objects bound with `$(options)`.
type Runner = { library: 'execa' | 'zx'; options: Expression[] };
// One argument of the command: its literal text and the values interpolated into it.
type Token = { text: string; values: Expression[] };

function runnerFor(module: string, exported: string | undefined): Runner | undefined {
  if (module === 'execa' && exported !== undefined && execaTags.has(exported)) return { library: 'execa', options: [] };
  if (zxModules.has(module) && exported === '$') return { library: 'zx', options: [] };
}

// The library behind a tag: `$`, `execa`, `zx.$`, `$.sync` or `$(options)`.
function runnerOf(tag: Expression, context: SecurityRuleContext): Runner | undefined {
  const node = ts.skipOuterExpressions(tag);
  if (ts.isCallExpression(node)) {
    const runner = node.arguments.length === 1 ? runnerOf(node.expression, context) : undefined;
    return runner && { ...runner, options: [...runner.options, node.arguments[0]] };
  }
  if (ts.isPropertyAccessExpression(node)) {
    if (node.name.text === 'sync') return runnerOf(node.expression, context);
    const owner = ts.isIdentifier(node.expression) ? importedFrom(node.expression, context.checker) : undefined;
    return owner?.exported === '*' ? runnerFor(owner.module, node.name.text) : undefined;
  }
  const binding = ts.isIdentifier(node) ? importedFrom(node, context.checker) : undefined;
  return binding && runnerFor(binding.module, binding.exported);
}

// The arguments the template splits into at whitespace; a value next to text joins its argument.
function templateTokens(template: TemplateLiteral): Token[] {
  const tokens: Token[] = [];
  let current: Token | undefined;
  const addText = (text: string) =>
    text.split(/\s+/).forEach((chunk, index) => {
      if (index > 0) current = undefined;
      if (!chunk) return;
      current ??= tokens[tokens.push({ text: '', values: [] }) - 1];
      current.text += chunk;
    });
  if (ts.isNoSubstitutionTemplateLiteral(template)) {
    addText(template.text);
    return tokens;
  }
  addText(template.head.text);
  for (const span of template.templateSpans) {
    current ??= tokens[tokens.push({ text: '', values: [] }) - 1];
    current.values.push(span.expression);
    addText(span.literal.text);
  }
  return tokens;
}

// The values in the script of `sh -c script`. zx runs the template through a shell, so a quoted
// script in the literal text (`sh -c "tar xf ${file}"`) spans several whitespace-split tokens.
function scriptValues(tokens: readonly Token[], quotedScripts: boolean): Expression[] {
  const [program, ...rest] = tokens;
  if (!program || program.values.length || !shellPrograms.test(program.text)) return [];
  const flag = rest.findIndex((token) => !token.values.length && commandFlags.has(token.text));
  const start = flag + 2;
  if (flag < 0 || start >= tokens.length) return [];
  const quote = quotedScripts ? tokens[start].text[0] : undefined;
  let end = start;
  if (quote === '"' || quote === "'") {
    const closes = (index: number) =>
      tokens[index].text.endsWith(quote) && (index > start || tokens[index].text.length > 1);
    while (end < tokens.length - 1 && !closes(end)) end += 1;
  }
  return tokens.slice(start, end + 1).flatMap((token) => token.values);
}

function checkTemplate(node: TaggedTemplateExpression, context: SecurityRuleContext) {
  const runner = runnerOf(node.tag, context);
  if (!runner) return;
  const tokens = templateTokens(node.template);
  const joined = runner.library === 'execa' && runner.options.some((options) => shellEnabled(options, context));
  const inputs = joined ? tokens.flatMap((token) => token.values) : scriptValues(tokens, runner.library === 'zx');
  for (const input of inputs) reportShellInput(input, context);
}

export { checkTemplate };
