// Relation loading that joins collections in one SQL statement. Positives join two sibling
// collections; negatives load them with separate queries or join only one.
import { Collection, EntityManager, LoadStrategy, ManyToMany, ManyToOne, OneToMany } from '@mikro-orm/core';
import { Model } from 'objection';

class Comment {
  id!: number;
}
class Tag {
  id!: number;
}
class Team {
  id!: number;
}
class Author {
  @OneToMany(() => Comment, 'author') comments = new Collection<Comment>(this);
  @ManyToMany(() => Tag) tags = new Collection<Tag>(this);
  @ManyToOne(() => Team) team!: Team;
}
declare const em: EntityManager;

class Animal extends Model {}
class Movie extends Model {}
class Owner extends Model {
  static relationMappings = {
    pets: { relation: Model.HasManyRelation, modelClass: Animal, join: { from: 'owners.id', to: 'animals.ownerId' } },
    movies: { relation: Model.ManyToManyRelation, modelClass: Movie, join: { from: 'owners.id', to: 'movies.id' } },
  };
}

export const mikroJoined = () => em.find(Author, {}, { populate: ['comments', 'tags'], strategy: LoadStrategy.JOINED }); // expect: orm-cartesian-include
export const mikroSelectIn = () => em.find(Author, {}, { populate: ['comments', 'tags'], strategy: 'select-in' }); // clean: orm-cartesian-include
export const mikroOneCollection = () => em.find(Author, {}, { populate: ['comments', 'team'], strategy: 'joined' }); // clean: orm-cartesian-include
export const objectionJoined = () => Owner.query().withGraphJoined('[pets, movies]'); // expect: orm-cartesian-include
export const objectionFetched = () => Owner.query().withGraphFetched('[pets, movies]'); // clean: orm-cartesian-include
