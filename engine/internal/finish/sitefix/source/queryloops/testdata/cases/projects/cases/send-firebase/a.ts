export async function run(tokens: string[]) {
  for (const token of tokens) {
    await messaging.send({ token, data: { a: '1' } });
  }
}
