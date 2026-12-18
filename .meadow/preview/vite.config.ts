import { defineConfig } from "vite";
import preact from "@preact/preset-vite";

// Serves the message-body frames the real server would (/api/messages/{id}/html)
// so the iframe has content during screenshots. Temporary; see .meadow/shots.sh.
const body = (id: string): string => `<!doctype html><html><head><meta charset="utf-8">
<style>body{font:15px/1.6 -apple-system,Segoe UI,Roboto,sans-serif;margin:12px 4px;color:#222}</style></head><body>
<p>Hi all,</p>
<p>Attaching the draft plan for Thursday (message ${id}). Two things I would like from each of you before then: your headcount for Q1, and the one project you would drop if we had to cut scope.</p>
<p>I have kept the format short on purpose. The summary fits on the first page and the detail sits behind it, so skim the first page if you are short on time.</p>
<p>Thanks,<br>Ann</p></body></html>`;

export default defineConfig({
  plugins: [
    preact(),
    {
      name: "meadow-message-frames",
      configureServer(server) {
        server.middlewares.use((req, res, next) => {
          const m = /^\/api\/messages\/(\d+)\/html/.exec(req.url ?? "");
          if (m === null) {
            next();
            return;
          }

          res.setHeader("Content-Type", "text/html; charset=utf-8");
          res.end(body(m[1] ?? ""));
        });
      },
    },
  ],
});
