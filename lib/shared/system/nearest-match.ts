// Suggests the known name a mistyped command, flag, rule id or config key most likely meant.
const maxSuggestionDistance = 3;
// A short name allows fewer edits, so `a` never suggests `sec`.
const charactersPerAllowedEdit = 3;

// A swapped pair of neighbouring letters ("chekc") counts as one edit: it is the most common typo, and
// counting it as two would rule out a suggestion for a short name.
function editDistance(first: string, second: string): number {
  let beforePrevious: number[] = [];
  let previous = Array.from({ length: second.length + 1 }, (_, index) => index);
  for (let row = 1; row <= first.length; row++) {
    const current = [row];
    for (let column = 1; column <= second.length; column++) {
      const substitution = previous[column - 1] + (first[row - 1] === second[column - 1] ? 0 : 1);
      const isNeighbourSwap =
        row > 1 && column > 1 && first[row - 1] === second[column - 2] && first[row - 2] === second[column - 1];
      const swap = isNeighbourSwap ? beforePrevious[column - 2] + 1 : Infinity;
      current.push(Math.min(previous[column] + 1, current[column - 1] + 1, substitution, swap));
    }
    beforePrevious = previous;
    previous = current;
  }
  return previous[second.length];
}

// Returns the closest candidate within a few edits, or undefined when nothing is close enough to
// suggest. Ties keep the first candidate, so the result follows the caller's order.
export function nearestMatch(input: string, candidates: Iterable<string>): string | undefined {
  const typed = input.toLowerCase();
  const allowed = Math.min(maxSuggestionDistance, Math.max(1, Math.floor(typed.length / charactersPerAllowedEdit)));
  let best: string | undefined;
  let bestDistance = allowed + 1;
  for (const candidate of candidates) {
    const normalized = candidate.toLowerCase();
    if (typed === normalized) return candidate;
    // Every extra character costs at least one edit, and a tie cannot displace the first match.
    if (Math.abs(typed.length - normalized.length) >= bestDistance) continue;
    const distance = editDistance(typed, normalized);
    if (distance < bestDistance) {
      best = candidate;
      bestDistance = distance;
    }
  }
  return best;
}

// The sentence to append to an "unknown name" message, or an empty string without a close match.
export function didYouMean(input: string, candidates: Iterable<string>): string {
  const suggestion = nearestMatch(input, candidates);
  return suggestion === undefined ? '' : ` Did you mean "${suggestion}"?`;
}
