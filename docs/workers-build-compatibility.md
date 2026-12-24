# Cloudflare Workers build compatibility

This document defines the build compatibility boundary for krun. The platform
accepts projects that are already configured for Cloudflare Workers, builds
them in an isolated job, and converts the result into krun's
`workerd-bundle-v2` artifact. This document covers Wrangler inside the builder. The separate public Workers
protocol adapter and browser sign-in are described in [Cloudflare API](cloudflare-api.md).

The field-by-field configuration contract, including repository builds versus
direct Wrangler deployment, is documented in [Wrangler 配置兼容范围](../user-docs/src/content/docs/guides/wrangler-configuration.md).

## Scope

The JavaScript build profile supports:

- module Workers written in JavaScript, JSX, TypeScript or TSX;
- projects with npm, pnpm, Yarn or Bun dependencies (using a frozen install when a single lockfile is checked in, or falling back to a non-frozen install based on `packageManager` or npm when no lockfile is present);
- `wrangler.jsonc`, `wrangler.json` and `wrangler.toml`;
- Wrangler custom builds and projects already configured with the Cloudflare
  Vite plugin or a Cloudflare framework adapter;
- Workers static assets;
- Wrangler module `rules`, including `ESModule`, `CommonJS`, `Text`, `Data`
  and `CompiledWasm`;
- `find_additional_modules`, `base_dir`, `preserve_file_names` and
  `no_bundle`;
- compatibility dates, compatibility flags and Node.js compatibility handled
  by the pinned workerd runtime.

The first implementation deliberately does not support:

- Python Workers or `pywrangler`;
- Rust compilation and `worker-build`;
- Wrangler's automatic conversion of an ordinary framework repository into a
  Workers project;
- legacy Service Worker syntax;
- executing Cloudflare deployment, login, or resource provisioning commands
  inside a project build. Public CLI protocol support has its own boundary.

A repository without a Worker entry point or a Worker configuration generated
by its checked-in build tooling fails with an explicit unsupported-project
error. The builder never installs an adapter into, or writes configuration
back to, the user's repository.

## Build flow

1. The control plane pins a repository commit and creates an immutable source
   archive containing the selected project directory. Archive extraction
   rejects links, special files, path traversal, duplicate paths and configured
   size limits.
2. A short-lived builder job downloads that archive. The job runs as a
   non-root user with a read-only root filesystem, no service-account token,
   bounded CPU, memory, temporary storage and execution time.
3. When a checked-in lockfile is present, the builder selects that single
   package manager and performs a frozen install against the configured package
   registry. When `package.json` declares dependencies or a build script without
   a lockfile, the builder logs a warning and falls back to a non-frozen install
   using `packageManager` (or npm by default), matching Cloudflare Workers
   Builds behavior. Multiple lockfiles or a `packageManager` mismatch are
   rejected before scheduling the builder job. The builder records the
   package-manager and Wrangler versions in its log.
4. A pinned Wrangler version runs in dry-run mode. Wrangler may execute the
   project's declared custom build, but receives no Cloudflare credentials and
   cannot deploy anything.
5. A trusted packer reads the generated entry point, extra modules and assets,
   rejects links and unsafe or oversized output, hashes every file and emits a
   deterministic `workerd-bundle-v2` archive.
6. The control plane independently validates the manifest and archive before
   accepting the artifact. A real workerd smoke test covers module loading and
   request execution.

## Isolation boundary

Installing dependencies and running a project build executes project code from a repository or an upload.
Production project builds therefore use the Kubernetes builder mode. The job
has no control-plane, database, object-store or Kubernetes credentials; it only
receives narrowly scoped source-download and artifact-upload URLs. Network
policy permits the configured package registry and the build transfer endpoint
and denies cluster services and arbitrary public destinations.

`builder_mode: local` requires `development: true`; other configurations fail
to load. Use it only with trusted users and trusted project sources. Deployments that offer builds to
untrusted tenants should set a sandboxed Kubernetes `runtimeClassName` backed
by gVisor, Kata Containers or an equivalent isolation layer.

## Versioning

Wrangler and package-manager versions are pinned in the builder image. They are
upgraded deliberately, not fetched from the project at runtime. Each upgrade
must pass fixtures for:

- a plain TypeScript Worker with npm dependencies;
- named exports such as a Durable Object class;
- Text, Data and Wasm imports;
- a variable dynamic import collected by `find_additional_modules`;
- `no_bundle` with a nested module tree;
- a Cloudflare Vite plugin build with generated Worker configuration and
  static assets;
- path traversal, link, collision, output-size and timeout rejection;
- loading the resulting artifact in the pinned workerd runtime.
