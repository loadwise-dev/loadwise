import { duplicateRule } from '../../lib/maintainability/polyglot-duplicates.js';
import {
  csharpCandidate,
  csharpMissingRightSide,
  grammarGapCandidate,
} from '../../lib/shared/analysis/polyglot-compatibility.js';

// An ast-grep rule object, restricted to the members these rules use.
interface RuleMatcher {
  kind?: string;
  any?: RuleMatcher[];
  has?: RuleMatcher;
  inside?: RuleMatcher;
  follows?: RuleMatcher;
  field?: string;
  regex?: string;
  matches?: string;
  not?: RuleMatcher;
  stopBy?: RuleMatcher;
}

interface LanguageRules {
  parser: string;
  extensions: string[];
  controls: string[];
  bodies: string[];
  boundaries: string[];
}

interface RulesOptions {
  includeDuplicates?: boolean;
}

const pythonMainName = String.raw`(?:\(\s*)*__name__(?:\s*\))*`;
const pythonStringPrefix = '(?:[rRuUfF]|[fF][rR]|[rR][fF])?';
const pythonMainQuotes = `(?:'__main__'|"__main__"|'''__main__'''|"""__main__""")`;
const pythonMainLiteral = String.raw`(?:\(\s*)*${pythonStringPrefix}${pythonMainQuotes}(?:\s*\))*`;
const pythonMainGuard = String.raw`^(?:\(\s*)*(?:${pythonMainName}\s*==\s*${pythonMainLiteral}|${pythonMainLiteral}\s*==\s*${pythonMainName})(?:\s*\))*$`;

// A preceding sibling of an enclosing statement is visible in this block. Imports in
// other functions and branches must not authorize an unrelated debugger call.
function afterDebuggerImport(pattern: string) {
  return { inside: { stopBy: 'end', follows: { pattern, stopBy: 'end' } } };
}

const pythonDebugEvidence = [
  {
    id: 'python-debugger-call',
    rule: {
      any: [
        { pattern: 'breakpoint($$$ARGS)' },
        { pattern: 'pdb.set_trace($$$ARGS)', ...afterDebuggerImport('import pdb') },
        { pattern: 'set_trace($$$ARGS)', ...afterDebuggerImport('from pdb import set_trace') },
      ],
    },
  },
  {
    id: 'python-debugger-binding',
    rule: {
      kind: 'identifier',
      regex: '^(?:breakpoint|pdb|set_trace)$',
      not: {
        any: [
          { inside: { kind: 'attribute', field: 'attribute' } },
          { inside: { kind: 'attribute', field: 'object' } },
          { inside: { kind: 'call', field: 'function' } },
          { inside: { kind: 'keyword_argument', field: 'name' } },
        ],
      },
    },
  },
  {
    id: 'python-debugger-import',
    rule: { any: [{ pattern: 'import pdb' }, { pattern: 'from pdb import set_trace' }] },
  },
  { id: 'python-debugger-wildcard-import', rule: { kind: 'wildcard_import' } },
  {
    id: 'python-debugger-script-guard',
    rule: {
      kind: 'block',
      inside: {
        field: 'consequence',
        kind: 'if_statement',
        has: { field: 'condition', regex: pythonMainGuard },
      },
    },
  },
].map((evidence) => ({
  ...evidence,
  language: 'Python',
  severity: 'warning',
  message: 'Python debugger binding evidence.',
}));

type LanguageEntry = [
  name: string,
  parser: string,
  extensions: string[],
  controls: string[],
  bodies: string[],
  boundaries: string[],
];

