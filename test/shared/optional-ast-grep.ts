import { resolveAstGrepBinary } from '../../lib/performance/polyglot.js';

export const nativeAvailable = Boolean(await resolveAstGrepBinary());
const prerequisite = 'Optional ast-grep scanner is absent. Run npm ci --include=optional.';
if (!nativeAvailable && process.env.LOADWISE_REQUIRE_AST_GREP === '1') throw new Error(prerequisite);
export const nativeOnly = { skip: !nativeAvailable && prerequisite };
