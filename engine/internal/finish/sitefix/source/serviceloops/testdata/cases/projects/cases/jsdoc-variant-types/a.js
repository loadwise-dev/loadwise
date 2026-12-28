/** @param {string} name */
async function addUser(name) {
  await prisma.user.create({ data: { name } });
}

async function addAll(names) {
  await prisma.user.createMany({ data: names.map((name) => ({ name })) });
}

export async function run(names) {
  for (const name of names) {
    await addUser(name);
  }
}
