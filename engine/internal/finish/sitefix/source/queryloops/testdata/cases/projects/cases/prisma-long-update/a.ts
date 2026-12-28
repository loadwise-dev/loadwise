export async function run(users: User[]) {
  for (const user of users) {
    await prisma.post.update({
      where: { id: user.id },
      data: {
        name: user.name,
        age: user.age,
      },
    });
  }
}
