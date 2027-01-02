package model

// RequestHandlerFunction is a function that answers a request: framework routes, controller methods, server actions.
type RequestHandlerFunction = FunctionWithBody

// ServiceQueryPlan carries the query span and caller kind between analysis and presentation.
const ServiceQueryPlan = "serviceQuery"
