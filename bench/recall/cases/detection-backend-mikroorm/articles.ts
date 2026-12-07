// Article index on MikroORM. The positive lists every article with its text body; the negative loads only the list fields.
import { Entity, Property, PrimaryKey, EntityManager } from '@mikro-orm/core';

@Entity()
export class Article {
  @PrimaryKey() id!: number;
  @Property() title!: string;
  @Property({ type: 'text' }) body!: string;
}

export class ArticleService {
  constructor(private readonly em: EntityManager) {}

  listAll() {
    return this.em.find(Article, { title: { $ne: null } }); // expect: list-query-overfetch
  }

  listTitles() {
    return this.em.find(Article, { title: { $ne: null } }, { fields: ['id', 'title'] }); // clean: list-query-overfetch
  }
}
