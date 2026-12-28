export async function run(users: User[]) {
  for (const user of users) {
    const total = await prisma.post.count({ where: { authorId: user.id, live: true } });
    use(total);
  }
}
