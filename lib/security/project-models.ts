// The security analyzer's view of `security.models`: one set of resolved declarations per program,
// and the reason a finding gets when a declared function covers it. The rules run unchanged; a
// covered finding is still reported and only gains a contextual reason, so a declaration can hide a
// finding but never create one.
import { step } from './taint/trace-nodes.js';
import { createProjectModels } from './project-model-resolution.js';
import { declaredBarrier, observeTaint } from './project-model-barriers.js';
import { declaredCoverage } from './project-model-coverage.js';
import { recordModelUsage } from './project-model-warnings.js';
import { modelGroups } from '../shared/project-models.js';
import type { Node } from 'typescript';
import type { ProgramAdapter, RulePolicy, TaintApi, Trace } from '../shared/types.js';
import type { SecurityModels } from '../shared/project-models.js';
import type { ProjectModels } from './project-model-resolution.js';

const modelsByProgram = new WeakMap<ProgramAdapter, { declared: SecurityModels; models: ProjectModels }>();

/** The declarations of `policy` resolved for `program`; undefined when the config declares none. */
function projectModels(program: ProgramAdapter, policy: RulePolicy | undefined): ProjectModels | undefined {
  const declared = policy?.security?.models;
  if (!declared || !modelGroups.some((group) => declared[group]?.length)) return;
  const cached = modelsByProgram.get(program);
  if (cached?.declared === declared) return cached.models;
  const root = policy.projectDirectory ?? process.cwd();
  const models = createProjectModels(program, declared, root);
  // The scan sets `completeScan` when it covers the whole project; a scoped scan cannot tell an unused declaration.
  recordModelUsage(program, models, declared, { root, completeScan: policy.completeScan === true });
  modelsByProgram.set(program, { declared, models });
  return models;
}

function location(node: Node): string {
  const { file, line } = step(node);
  return `${file}:${line}`;
}

interface ReportedFinding {
  node: Node;
  ruleId: string;
  trace: Trace | undefined;
  program: ProgramAdapter;
  taint: TaintApi;
}

/**
 * The contextual reason for a finding a declared function covers, naming the declaration and where
 * it applies. Undefined when no declaration covers the finding.
 */
function declaredProtectionReason(models: ProjectModels, finding: ReportedFinding): string | undefined {
  const { node, ruleId, trace, program, taint } = finding;
  const barrier = declaredBarrier(trace, ruleId, { models, program, taint });
  if (barrier) {
    const { model, at, sinkKind } = barrier;
    return model.group === 'sanitizers'
      ? `The value passes through ${model.name} at ${location(at)}, which ${model.configPath} declares safe for \`${sinkKind}\` sinks.`
      : `The value is checked by ${model.name} at ${location(at)}, which ${model.configPath} declares as a validator for \`${sinkKind}\` sinks.`;
  }
  const coverage = declaredCoverage(node, ruleId, { models, program });
  if (!coverage) return;
  const { model, at, role, mounted } = coverage;
  const declaration = `${model.name}, which ${model.configPath} declares as ${role},`;
  return mounted
    ? `${declaration} is mounted at ${location(at)}; confirm that it runs before this route.`
    : `${declaration} is applied to this route at ${location(at)}.`;
}

export { declaredProtectionReason, observeTaint, projectModels };
