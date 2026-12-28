async function addUser(name: string) {
  await prisma.user.create({ data: { name } });
}

export async function run(names: string[]) {
  return Promise.all(names.map((name) => addUser(name)));
}
