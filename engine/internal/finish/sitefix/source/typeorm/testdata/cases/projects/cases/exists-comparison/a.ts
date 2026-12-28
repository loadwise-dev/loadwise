export async function run(id: number) {
  const user = await users.findOne({ where: { id } });
  return user != null;
}
