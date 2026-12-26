import type { components } from "./generated/openapi.js";

/** RFC 9457 problem details returned by the Nexo API. */
export type Problem = components["schemas"]["Problem"];

/** Base class for every error raised by the SDK. */
export class NexoError extends Error {
  readonly problem: Problem;
  readonly status: number;

  constructor(problem: Problem, status: number) {
    super(problem.detail ?? problem.title ?? problem.code ?? `Nexo API error ${status}`);
    this.name = "NexoError";
    this.problem = problem;
    this.status = status;
  }
}

/** A 409 conflict caused by reusing an Idempotency-Key with a different payload. */
export class IdempotencyConflictError extends NexoError {
  constructor(problem: Problem, status: number) {
    super(problem, status);
    this.name = "IdempotencyConflictError";
  }
}

/** A 409 conflict caused by an invalid state transition. */
export class ConflictError extends NexoError {
  constructor(problem: Problem, status: number) {
    super(problem, status);
    this.name = "ConflictError";
  }
}

/** A 400 or 422 validation error, including risk denials. */
export class ValidationError extends NexoError {
  constructor(problem: Problem, status: number) {
    super(problem, status);
    this.name = "ValidationError";
  }
}

/** A 429 rate limit error with the Retry-After value in seconds. */
export class RateLimitError extends NexoError {
  readonly retryAfterSeconds: number;

  constructor(problem: Problem, status: number, retryAfterSeconds: number) {
    super(problem, status);
    this.name = "RateLimitError";
    this.retryAfterSeconds = retryAfterSeconds;
  }
}

/** A 404 resource-not-found error. */
export class NotFoundError extends NexoError {
  constructor(problem: Problem, status: number) {
    super(problem, status);
    this.name = "NotFoundError";
  }
}

/** A 401 or 403 authentication or authorization error. */
export class AuthenticationError extends NexoError {
  constructor(problem: Problem, status: number) {
    super(problem, status);
    this.name = "AuthenticationError";
  }
}

export function fallbackProblem(status: number, title: string): Problem {
  const code = `HTTP_${status}`;
  return {
    type: `https://nexo.dev/problems/${code.toLowerCase().replaceAll("_", "-")}`,
    title: title || `HTTP ${status}`,
    status,
    code,
  };
}

export function parseRetryAfterSeconds(value: string | null): number {
  if (!value) {
    return 1;
  }
  const seconds = Number.parseInt(value.trim(), 10);
  if (!Number.isFinite(seconds) || seconds < 0) {
    return 1;
  }
  return seconds;
}

export function errorFromResponse(status: number, problem: Problem, retryAfterSeconds: number): NexoError {
  if (status === 429) {
    return new RateLimitError(problem, status, retryAfterSeconds);
  }
  if (status === 409) {
    if (problem.code === "IDEMPOTENCY_KEY_REUSED" || problem.code === "IDEMPOTENCY_CONFLICT") {
      return new IdempotencyConflictError(problem, status);
    }
    return new ConflictError(problem, status);
  }
  if (status === 400 || status === 422 || problem.code === "VALIDATION_ERROR" || problem.code === "INVALID_REQUEST") {
    return new ValidationError(problem, status);
  }
  if (status === 404) {
    return new NotFoundError(problem, status);
  }
  if (status === 401 || status === 403) {
    return new AuthenticationError(problem, status);
  }
  return new NexoError(problem, status);
}
