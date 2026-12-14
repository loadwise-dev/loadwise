// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
import * as sql from './sql.js';
import * as nosql from './nosql.js';
import * as mysqlObjectPlaceholder from './mysql-object-placeholder.js';
import * as prismaOperators from './prisma-operators.js';
import * as ldap from './ldap.js';
import * as command from './command.js';
import { checkTemplate as checkCommandTemplate } from './command-template.js';
import { checkCode, checkDeserialization, checkTemplate } from './code.js';
import { checkCall as checkRegex, checkRegexOperator } from './regex.js';
import * as redos from './redos.js';
import * as xpath from './xpath.js';
import { checkEscapeReplace } from './escape-replace.js';
import type { SecurityCheckModule } from '../types/security-check.js';

export const checks: SecurityCheckModule['checks'] = {
  CallExpression: [
    sql.check,
    nosql.check,
    mysqlObjectPlaceholder.check,
    prismaOperators.check,
    ldap.check,
    command.check,
    command.checkExecutable,
    checkCode,
    checkDeserialization,
    checkTemplate,
    checkRegex,
    redos.checkCall,
    checkEscapeReplace,
    xpath.check,
  ],
  NewExpression: [checkCode, checkRegex],
  PropertyAssignment: [checkRegexOperator],
  ShorthandPropertyAssignment: [checkRegexOperator],
  TaggedTemplateExpression: [checkCommandTemplate],
};
