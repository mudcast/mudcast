#!/usr/bin/env node
// Serves the assistive technology walkthrough on this computer only.
//   node tests/at/server.mjs [port]      then follow docs/AT-WALKTHROUGH.md
//
//   /at/   the player with buttons that trigger every event
//   /      the app, if built (`make web`), with the same synthetic hub
//   /demo  the synthetic demo, and /clip/clip1 a shared clip page
//   /docs/ the docs, if staged (`make site`)
//   /pair  the pairing page. Synthetic codes, where NN is a number of seconds:
//          WAITNN is rate limited, LEFTNN expires in NN, SLOWNN is rate limited on approval
import { createServer } from "node:http";
import { existsSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { extname, join, normalize, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { clipPage } from "./clip-page.mjs";

const root = fileURLToPath(new URL("../../", import.meta.url));
const here = fileURLToPath(new URL("./", import.meta.url));
const TYPES = { ".html": "text/html", ".js": "text/javascript", ".mjs": "text/javascript", ".css": "text/css",
  ".svg": "image/svg+xml", ".woff2": "font/woff2", ".json": "application/json" };
const STREAM = { stream_id: "synthetic", title: "Synthetic broadcast", mud: "synth.example", mud_name: "Synth MUD", character: "Tester", state: "live" };
const API = {
  "/v1/streams": [STREAM],
  "/v1/clips": [{ clip_id: "clip1", title: "Synthetic clip", mud_name: "Synth MUD", duration_ms: 12000, frame_count: 13 }],
  "/v1/muds": [{ slug: "synth", name: "Synth MUD", domain: "synth.example", verified: true }],
};

/** The synthetic pairing routes. Nothing is approved, stored or sent anywhere. */
function pairing(pathname, code) {
  const [, kind, digits] = /^(WAIT|LEFT|SLOW)(\d\d)$/.exec(code.replace("-", "")) ?? [];
  const limited = { status: 429, retry: Number(digits), body: { code: "rate_limited" } };
  if (pathname === "/v1/device/approve") {
    return kind === "SLOW" ? limited : { status: 200, body: { ok: true, stream_id: "synthetic", watch_url: "/" } };
  }
  if (!kind) return { status: 404, body: { code: "not_found" } };
  if (kind === "WAIT") return limited;
  return { status: 200, body: { mud_name: "Synth MUD", character: "Tester", title: "Synthetic broadcast", delay_sec: 30,
    expires_in: kind === "LEFT" ? Number(digits) : 300 } };
}

export async function startServer(port = 0) {
  // apps/web/dist first: `make web` (and so `make test-a11y`) rebuilds only that, so dist/web may be stale.
  const app = [join(root, "apps/web/dist"), join(root, "dist/web")].find((d) => existsSync(join(d, "index.html")));
  const server = createServer(async (req, res) => {
    const { pathname } = new URL(req.url, "http://localhost");
    try {
      if (API[pathname]) {
        res.setHeader("content-type", "application/json");
        return res.end(JSON.stringify(API[pathname]));
      }
      if (pathname === "/auth/me") {
        res.setHeader("content-type", "application/json");
        return res.end(JSON.stringify({ authenticated: false, providers: [], dev_fallback: true }));
      }
      if (pathname.startsWith("/v1/device/")) {
        let sent = "";
        for await (const chunk of req) sent += chunk;
        const code = sent ? JSON.parse(sent).user_code : new URL(req.url, "http://localhost").searchParams.get("code");
        const { status, retry, body } = pairing(pathname, code ?? "");
        res.writeHead(status, { "content-type": "application/json", ...(retry && { "retry-after": retry }) });
        return res.end(JSON.stringify(body));
      }
      if (pathname === "/pair") {
        res.setHeader("content-type", "text/html; charset=utf-8");
        return res.end(await readFile(join(root, "web/pair.html")));
      }
      if (pathname === "/clip/clip1") {
        res.setHeader("content-type", "text/html; charset=utf-8");
        return res.end(await clipPage());
      }
      if (/^\/demo\/?$/.test(pathname) && app) {
        res.setHeader("content-type", "text/html; charset=utf-8");
        return res.end(await readFile(join(app, "index.html")));
      }
      if (pathname.startsWith("/v1/clips/") || pathname === "/v1/streams/synthetic/clip.mcast") return res.end(await readFile(join(app, "sample.mcast")));
      const [dir, path] = pathname.startsWith("/at/") ? [here, pathname === "/at/" ? "page.html" : pathname.slice(4)]
        : pathname.startsWith("/packages/") ? [join(root, "packages"), pathname.slice(10)]
        // Only `make site` stages the docs, into dist/web.
        : [pathname.startsWith("/docs/") ? join(root, "dist/web") : app ?? here, pathname.endsWith("/") ? `${pathname}index.html` : pathname];
      const file = normalize(join(dir, path));
      if (!file.startsWith(resolve(dir) + sep)) throw new Error("outside");
      let body = await readFile(file);
      if (dir === app && path === "/index.html") {
        body = String(body).replace("<head>", '<head><script src="/at/hub-stub.js"></script>');
      }
      res.setHeader("content-type", TYPES[extname(file)] ?? "application/octet-stream");
      res.end(body);
    } catch {
      res.statusCode = 404;
      res.end("Not found");
    }
  });
  await new Promise((ok, no) => { server.once("error", no); server.listen(port, "127.0.0.1", ok); });
  return { server, app, base: `http://127.0.0.1:${server.address().port}` };
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const { base, app } = await startServer(Number(process.argv[2]) || 8099);
  console.log(`Player test page: ${base}/at/`);
  console.log(app ? `App:              ${base}/` : "App: not built. Run `make web` for Part 2.");
  console.log(`Pairing:          ${base}/pair`);
  console.log("Press Ctrl+C to stop.");
}
