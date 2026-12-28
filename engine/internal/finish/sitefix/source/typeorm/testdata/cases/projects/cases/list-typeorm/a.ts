import { Repository } from 'typeorm';
export const run = () => users.find({ where: { live: true } });
