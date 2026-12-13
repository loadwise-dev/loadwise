import { ts } from '../../shared/analysis/compiler.js';
import type { Node } from 'typescript';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

function hasFunctionBody(node: Node): node is FunctionWithBody {
  return ts.isFunctionLike(node) && 'body' in node && Boolean(node.body);
}

export { hasFunctionBody };
