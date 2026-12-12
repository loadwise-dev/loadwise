// The standalone scans and the editor must agree on which checkers have inputs.
export const sharedExtensions: ReadonlySet<string> = new Set(['.py', '.go', '.java', '.cs', '.rs']);
export const performanceExtensions: ReadonlySet<string> = new Set([...sharedExtensions, '.php', '.rb']);
export const reliabilityExtensions: ReadonlySet<string> = new Set([...sharedExtensions, '.kt', '.kts']);
