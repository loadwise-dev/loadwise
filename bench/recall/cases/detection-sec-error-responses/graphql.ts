// GraphQL gateway for the account service.
import { ApolloServer } from '@apollo/server';

const typeDefs = 'type Query { me: String }';

export const server = new ApolloServer({
  typeDefs,
  includeStacktraceInErrorResponses: true, // expect: error-stack-in-response
});

export const internal = new ApolloServer({
  typeDefs,
  includeStacktraceInErrorResponses: process.env.NODE_ENV === 'development', // clean: error-stack-in-response
  formatError: (formatted, error: Error) => ({ ...formatted, stack: error.stack }), // expect: error-stack-in-response
});
