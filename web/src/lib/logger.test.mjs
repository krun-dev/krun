import assert from "node:assert/strict";
import test from "node:test";
import { isAbortError, logAPIError, logClientError } from "./logger.ts";

test("logAPIError strips query string and routes 5xx to console.error and 4xx to console.warn", () => {
  const errors = [];
  const warns = [];
  const origError = console.error;
  const origWarn = console.warn;
  console.error = (...args) => errors.push(args);
  console.warn = (...args) => warns.push(args);

  try {
    logAPIError({
      method: "GET",
      path: "/api/v1/workers?token=secret",
      status: 503,
      code: "WORKER_UNAVAILABLE",
      message: "Service target runtime is unavailable",
      requestID: "req_123",
      durationMs: 42.4,
    });
    logAPIError({
      method: "POST",
      path: "/api/v1/orgs/o1/workers?foo=bar",
      status: 400,
      code: "INVALID_REQUEST",
      message: "Bad request",
      requestID: "req_456",
      durationMs: 11.7,
    });
  } finally {
    console.error = origError;
    console.warn = origWarn;
  }

  assert.equal(errors.length, 1);
  assert.equal(errors[0][0], "[krun-web]");
  assert.deepEqual(errors[0][1], {
    event: "api_request_failed",
    method: "GET",
    path: "/api/v1/workers",
    status: 503,
    code: "WORKER_UNAVAILABLE",
    message: "Service target runtime is unavailable",
    request_id: "req_123",
    duration_ms: 42,
  });

  assert.equal(warns.length, 1);
  assert.equal(warns[0][0], "[krun-web]");
  assert.deepEqual(warns[0][1], {
    event: "api_request_failed",
    method: "POST",
    path: "/api/v1/orgs/o1/workers",
    status: 400,
    code: "INVALID_REQUEST",
    message: "Bad request",
    request_id: "req_456",
    duration_ms: 12,
  });
});

test("logClientError ignores AbortError and logs regular errors", () => {
  const errors = [];
  const origError = console.error;
  console.error = (...args) => errors.push(args);

  try {
    const abort = new DOMException("aborted", "AbortError");
    assert.equal(isAbortError(abort), true);
    logClientError("unhandled_rejection", abort);
    assert.equal(errors.length, 0);

    logClientError("react_error_boundary", new Error("render boom"), {
      component_stack: "at App",
    });
    assert.equal(errors.length, 1);
    assert.equal(errors[0][1].event, "react_error_boundary");
    assert.equal(errors[0][1].message, "render boom");
    assert.equal(errors[0][1].component_stack, "at App");
  } finally {
    console.error = origError;
  }
});
