import { Repository } from 'typeorm';
export class UserService {
  private async addUser(name: string) {
    await this.users.insert({ name }).catch(() => undefined);
  }

  async run(names: Set<string>) {
    for (const name of names) await this.addUser(name);
  }
}
