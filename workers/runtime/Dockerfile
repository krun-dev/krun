FROM rust:1.95-bookworm AS supervisor
RUN apt-get update && apt-get install -y --no-install-recommends cmake && rm -rf /var/lib/apt/lists/*
WORKDIR /build/supervisor
COPY supervisor/Cargo.toml supervisor/Cargo.lock ./
COPY supervisor/src ./src
RUN cargo build --release --locked

FROM node:24-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY package.json package-lock.json manifest.js ./
# Both architectures use the lockfile engine by default. Custom builds must
# supply a verified binary and keep the same compatibility ceiling.
ARG KRUN_WORKERD_URL
ARG KRUN_WORKERD_SHA256
RUN npm ci --ignore-scripts --omit=dev \
    && if [ -n "$KRUN_WORKERD_URL" ]; then \
         test -n "$KRUN_WORKERD_SHA256" \
         && curl -fsSL --retry 3 "$KRUN_WORKERD_URL" -o /tmp/krun-workerd.gz \
         && gzip -dc /tmp/krun-workerd.gz > node_modules/workerd/bin/workerd \
         && echo "$KRUN_WORKERD_SHA256  node_modules/workerd/bin/workerd" | sha256sum -c - \
         && rm /tmp/krun-workerd.gz; \
       else \
         case "$(node -p 'process.arch')" in \
           x64) arch=64 ;; \
           arm64) arch=arm64 ;; \
           *) echo "Unsupported workerd architecture" >&2; exit 1 ;; \
         esac \
         && cp "node_modules/@cloudflare/workerd-linux-$arch/bin/workerd" node_modules/workerd/bin/workerd; \
       fi \
    && chmod 755 node_modules/workerd/bin/workerd \
    && expected="$(node --input-type=module -e 'import { COMPATIBILITY_DATE_MAX } from "./manifest.js"; console.log(COMPATIBILITY_DATE_MAX)')" \
    && node_modules/workerd/bin/workerd --version | grep -Fx "workerd $expected" \
    && rm -rf /usr/local/lib/node_modules/npm /usr/local/bin/npm /usr/local/bin/npx
COPY entry.js assets.js site-bar.js cache.js service.js otlp.js dev-log-receiver.js ./
COPY storage ./storage
ENV WORKERD_EXPERIMENTAL_CPU_METRICS=1
ENV WORKERD_EXPERIMENTAL_MEMORY_METRICS=1
COPY --from=supervisor /build/supervisor/target/release/krun-runtime-supervisor /usr/local/bin/krun-runtime-supervisor
USER 1000:1000
# Run the native binary directly so it receives container shutdown signals.
CMD ["/app/node_modules/.bin/workerd","serve","/config/runtime.capnp","-I","/","--experimental"]
