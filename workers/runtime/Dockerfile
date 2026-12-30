FROM rust:1.95-bookworm AS supervisor
RUN apt-get update && apt-get install -y --no-install-recommends cmake && rm -rf /var/lib/apt/lists/*
WORKDIR /build/supervisor
COPY supervisor/Cargo.toml supervisor/Cargo.lock ./
COPY supervisor/src ./src
RUN cargo build --release --locked

FROM node:24-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY package.json package-lock.json ./
# Production x64 requires the fork's per-version CPU and memory metrics.
# The public fork trails npm. Limit the image's validator and serving runtime
# to the actual engine date until a matching release is available.
ARG KRUN_WORKERD_URL=""
ARG KRUN_WORKERD_SHA256=""
RUN set -eu; \
    npm ci --ignore-scripts --omit=dev; \
    arch="$(node -p 'process.arch')"; \
    if [ -z "$KRUN_WORKERD_URL" ]; then \
      test -z "$KRUN_WORKERD_SHA256"; \
      case "$arch" in \
        x64) KRUN_WORKERD_URL=https://github.com/krun-dev/workerd/releases/download/v1.20261116.1-krun.2/workerd-linux-64.gz; \
             KRUN_WORKERD_SHA256=8029143fd3ebc7410b893b148d04af0bb95730486c0ca0b706b4ec9177eff4d6 ;; \
        arm64) cp node_modules/@cloudflare/workerd-linux-arm64/bin/workerd node_modules/workerd/bin/workerd ;; \
        *) echo "Unsupported workerd architecture" >&2; exit 1 ;; \
      esac; \
    fi; \
    if [ -n "$KRUN_WORKERD_URL" ]; then \
      echo "$KRUN_WORKERD_SHA256" | grep -Eq '^[0-9a-f]{64}$'; \
      curl -fsSL --retry 3 "$KRUN_WORKERD_URL" -o /tmp/krun-workerd.gz; \
      gzip -dc /tmp/krun-workerd.gz > node_modules/workerd/bin/workerd; \
      echo "$KRUN_WORKERD_SHA256  node_modules/workerd/bin/workerd" | sha256sum -c -; \
      rm /tmp/krun-workerd.gz; \
      touch /app/.workerd-metrics; \
    fi; \
    chmod 755 node_modules/workerd/bin/workerd; \
    rm -rf /usr/local/lib/node_modules/npm /usr/local/bin/npm /usr/local/bin/npx
COPY manifest.js ./
RUN set -eu; \
    if [ -z "$KRUN_WORKERD_URL" ] && [ "$(node -p 'process.arch')" = x64 ]; then \
        sed -i 's/^export const COMPATIBILITY_DATE_MAX = .*;/export const COMPATIBILITY_DATE_MAX = "2026-11-16";/' manifest.js; \
    fi; \
    expected="$(node --input-type=module -e 'import { COMPATIBILITY_DATE_MAX } from "./manifest.js"; console.log(COMPATIBILITY_DATE_MAX)')"; \
    node_modules/workerd/bin/workerd --version | grep -Fx "workerd $expected"
COPY entry.js assets.js site-bar.js cache.js service.js otlp.js dev-log-receiver.js ./
COPY storage ./storage
ENV WORKERD_EXPERIMENTAL_CPU_METRICS=1
ENV WORKERD_EXPERIMENTAL_MEMORY_METRICS=1
COPY --from=supervisor /build/supervisor/target/release/krun-runtime-supervisor /usr/local/bin/krun-runtime-supervisor
USER 1000:1000
# Run the native binary directly so it receives container shutdown signals.
CMD ["/app/node_modules/.bin/workerd","serve","/config/runtime.capnp","-I","/","--experimental"]
