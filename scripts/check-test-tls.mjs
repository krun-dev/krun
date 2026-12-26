import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { once } from "node:events";
import { join } from "node:path";
import { connect, createServer } from "node:tls";

const dir = process.env.KRUN_TEST_TLS_DIR;
const server = createServer(
  {
    cert: readFileSync(join(dir, "tls.crt")),
    key: readFileSync(join(dir, "tls.key")),
  },
  (socket) => socket.end(),
);
server.listen(0, "127.0.0.1");
await once(server, "listening");
async function handshake(servername) {
  const socket = connect({ host: "127.0.0.1", port: server.address().port, servername });
  try {
    await once(socket, "secureConnect");
    assert.equal(socket.authorized, true);
  } finally {
    socket.destroy();
  }
}
try {
  for (const host of [
    "krun.test",
    "access.krun.test",
    "demo.workers.krun.test",
    "demo.apps.krun.test",
  ]) {
    await handshake(host);
  }
  await assert.rejects(handshake("notkrun.test"), { code: "ERR_TLS_CERT_ALTNAME_INVALID" });
} finally {
  server.close();
}
