// IPv6 loopback -> IPv4 interop relay for the e2e tier (TESTING §12.6).
// Velo's network guard resolves `localhost` to ::1 first on this host, while
// the Docker containers publish only on 127.0.0.1. This process accepts on ::1
// and forwards to 127.0.0.1, so the trusted resolver, the guard's address checks
// and the certificate's `localhost` SAN are all exercised exactly as production
// would exercise them.
import net from "node:net";

const ports = [1993, 1143, 2465, 2587];
for (const [index, port] of ports.entries()) {
  const server = net.createServer((client) => {
    const upstream = net.connect({ port, host: "127.0.0.1" });
    client.pipe(upstream);
    upstream.pipe(client);
    client.on("error", () => upstream.destroy());
    upstream.on("error", () => client.destroy());
  });
  server.on("error", (err) => {
    process.stderr.write(`relay ${port}: ${String(err)}\n`);
  });
  server.listen(port, "::1", () => {
    if (index === ports.length - 1) {
      process.stdout.write("ready\n");
    }
  });
}
