async function addUser(name: string) {
  await prisma.user.create({ data: { name } });
}

export async function run(names: string[]) {
  await Promise.all(names.map((name) => addUser(name)));
}
