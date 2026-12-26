export async function run(users: User[]) {
  for (const user of users) {
    if (!user.team) continue;
    const post = await prisma.post.findFirst({ where: { slug: user.team.lead.slug } });
    await audit.write(post);
  }
}
