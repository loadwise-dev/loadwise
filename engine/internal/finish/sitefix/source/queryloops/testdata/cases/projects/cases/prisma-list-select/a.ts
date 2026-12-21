export async function run(users: User[]) {
  for (const user of users) {
    const posts = await prisma.post.findMany({ where: { authorId: user.key }, select: { title: true }, orderBy: { id: 'asc' } });
    use(posts);
  }
}
