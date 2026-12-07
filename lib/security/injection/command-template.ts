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
// One argument of the command: its literal text, the values interpolated into it, and both in order.
type Token = { text: string; values: Expression[]; parts: (string | Expression)[] };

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

function startToken(tokens: Token[]): Token {
  const token: Token = { text: '', values: [], parts: [] };
  tokens.push(token);
  return token;
}

// The arguments the template splits into at whitespace; a value next to text joins its argument, and
// each element of an interpolated array literal is an argument of its own.
function templateTokens(template: TemplateLiteral): Token[] {
  const tokens: Token[] = [];
  let current: Token | undefined;
  const addText = (text: string) =>
    text.split(/\s+/).forEach((chunk, index) => {
      if (index > 0) current = undefined;
      if (!chunk) return;
      current ??= startToken(tokens);
      current.text += chunk;
      current.parts.push(chunk);
    });
  const addValue = (expression: Expression) => {
    const value = ts.skipOuterExpressions(expression);
    const elements = ts.isArrayLiteralExpression(value) ? value.elements : [expression];
    elements.forEach((element, index) => {
      if (index > 0) current = undefined;
      current ??= startToken(tokens);
      const item = ts.isSpreadElement(element) ? element.expression : element;
      current.values.push(item);
      current.parts.push(item);
    });
  };
  if (ts.isNoSubstitutionTemplateLiteral(template)) {
    addText(template.text);
    return tokens;
  }
  addText(template.head.text);
  for (const span of template.templateSpans) {
    addValue(span.expression);
    addText(span.literal.text);
  }
  return tokens;
}

// zx hands its literal text to a shell, so a script that opens with a quote runs to the matching
// unescaped quote, which can sit inside a token (`"echo done";`) or several tokens later.
function quotedScriptValues(tokens: readonly Token[]): Expression[] {
  const opening = tokens[0].parts[0];
  const quote = typeof opening === 'string' ? opening[0] : undefined;
  if (quote !== '"' && quote !== "'") return tokens[0].values;
  const values: Expression[] = [];
  let offset = 1;
  for (const part of tokens.flatMap((token) => token.parts)) {
    if (typeof part !== 'string') {
      values.push(part);
      continue;
    }
    for (let index = offset; index < part.length; index += 1) {
      if (quote === '"' && part[index] === '\\') index += 1;
      else if (part[index] === quote) return values;
    }
    offset = 0;
  }
  return values;
}

// The values in the script of `sh -c script`.
function scriptValues(tokens: readonly Token[], quotedScripts: boolean): Expression[] {
  const [program, ...rest] = tokens;
  if (!program || program.values.length || !shellPrograms.test(program.text)) return [];
  const flag = rest.findIndex((token) => !token.values.length && commandFlags.has(token.text));
  const start = flag + 2;
  if (flag < 0 || start >= tokens.length) return [];
  return quotedScripts ? quotedScriptValues(tokens.slice(start)) : tokens[start].values;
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
