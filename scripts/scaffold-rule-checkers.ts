import type { ImpactLevel } from '../lib/shared/types.js';

export const scaffoldCheckers = ['perf', 'rel', 'maint', 'sec', 'a11y'] as const;
export type ScaffoldChecker = (typeof scaffoldCheckers)[number];

export interface RuleStarter {
  id: string;
  description: string;
  impact: ImpactLevel;
  // Zero-padded three-digit CWE numbers, as lib/shared/formats/security-cwe.ts writes them. Security only.
  cwe: readonly string[];
}

// One sorted list or table in a registry file that every new rule of the checker has to join.
interface RegistryTable {
  file: string;
  list: string;
  // One line per entry, using \n; `quotedDescription` is the description as a TypeScript string literal.
  entry: (rule: RuleStarter, quotedDescription: string) => string;
}

export interface CheckerPlan {
  name: string;
  docsGroup: string;
  reviewHeading: string;
  tables: readonly RegistryTable[];
  // Maintainability keeps its original pending-test stub; the other checkers get a failing placeholder.
  failingTestStub: boolean;
  manualSteps: readonly string[];
}

const prettierLineWidth = 120;

const listEntry = (rule: RuleStarter) => "  '" + rule.id + "',";
const impactEntry = (rule: RuleStarter) => "  '" + rule.id + "': '" + rule.impact + "',";
const descriptionEntry = (rule: RuleStarter, quotedDescription: string) => {
  const line = "  '" + rule.id + "': " + quotedDescription + ',';
  // Prettier moves a value that does not fit under its key.
  return line.length > prettierLineWidth ? "  '" + rule.id + "':\n    " + quotedDescription + ',' : line;
};
const syntaxRuleEntry = (rule: RuleStarter) => "  '" + rule.id + "': { needs: 'syntax' },";
const emptyCriteriaEntry = (rule: RuleStarter) => "  '" + rule.id + "': [],";
const cweEntry = (rule: RuleStarter) =>
  "  '" + rule.id + "': [" + rule.cwe.map((number) => "'" + number + "'").join(', ') + '],';

function standardTables(file: string, ruleList: string): RegistryTable[] {
  return [
    { file, list: ruleList, entry: listEntry },
    { file, list: 'impactByRule', entry: impactEntry },
    { file, list: 'descriptionByRule', entry: descriptionEntry },
  ];
}

const registeredDetector = (pillarFolder: string) => {
  const orderFile = pillarFolder === 'rel' ? 'analyze.go' : 'order.go';
  return `Write the rule and its Go test under engine/internal/rules/${pillarFolder}/. For a new rule.Register entry, add its Name under the matching hook in engine/internal/analyzers/${pillarFolder}/${orderFile}. Link a new package with a blank import in engine/internal/registry/.`;
};

const finalSteps = [
  'Regenerate the embedded rule tables with npm run gen:engine-data, then rebuild the engine with npm run build:engine.',
  'Replace the placeholder test with a positive and a control test.',
  'Fill in the docs page, then run npm run docs:rules (test/shared/docs-sync.test.ts requires the page and the README index to match the registry).',
];

export const checkerPlans: Readonly<Record<ScaffoldChecker, CheckerPlan>> = {
  maint: {
    name: 'maintainability',
    docsGroup: 'What gets checked',
    reviewHeading: 'How to review',
    tables: standardTables('lib/shared/rules/maintainability/rule-ids.ts', 'knownRules'),
    failingTestStub: false,
    manualSteps: [
      'Write the detector and its Go test under engine/internal/rules/maint/. Wire it into the matching check and review the scaffolded metadata in lib/shared/rules/maintainability/rule-ids.ts.',
      'Add a short before and after example under examples.maintainability in scripts/go-engine/finish-data/fixed-tables.json. Check the editor example in lib/editor/maintainability-examples.ts.',
      ...finalSteps,
    ],
  },
  perf: {
    name: 'performance',
    docsGroup: 'Source checks',
    reviewHeading: 'How to review or fix',
    tables: standardTables('lib/shared/rules/performance/rule-ids.ts', 'sourceRules'),
    failingTestStub: true,
    manualSteps: [
      registeredDetector('perf'),
      'Add an example of at most 6 lines to lib/editor/performance-examples.ts (test/editor/performance-examples.test.ts requires one for every known rule).',
      'If the rule has an automatic fix, add its rationale to lib/shared/fix/fix-rationales.ts.',
      ...finalSteps,
    ],
  },
  rel: {
    name: 'reliability',
    docsGroup: 'Source rules',
    reviewHeading: 'How to review or fix',
    tables: standardTables('lib/shared/rules/reliability/rule-ids.ts', 'sourceRules'),
    failingTestStub: true,
    manualSteps: [
      registeredDetector('rel'),
      'Add an example of at most 6 lines to lib/editor/reliability-examples.ts (test/editor/performance-examples.test.ts requires one for every reliability source rule).',
      ...finalSteps,
    ],
  },
  a11y: {
    name: 'accessibility',
    docsGroup: 'Rules',
    reviewHeading: 'How to review or fix',
    tables: [
      ...standardTables('lib/shared/rules/accessibility/rule-ids.ts', 'knownRules'),
      {
        file: 'lib/shared/rules/accessibility/wcag-criteria.ts',
        list: 'wcagCriteriaByRule',
        entry: emptyCriteriaEntry,
      },
    ],
    failingTestStub: true,
    manualSteps: [
      registeredDetector('a11y'),
      'Name the WCAG success criteria the rule relates to in lib/shared/rules/accessibility/wcag-criteria.ts; the scaffold added an empty list, which marks a best-practice rule (test/accessibility/wcag-criteria.test.ts requires an entry for every rule).',
      'Add a before and after example for JSX and for HTML to lib/editor/accessibility-examples.ts (test/editor/accessibility-examples.test.ts requires both).',
      ...finalSteps,
    ],
  },
  sec: {
    name: 'security',
    docsGroup: 'Rules',
    reviewHeading: 'How to review or fix',
    tables: [
      { file: 'lib/shared/rules/security/rule-ids.ts', list: 'phase5Rules', entry: syntaxRuleEntry },
      { file: 'lib/shared/rules/security/rule-ids.ts', list: 'impactByRule', entry: impactEntry },
      { file: 'lib/shared/rules/security/rule-descriptions.ts', list: 'descriptionByRule', entry: descriptionEntry },
      { file: 'lib/shared/formats/security-cwe.ts', list: 'securityCwe', entry: cweEntry },
    ],
    failingTestStub: true,
    manualSteps: [
      registeredDetector('sec'),
      'The id was added to phase5Rules in lib/shared/rules/security/rule-ids.ts with needs: syntax; move it to a group rule-ids file, or change needs, if the rule fits one.',
      'Add an example of a few lines that parses as TypeScript to lib/editor/security-examples.ts or the matching file in lib/shared/rules/security/examples/ (test/security/docs-sync.test.ts requires one for every security rule).',
      ...finalSteps,
    ],
  },
};
