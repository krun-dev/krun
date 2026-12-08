import { spawn } from "node:child_process";
import { StringDecoder } from "node:string_decoder";
import { fileURLToPath } from "node:url";

const { KRUN_BUILD_LOG_URL: url, KRUN_BUILD_LOG_TOKEN: token, ...env } = process.env;
const child = spawn(
  process.execPath,
  [fileURLToPath(new URL("./build-worker.mjs", import.meta.url))],
  {
    env,
    stdio: ["ignore", "pipe", "pipe"],
  },
);

const pending = [];
let sequence = 0;
let sending = null;
let dropped = 0;
let closing = false;
const maxQueued = 256;
const maxLine = 2048;

function record(stream, message) {
  if (!url || !token) return;
  if (pending.length >= maxQueued) {
    pending.shift();
    dropped++;
  }
  pending.push({ sequence: sequence++, timestamp: Date.now(), stream, message });
  if (pending.length >= 16) send();
}

function collect(input, output, stream) {
  const decoder = new StringDecoder("utf8");
  let current = "";
  function accept(text) {
    const parts = text.split("\n");
    for (let i = 0; i < parts.length - 1; i++) {
      record(stream, (current + parts[i]).slice(0, maxLine).replace(/\r$/, ""));
      current = "";
    }
    current = (current + parts.at(-1)).slice(0, maxLine);
  }
  input.on("data", (chunk) => {
    // The container runtime's stdout queue must not backpressure the build.
    if (output.writableLength < 64 * 1024) output.write(chunk);
    accept(decoder.write(chunk));
  });
  input.on("end", () => {
    accept(decoder.end());
    if (current) record(stream, current);
  });
}

collect(child.stdout, process.stdout, "stdout");
collect(child.stderr, process.stderr, "stderr");

function send(milliseconds = 400) {
  if (sending || pending.length === 0) return sending;
  const batch = pending.splice(0, 16);
  sending = (async () => {
    try {
      const res = await fetch(url, {
        method: "POST",
        headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
        body: JSON.stringify(batch),
        signal: AbortSignal.timeout(milliseconds),
        redirect: "error",
      });
      await res.body?.cancel();
      if (!res.ok) dropped += batch.length;
    } catch {
      dropped += batch.length;
    } finally {
      sending = null;
      if (!closing && pending.length >= 16) setImmediate(send);
    }
  })();
  return sending;
}

const timer = setInterval(send, 100);
timer.unref();
for (const signal of ["SIGTERM", "SIGINT"]) {
  process.on(signal, () => child.kill(signal));
}
child.on("error", (err) => {
  record("stderr", err.message);
  console.error(err.message);
});
const { code, signal } = await new Promise((resolve) => {
  child.once("close", (code, signal) => resolve({ code, signal }));
});
closing = true;
clearInterval(timer);
const deadline = Date.now() + 750;
if (sending) await sending;
while (pending.length && Date.now() < deadline) {
  await send(Math.min(400, Math.max(1, deadline - Date.now())));
}
if (dropped || pending.length) {
  console.warn(`Build log forwarding dropped ${dropped + pending.length} lines`);
}
process.exitCode = code ?? (signal === "SIGINT" ? 130 : signal === "SIGTERM" ? 143 : 1);
