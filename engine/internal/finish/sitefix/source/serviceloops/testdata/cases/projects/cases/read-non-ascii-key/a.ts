async function findUser(état: string) {
  return prisma.user.findMany({ where: { état } });
}

export async function run(keys: string[]) {
  return Promise.all(keys.map(async (key) => key));
}

export async function each(keys: string[]) {
  for (const key of keys) {
    const users = await findUser(key);
    use(users);
  }
}
