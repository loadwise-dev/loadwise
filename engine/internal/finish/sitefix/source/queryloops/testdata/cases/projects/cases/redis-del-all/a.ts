export async function run(ids: string[]) {
  await Promise.all(ids.map((id) => client.del(`user:${id}`)));
}
