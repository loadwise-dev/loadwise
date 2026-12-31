// Reports can come from a project CLI. Only suggest commands for built-in recipes.
export function recipePreview(name: unknown): string | undefined {
  if (name === 'verified-private-types') return 'npx loadwise fix --all --recipe verified-private-types --dry-run';
}
