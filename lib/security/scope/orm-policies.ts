// The object-filter scope policies, registered with the security analyzer as one module.
import * as knexPolicy from './knex-policy.js';
import * as mikroOrmPolicy from './mikro-orm-policy.js';
import * as mongodbPolicy from './mongodb-policy.js';
import * as mongoosePolicy from './mongoose-policy.js';
import * as sequelizePolicy from './sequelize-policy.js';
import * as typeormPolicy from './typeorm-policy.js';
import type { SecurityCheckModule } from '../types/security-check.js';

const policies = [knexPolicy, mikroOrmPolicy, mongodbPolicy, mongoosePolicy, sequelizePolicy, typeormPolicy];

export const checks: SecurityCheckModule['checks'] = {
  CallExpression: policies.flatMap((policy) => policy.checks.CallExpression ?? []),
};
