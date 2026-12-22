import path from 'node:path';
import { treeOf } from './shared.mjs';

// Wrap only the tests' imports. A single template analysis may call checkMarkup
// internally and then adjust its findings before returning them to the caller.
const documentInputs = new WeakMap();
const maxSiblingBytes = 2 * 1024 * 1024;

// A template is read with its component's sources, which sit beside it.
function siblingsOf(entry, target) {
  if (entry !== 'analyzeTemplateFile' || !path.isAbsolute(target)) return {};
  const siblings = treeOf(path.dirname(target), new Set(['node_modules', '.git']), maxSiblingBytes);
  delete siblings[path.basename(target)];
  return { diskFiles: siblings };
}
const analyzers = {
  checkMarkup: 'a11y',
  analyzeTemplateFile: 'a11y',
  checkComponentMarkup: 'sec',
  checkTemplateUrlBindings: 'sec',
  scanVueTracking: 'perf',
  scanPerfMarkup: 'perf',
  scanEditorMarkup: 'perf',
  checkFrontendFile: 'perf',
};
const securityRules = {
  checkComponentMarkup: 'template-raw-html-binding',
  checkTemplateUrlBindings: 'template-javascript-url',
};

function documentFactory(entry, original) {
  return (...args) => {
    const document = original(...args);
    const [sourceFile, , dialect, options] = args;
    const compiler =
      entry === 'jsxDocument'
        ? { target: sourceFile.languageVersion, scriptKind: sourceFile.scriptKind, parentNodes: true }
        : { dialect, start: options?.start, end: options?.end };
    documentInputs.set(document, { entry: `${entry} + checkMarkup`, compiler });
    return document;
  };
}

// The frontend tests supply their own sink, often keeping only selected rules.
// Preserve all reports before that filter, using Loadwise's LF-only positions.
function frontendAnalyzer(original, newlineLineAndCharacter) {
  return (sourceFile, context) => {
    const expected = [];
    const observed = {
      ...context,
      report(node, ruleId, message, contextualReason, details) {
        const { line, character } = newlineLineAndCharacter(sourceFile, node.getStart(sourceFile));
        expected.push({
          file: sourceFile.fileName,
          line: line + 1,
          column: character + 1,
          ruleId,
          message,
          contextualReason,
          ...details,
        });
        return context.report(...arguments);
      },
    };
    const result = original(sourceFile, observed);
    globalThis.__fixture({
      checker: 'perf',
      entry: 'checkFrontendFile',
      program: context.program,
      sourceFile,
      target: sourceFile.fileName,
      expected,
      policy: {
        strictNullChecks: context.strictNullChecks,
        verbatimModuleSyntax: context.verbatimModuleSyntax,
        fireAndForgetNames: [...context.fireAndForgetNames],
      },
    });
    return result;
  };
}

export function observeMarkup(entry, original, positions) {
  if (entry === 'jsxDocument' || entry === 'templateDocument') return documentFactory(entry, original);
  if (entry === 'checkFrontendFile') return frontendAnalyzer(original, positions);
  return (...args) => {
    const result = original(...args);
    const document = entry === 'checkMarkup' ? args[0] : undefined;
    const target = document ? document.file : args[0];
    const text = document ? document.text : args[1];
    globalThis.__fixture({
      entry,
      checker: analyzers[entry],
      target,
      files: { [target]: text },
      ...siblingsOf(entry, target),
      compiler: {},
      policy: {},
      ...documentInputs.get(document),
      ruleIds: securityRules[entry] ? [securityRules[entry]] : [],
      expected: result.findings ?? result,
      ...(result.skipReason && { skipReason: result.skipReason }),
    });
    return result;
  };
}

export function transformMarkup(relativePath, source) {
  if (!relativePath.startsWith('test/')) return source;
  const withDocuments = source.includes('import { checkMarkup }');
  const bindings = [];
  const imports = /^import \{ ([^{}\n]+) \} from '([^']+\/lib\/[^']+)';/gm;
  const transformed = source.replaceAll(imports, (statement, names, modulePath) => {
    const renamed = names.split(', ').map((name) => {
      const parser = withDocuments && (name === 'jsxDocument' || name === 'templateDocument');
      if (!parser && !Object.hasOwn(analyzers, name)) return name;
      const frontend = name === 'checkFrontendFile';
      if (frontend) {
        const positions = modulePath.replace('frontend/frontend-perf.js', 'analysis/source-lines.js');
        bindings.push(`import { newlineLineAndCharacter as __positions } from '${positions}';`);
      }
      bindings.push(`const ${name} = __observeMarkup('${name}', __${name}${frontend ? ', __positions' : ''});`);
      return `${name} as __${name}`;
    });
    return statement.replace(names, renamed.join(', '));
  });
  if (!bindings.length) return source;
  // Keep the compiled test line numbers stable for the export ledger.
  return `import { observeMarkup as __observeMarkup } from '${import.meta.url}'; ${bindings.join(' ')} ${transformed}`;
}
