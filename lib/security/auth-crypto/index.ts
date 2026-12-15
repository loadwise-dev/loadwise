// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
import {
  checkJwtDecode,
  checkJwtVerify,
  checkJwtNone,
  checkJwtSign,
  checkJwtStrategy,
  checkUnsecuredJwt,
} from './jwt.js';
import { checkSecretComparison } from './comparison.js';
import { checkDiscardedSignatureVerification } from './signature-verification.js';
import { checkMathRandom } from './random.js';
import { checkPredictableIdLibrary } from './random-libraries.js';
import { checkWeakPasswordHash, checkBcryptCost } from './hashing.js';
import { checkWeakHashParameters } from './hashing-parameters.js';
import { checkWeakHash } from './weak-hash.js';
import { checkStringLiteral, checkTemplateText, checkSigningKey } from './secrets.js';
import { checkPlaintextPassword } from './plaintext-password.js';
import * as rateLimits from './rate-limits.js';
import { checkFileRoutes } from './file-route-rate-limits.js';
import {
  checkTlsProperty,
  checkTlsAssignment,
  checkTlsHostnameVerification,
  checkMysqlTls,
} from './transport-and-ciphers.js';
import { checkCipher } from './node-ciphers.js';
import { checkLibraryCipher } from './library-ciphers.js';
import { checkMongoTlsOption, checkMongoTlsUri, checkMongoTlsAssignment } from './mongodb-tls.js';

export const checks = {
  SourceFile: [checkFileRoutes],
  CallExpression: [
    checkJwtDecode,
    checkJwtVerify,
    checkJwtSign,
    checkUnsecuredJwt,
    checkSigningKey,
    checkDiscardedSignatureVerification,
    checkWeakPasswordHash,
    checkWeakHash,
    checkBcryptCost,
    checkWeakHashParameters,
    checkMathRandom,
    checkPredictableIdLibrary,
    checkMysqlTls,
    checkCipher,
    checkLibraryCipher,
    checkPlaintextPassword,
    rateLimits.checkCall,
  ],
  NewExpression: [checkTlsHostnameVerification, checkJwtStrategy],
  PropertyAssignment: [checkJwtNone, checkTlsProperty, checkMongoTlsOption],
  ShorthandPropertyAssignment: [checkJwtNone, checkTlsProperty, checkMongoTlsOption],
  BinaryExpression: [checkSecretComparison, checkTlsAssignment, checkMongoTlsAssignment],
  StringLiteral: [checkStringLiteral, checkMongoTlsUri],
  NoSubstitutionTemplateLiteral: [checkStringLiteral, checkMongoTlsUri],
  TemplateHead: [checkTemplateText, checkMongoTlsUri],
  TemplateMiddle: [checkTemplateText, checkMongoTlsUri],
  TemplateTail: [checkTemplateText, checkMongoTlsUri],
};
