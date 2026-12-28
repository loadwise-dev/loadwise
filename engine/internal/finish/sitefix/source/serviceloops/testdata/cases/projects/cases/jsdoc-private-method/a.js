export class UserService {
  /**
   * @private
   * @param {string} id
   */
  async findUser(id) {
    return this.prisma.user.findUnique({ where: { id } });
  }

  async run(ids) {
    for (const id of ids) {
      const user = await this.findUser(id);
      use(user);
    }
  }
}
