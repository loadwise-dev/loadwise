// Which example language a file extension selects. The examples themselves are rule data
// (engine/internal/ruledata/examples), which the Go engine reads itself.
export default async function examples({ importLib }) {
  const { exampleLanguages } = await importLib('shared/reporting/finding-text.js', ['exampleLanguages']);
  return { exampleLanguages };
}
