import { packageRoot } from '../../lib/shared/package-root.js';
import { findAstGrepBinary } from '../../lib/shared/system/ast-grep-binary.js';

export const nativeAvailable = Boolean(findAstGrepBinary(packageRoot));
const prerequisite = 'Optional ast-grep scanner is absent. Run npm ci --include=optional.';
if (!nativeAvailable && process.env.LOADWISE_REQUIRE_AST_GREP === '1') throw new Error(prerequisite);
export const nativeOnly = { skip: !nativeAvailable && prerequisite };
