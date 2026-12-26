import { Column, Entity } from 'typeorm';
import { BaseEntity } from './base';

@Entity('clients')
export class Client extends BaseEntity {
  @Column()
  name!: string;
}
