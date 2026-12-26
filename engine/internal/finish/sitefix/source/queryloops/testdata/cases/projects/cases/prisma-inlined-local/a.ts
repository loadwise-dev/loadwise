export async function run(users: User[]) {
  for (const user of users) {
    const slug = user.name + '-x';
    const post = await prisma.post.findUnique({ where: { slug } });
    use(post);
  }
}
