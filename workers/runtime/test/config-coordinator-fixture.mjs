import { fixtureConfigEpoch } from "./entry-source.mjs";

export function configHead(overrides = {}) {
  return {
    config_epoch: fixtureConfigEpoch,
    config_sync_healthy: true,
    site_bar: { disabled: false },
    config_fresh: true,
    config_current: true,
    confirmed_unix_millis: Date.now(),
    ...overrides,
  };
}

export function configBundle(route, versions, overrides = {}) {
  return {
    handle: "a".repeat(64),
    config_epoch: fixtureConfigEpoch,
    target_generation: 1,
    route,
    versions,
    ...overrides,
  };
}

export function serveConfigFixture(response, value, status = 200) {
  response.writeHead(status, { "content-type": "application/json" });
  response.end(JSON.stringify(value));
}
