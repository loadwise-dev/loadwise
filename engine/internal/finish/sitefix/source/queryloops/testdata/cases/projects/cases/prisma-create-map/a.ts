export async function run(users: User[]) {
  await Promise.all(users.map((user) => prisma.post.create({ data: { name: user.name } })));
}
