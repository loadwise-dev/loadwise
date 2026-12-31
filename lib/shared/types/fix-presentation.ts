/** `[first, beforeEnd)` of the old rows became `[first, afterEnd)` of the new ones. */
export interface RowRegion {
  first: number;
  beforeEnd: number;
  afterEnd: number;
}
