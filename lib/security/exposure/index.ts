import * as cors from './cors.js';
import * as corsFrameworks from './cors-frameworks.js';
import * as contentDisposition from './content-disposition.js';
import * as cookies from './cookies.js';
import * as errorResponses from './error-responses.js';
import * as frameworkErrorResponses from './framework-error-responses.js';
import * as graphql from './graphql.js';
import * as graphqlErrorOptions from './graphql-error-options.js';
import * as logging from './logging.js';
import * as massAssignment from './mass-assignment.js';
import * as prototypePollution from './prototype-pollution.js';
import * as reflectedXss from './reflected-xss.js';
import * as reflectedXssFrameworks from './reflected-xss-frameworks.js';
import * as templateAutoescape from './template-autoescape.js';
import * as validationPipe from './validation-pipe.js';
import * as webhookVerification from './webhook-verification.js';
import * as xml from './xml.js';
import * as jsYaml from './js-yaml.js';
import * as passwordResponse from './password-response.js';
import * as storageAcl from './storage-acl.js';
import * as storageAclLibraries from './storage-acl-libraries.js';
import * as urlSecrets from './url-secrets.js';
import * as frontend from './frontend-security.js';
import * as jsxUrl from './jsx-url.js';
import * as clientEnv from './client-env.js';
import * as clientEnvConfig from './client-env-config.js';
import * as nextImageConfig from './next-image-config.js';
import * as backend from './backend-security-mastery.js';
import * as trustBoundary from './trust-boundary.js';

// Keyed by ts.SyntaxKind name; each check is (node, context) => void and reports through
// context.report.
export const checks = {
  BinaryExpression: [
    errorResponses.checkAssignment,
    prototypePollution.checkAssignment,
    reflectedXss.checkAssignment,
    templateAutoescape.checkAssignment,
    frontend.checkAssignment,
    trustBoundary.checkAssignment,
  ],
  CallExpression: [
    cookies.checkCall,
    cors.checkCall,
    corsFrameworks.checkCall,
    contentDisposition.check,
    errorResponses.checkCall,
    frameworkErrorResponses.checkCall,
    logging.check,
    massAssignment.checkCall,
    prototypePollution.checkCall,
    reflectedXss.checkCall,
    reflectedXssFrameworks.checkCall,
    templateAutoescape.check,
    xml.check,
    jsYaml.check,
    passwordResponse.checkCall,
    graphql.checkCall,
    urlSecrets.checkCall,
    webhookVerification.check,
    frontend.checkCall,
    backend.checkCall,
    trustBoundary.checkCall,
    storageAclLibraries.check,
  ],
  NewExpression: [
    errorResponses.checkNew,
    massAssignment.checkNew,
    templateAutoescape.check,
    validationPipe.check,
    graphql.checkServer,
    corsFrameworks.checkResponseConstruction,
    storageAclLibraries.check,
    reflectedXssFrameworks.checkNew,
  ],
  PropertyAccessExpression: [urlSecrets.checkPropertyAccess, clientEnv.checkEnvRead],
  ElementAccessExpression: [clientEnv.checkEnvRead],
  ImportSpecifier: [clientEnv.checkImportSpecifier],
  ReturnStatement: [frameworkErrorResponses.checkReturn, reflectedXssFrameworks.checkReturn],
  ShorthandPropertyAssignment: [graphqlErrorOptions.checkShorthand],
  ArrowFunction: [frameworkErrorResponses.checkArrowBody],
  JsxAttribute: [frontend.checkJsxAttribute, jsxUrl.checkJsxUrlAttribute],
  MethodDeclaration: [graphqlErrorOptions.checkMethod],
  PropertyAssignment: [
    cors.checkCorsProperty,
    graphql.checkProperty,
    graphqlErrorOptions.checkProperty,
    storageAcl.checkProperty,
    frontend.checkProperty,
    nextImageConfig.checkProperty,
    clientEnvConfig.checkConfigProperty,
  ],
  ShorthandPropertyAssignment: [clientEnvConfig.checkConfigProperty],
};