// Controls count only through their own statement bodies. This keeps chained alternatives and
// callback scopes distinct.
const languages: LanguageEntry[] = [
  [
    'Python',
    'Python',
    ['.py'],
    ['if_statement', 'for_statement', 'while_statement'],
    ['block'],
    ['function_definition', 'lambda', 'class_definition'],
  ],
  [
    'Go',
    'Go',
    ['.go'],
    ['if_statement', 'for_statement'],
    ['block'],
    ['function_declaration', 'method_declaration', 'func_literal'],
  ],
  [
    'Java',
    'Java',
    ['.java'],
    ['if_statement', 'for_statement', 'enhanced_for_statement', 'while_statement', 'do_statement'],
    ['block'],
    ['method_declaration', 'constructor_declaration', 'lambda_expression', 'class_body'],
  ],
  [
    'C#',
    'CSharp',
    ['.cs'],
    ['if_statement', 'for_statement', 'foreach_statement', 'while_statement', 'do_statement'],
    ['block'],
    [
      'method_declaration',
      'constructor_declaration',
      'local_function_statement',
      'lambda_expression',
      'anonymous_method_expression',
    ],
  ],
  [
    'Rust',
    'Rust',
    ['.rs'],
    ['if_expression', 'for_expression', 'loop_expression', 'while_expression'],
    ['block'],
    ['function_item', 'closure_expression'],
  ],
  [
    'PHP',
    'Php',
    ['.php'],
    ['if_statement', 'for_statement', 'foreach_statement', 'while_statement', 'do_statement'],
    ['compound_statement'],
    ['function_definition', 'method_declaration', 'anonymous_function', 'arrow_function'],
  ],
  [
    'Ruby',
    'Ruby',
    ['.rb'],
    ['if', 'elsif', 'unless', 'for', 'while', 'until'],
    ['then', 'do', 'else'],
    ['method', 'singleton_method', 'lambda', 'block', 'do_block'],
  ],
  [
    'Kotlin',
    'Kotlin',
    ['.kt', '.kts'],
    ['if_expression', 'for_statement', 'while_statement', 'do_while_statement'],
    ['control_structure_body'],
    ['function_declaration', 'anonymous_function', 'lambda_literal'],
  ],
  [
    'C',
    'C',
    ['.c', '.h'],
    ['if_statement', 'for_statement', 'while_statement', 'do_statement'],
    ['compound_statement'],
    ['function_definition'],
  ],
  [
    'C++',
    'Cpp',
    ['.cc', '.cpp', '.cxx', '.hh', '.hpp', '.hxx'],
    ['if_statement', 'for_statement', 'for_range_loop', 'while_statement', 'do_statement'],
    ['compound_statement'],
    ['function_definition', 'lambda_expression'],
  ],
];

const byLanguage = new Map<string, LanguageRules>(
  languages.map(([name, parser, extensions, controls, bodies, boundaries]): [string, LanguageRules] => [
    name,
    { parser, extensions, controls, bodies, boundaries },
  ]),
);
const nonJsLanguages: Record<string, string> = Object.fromEntries(
  languages.flatMap(([name, , extensions]) => extensions.map((extension): [string, string] => [extension, name])),
);
const alternativeBodies: Record<string, string[]> = {
  Python: ['else_clause', 'elif_clause'],
  PHP: ['else_clause', 'else_if_clause'],
  Rust: ['else_clause'],
  C: ['else_clause'],
  'C++': ['else_clause'],
};

function kinds(names: readonly string[]): RuleMatcher {
  return names.length === 1 ? { kind: names[0] } : { any: names.map((kind) => ({ kind })) };
}

const parameterListId = 'parameter-list-candidate';
const parameterSlotId = 'parameter-slot-candidate';
const parameterSyntax: Record<string, { lists: string; owners: readonly string[]; slots: readonly string[] }> = {
  Python: {
    lists: 'parameters',
    owners: ['function_definition'],
    slots: [
      'identifier',
      'default_parameter',
      'typed_parameter',
      'typed_default_parameter',
      'list_splat_pattern',
      'dictionary_splat_pattern',
    ],
  },
  Go: {
    lists: 'parameter_list',
    owners: ['function_declaration', 'method_declaration'],
    slots: ['parameter_declaration', 'variadic_parameter_declaration'],
  },
  Java: { lists: 'formal_parameters', owners: ['method_declaration'], slots: ['formal_parameter', 'spread_parameter'] },
  'C#': { lists: 'parameter_list', owners: ['method_declaration'], slots: ['parameter'] },
  Rust: { lists: 'parameters', owners: ['function_item'], slots: ['parameter'] },
};

