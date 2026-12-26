// TypeScript members the tests use that its public declarations leave out.
import 'typescript';

declare module 'typescript' {
  function skipOuterExpressions(node: Expression, kinds?: number): Expression;

  interface SourceFile {
    readonly parseDiagnostics?: readonly Diagnostic[];
  }
}
