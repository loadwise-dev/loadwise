/** What a controlled walk does after a visit: leave out the node's children, or end the walk. */
export type WalkStep = 'skip-children' | 'stop' | undefined;