function parameterRules(language: string, parser: string) {
  const syntax = parameterSyntax[language];
  if (!syntax) return [];
  const body: RuleMatcher = { field: 'body', regex: /\S/.source };
  const owner: RuleMatcher = { ...kinds(syntax.owners), field: 'parameters', has: body };
  if (language === 'Python') {
    // Only standalone functions and nested functions have an unambiguous argument count. A class
    // method may get its first argument from a receiver or a decorator.
    owner.not = { inside: { kind: 'class_definition', stopBy: { kind: 'function_definition' } } };
  } else if (language === 'Rust') {
    // Trait methods and foreign-ABI exports (`extern "C"`, `#[no_mangle]`, `#[export_name]`, JNI entry points) have
    // signatures fixed by a contract outside the function.
    const attributeOrComment = kinds(['attribute_item', 'line_comment', 'block_comment']);
    owner.not = {
      any: [
        {
          inside: { kind: 'impl_item', stopBy: { kind: 'impl_item' }, has: { field: 'trait', regex: /\S/.source } },
        },
        { has: { kind: 'function_modifiers', has: { kind: 'extern_modifier' } } },
        {
          follows: {
            kind: 'attribute_item',
            regex: /^#\s*\[\s*(?:unsafe\s*\(\s*)?(?:no_mangle|export_name)\b/.source,
            stopBy: { not: attributeOrComment },
          },
        },
      ],
    };
  } else if (language === 'Java') {
    owner.not = { has: { kind: 'modifiers', regex: /@(?:java\.lang\.)?Override\b/.source } };
  } else if (language === 'C#') {
    owner.not = { has: { kind: 'explicit_interface_specifier' } };
  }
  const list: RuleMatcher = { kind: syntax.lists, inside: owner };
  const slots = kinds(syntax.slots);
  const slot =
    language === 'Go'
      ? {
          any: [
            { ...slots, not: { has: { field: 'name', kind: 'identifier' } }, inside: list },
            { kind: 'identifier', inside: { ...slots, inside: list } },
          ],
        }
      : language === 'Rust'
        ? { ...slots, not: { has: { field: 'pattern', regex: /^(?:mut\s+)?self$/.source } }, inside: list }
        : { ...slots, inside: list };
  return [
    { id: parameterListId, language: parser, severity: 'hint', rule: list, message: 'Parameter list.' },
    { id: parameterSlotId, language: parser, severity: 'hint', rule: slot, message: 'Counted parameter.' },
  ];
}

function rulesFor(language: string, { includeDuplicates = true }: RulesOptions = {}): string {
  const languageRules = byLanguage.get(language);
  if (!languageRules) throw new Error(`Unsupported language ${language}`);
  const { parser, controls, bodies, boundaries } = languageRules;
  const block = kinds(bodies);
  if (language === 'Kotlin') block.has = { kind: 'statements' };
  function ownedBody(owner: string): RuleMatcher {
    const relation = { matches: owner };
    const wrappers = alternativeBodies[language];
    if (!wrappers) return { ...block, inside: relation };
    return { ...block, any: [{ inside: relation }, { inside: { ...kinds(wrappers), inside: relation } }] };
  }
  const utils: Record<string, RuleMatcher> = {
    control: kinds(controls),
    body: ownedBody('control'),
    boundary: { any: [kinds(boundaries), { matches: 'body' }] },
  };
  let previous = 'control';
  for (let depth = 2; depth <= 5; depth++) {
    utils['level' + depth] = {
      matches: 'control',
      inside: {
        ...ownedBody(previous),
        stopBy: { matches: 'boundary' },
      },
    };
    previous = 'level' + depth;
  }
  const diagnostic = {
    id: 'deep-control-flow',
    language: parser,
    severity: 'warning',
    utils,
    rule: { matches: 'level4', not: { matches: 'level5' } },
    message:
      'Four nested conditionals or loops share this execution scope. Deep nesting hides which conditions lead to the code. Invert the outer condition into an early `continue` or `return` (a guard clause), or extract the inner block into a named function. Keep side effects and cleanup on both paths.',
  };
  const parseError = {
    id: 'syntax-error',
    language: parser,
    severity: 'warning',
    rule: parser === 'CSharp' ? { any: [{ kind: 'ERROR' }, csharpMissingRightSide] } : { kind: 'ERROR' },
    message: 'The parser encountered invalid or unsupported syntax.',
  };
  return [
    diagnostic,
    parseError,
    ...parameterRules(language, parser),
    includeDuplicates && duplicateRule(language),
    parser === 'CSharp' && csharpCandidate,
    grammarGapCandidate(parser),
    ...(language === 'Python' ? pythonDebugEvidence : []),
  ]
    .filter(Boolean)
    .map((rule) => JSON.stringify(rule))
    .join('\n---\n');
}

export { byLanguage, nonJsLanguages, parameterListId, parameterSlotId, rulesFor };
