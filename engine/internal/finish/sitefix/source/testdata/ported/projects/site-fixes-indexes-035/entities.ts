import {
  Column,
  Entity,
} from 'typeorm';

@Entity('students')
export class Student {
  @Column()
  gradeLevel!: number;

  @Column()
  enrolledAt!: Date;
}
