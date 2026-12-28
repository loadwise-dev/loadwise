import { Entity, JoinColumn, ManyToOne } from 'typeorm';

@Entity('lessons')
export class Lesson {
  @ManyToOne(() => Student)
  @JoinColumn({ name: 'student_id' })
  student!: Student;
}
