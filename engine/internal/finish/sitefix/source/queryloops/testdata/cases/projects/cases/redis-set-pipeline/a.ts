export async function run(ids: string[]) {
  await Promise.all(ids.map((id) => client.set(id, "1", 'EX', 60)));
}
