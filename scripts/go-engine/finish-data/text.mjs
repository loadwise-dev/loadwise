// The tables the text reports read: which maintainability findings accept a `// loadwise-reviewed` comment (the
// changed-lines report prints a dismiss line only for those).
export default async function text({ importLib }) {
  const { protectedRules, scriptKinds } = await importLib('maintainability/cli/review-directive.js', [
    'protectedRules',
    'scriptKinds',
  ]);
  return {
    reviewDirective: {
      protectedRules: [...protectedRules],
      extensions: Object.keys(scriptKinds),
    },
  };
}
