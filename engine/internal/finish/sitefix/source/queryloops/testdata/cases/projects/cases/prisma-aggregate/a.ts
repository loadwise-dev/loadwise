export async function run(users: User[]) {
  for (const user of users) {
    const total = await prisma.post.aggregate({ where: { authorId: user.id }, _sum: { views: true }, _count: { id: true } });
    use(total);
  }
}
