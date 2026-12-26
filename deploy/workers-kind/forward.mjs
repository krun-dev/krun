// Preserve the HTTP Host header and WebSocket upgrades on the loopback test URL.
import net from "node:net";
const [host, local, remote] = process.argv.slice(2);
net
  .createServer((client) => {
    const upstream = net.connect(Number(remote), host);
    client.on("error", () => upstream.destroy());
    upstream.on("error", () => client.destroy());
    client.on("close", () => upstream.destroy());
    upstream.on("close", () => client.destroy());
    client.pipe(upstream).pipe(client);
  })
  .listen(Number(local), "127.0.0.1", () => {
    console.log(`Forwarding from 127.0.0.1:${local} -> ${remote}`);
  });
