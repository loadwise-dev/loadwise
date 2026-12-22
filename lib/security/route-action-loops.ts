// Loop analysis for the route action walk: iteration guards and the do-loop analysis that keeps a
// condition guard only on the paths that actually reach the condition.
import { ts } from '../shared/analysis/compiler.js';
import { collectOwnLabels, recordDoLoopJump } from './route-action-predicates.js';
import type { DoLoopContext } from './route-action-predicates.js';
import type { BreakStatement, ContinueStatement, DoStatement, Node } from 'typescript';
import type { ActionFunction } from './route-action-values.js';

export type WalkBranch = {
  exits: boolean;
  checked: boolean;
  callbacks: Map<Node, ActionFunction>;
};

// Execution state the loop analysis reads and updates on the surrounding walk.
export type LoopWalk = {
  visit(node: Node): boolean;
  branch(node: Node | undefined): WalkBranch;
  intersectCallbacks(callbacks: Map<Node, ActionFunction>): void;
  authSeen(): boolean;
  setAuthSeen(value: boolean): void;
};

export class RouteActionLoops {
  // A synchronous Boolean predicate can return false while the request continues, so its result
  // only counts as a guard where the caller proves the rejection.
  ignoreBooleanAuthCalls = false;
  private continueWithoutAuth = false;
  private readonly activeDoLoops: DoLoopContext[] = [];
  private readonly walk: LoopWalk;

  constructor(walk: LoopWalk) {
    this.walk = walk;
  }

  withIgnoredBooleanAuth<T>(ignore: boolean, run: () => T): T {
    const previous = this.ignoreBooleanAuthCalls;
    this.ignoreBooleanAuthCalls = ignore;
    try {
      return run();
    } finally {
      this.ignoreBooleanAuthCalls = previous;
    }
  }

  noteJump(jump: BreakStatement | ContinueStatement): void {
    const authSeen = this.walk.authSeen();
    if (ts.isContinueStatement(jump) && !authSeen) this.continueWithoutAuth = true;
    recordDoLoopJump(jump, this.activeDoLoops, authSeen);
  }

  visitLoop(node: Node): boolean {
    const previousContinue = this.continueWithoutAuth;
    this.continueWithoutAuth = false;
    try {
      if (ts.isForStatement(node)) {
        if (node.initializer) this.walk.visit(node.initializer);
        if (node.condition) this.walk.visit(node.condition);
        const beforeBody = this.walk.authSeen();
        const body = this.walk.branch(node.statement);
        this.walk.intersectCallbacks(body.callbacks);
        const incrementorGuarded = !this.continueWithoutAuth && (body.exits || body.checked);
        if (node.incrementor) {
          if (incrementorGuarded) this.walk.setAuthSeen(true);
          this.walk.intersectCallbacks(this.walk.branch(node.incrementor).callbacks);
          this.walk.setAuthSeen(beforeBody);
        }
        return true;
      }
      if (ts.isWhileStatement(node)) {
        this.walk.visit(node.expression);
        this.walk.intersectCallbacks(this.walk.branch(node.statement).callbacks);
        return true;
      }
      if (ts.isForInStatement(node) || ts.isForOfStatement(node)) {
        this.walk.visit(node.expression);
        this.walk.intersectCallbacks(this.walk.branch(node.initializer).callbacks);
        this.walk.intersectCallbacks(this.walk.branch(node.statement).callbacks);
        return true;
      }
      if (ts.isDoStatement(node)) {
        this.visitDoStatement(node);
        return true;
      }
      return false;
    } finally {
      this.continueWithoutAuth = previousContinue;
    }
  }

  private visitDoStatement(node: DoStatement): void {
    const beforeBody = this.walk.authSeen();
    const ctx: DoLoopContext = {
      node,
      ownLabels: collectOwnLabels(node),
      continuedToLoop: false,
      continueWithoutAuth: false,
      exitsLoop: false,
      exitsWithoutAuth: false,
    };
    this.activeDoLoops.push(ctx);
    let bodyExits = false;
    try {
      bodyExits = this.walk.visit(node.statement);
    } finally {
      this.activeDoLoops.pop();
    }
    const reachesCondition = !bodyExits || ctx.continuedToLoop;
    if (reachesCondition) {
      this.walk.setAuthSeen(bodyExits ? !ctx.continueWithoutAuth : this.walk.authSeen() && !ctx.continueWithoutAuth);
      this.withIgnoredBooleanAuth(true, () => this.walk.visit(node.expression));
    }
    if (ctx.exitsLoop) {
      if (ctx.exitsWithoutAuth) this.walk.setAuthSeen(beforeBody);
      else if (!reachesCondition) this.walk.setAuthSeen(true);
    }
  }
}
