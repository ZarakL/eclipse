"use strict";
const puppeteer = require("puppeteer-core");
const http = require("http");

// Shape header sidecar — matches the approach proven to work at 100% pass rate:
// blank page via page.setContent(), seed from localhost HTTP server, exposeFunction
// capture, no request interception, no StealthPlugin (Shape doesn't need it on blank page).

const POOL_SIZE = parseInt(process.env.POOL_SIZE || "5");
const PORT = parseInt(process.env.PORT || "3100");
const CHROME = process.env.PUPPETEER_EXECUTABLE_PATH || "";
const CHROME_UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36";

function makeRng(seed) {
  let s = seed >>> 0;
  return () => { s = Math.imul(s, 1664525) + 1013904223 >>> 0; return s / 0xFFFFFFFF; };
}

const GPU_LIST = [
  ["Google Inc. (Intel)",  "ANGLE (Intel, Intel(R) UHD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11-27.20.100.8681)"],
  ["Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1650 Direct3D11 vs_5_0 ps_5_0, D3D11-27.21.14.5638)"],
  ["Google Inc. (Intel)",  "ANGLE (Intel, Intel(R) HD Graphics 620 Direct3D11 vs_5_0 ps_5_0, D3D11-20.19.15.4835)"],
  ["Google Inc. (AMD)",    "ANGLE (AMD, AMD Radeon RX 580 Series Direct3D11 vs_5_0 ps_5_0, D3D11-27.20.14501.18003)"],
  ["Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 2060 Direct3D11 vs_5_0 ps_5_0, D3D11-27.21.14.5671)"],
  ["Google Inc. (Intel)",  "ANGLE (Intel, Intel(R) UHD Graphics 620 Direct3D11 vs_5_0 ps_5_0, D3D11-26.20.100.7870)"],
  ["Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1060 3GB Direct3D11 vs_5_0 ps_5_0, D3D11-27.21.14.5167)"],
  ["Google Inc. (Intel)",  "ANGLE (Intel, Intel(R) Iris Xe Graphics Direct3D11 vs_5_0 ps_5_0, D3D11-30.0.101.1660)"],
  ["Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 970 Direct3D11 vs_5_0 ps_5_0, D3D11-27.21.14.5167)"],
  ["Google Inc. (AMD)",    "ANGLE (AMD, AMD Radeon RX 5700 XT Direct3D11 vs_5_0 ps_5_0, D3D11-27.20.14501.28003)"],
  ["Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11-30.0.15.1179)"],
  ["Google Inc. (AMD)",    "ANGLE (AMD, AMD Radeon RX 6700 XT Direct3D11 vs_5_0 ps_5_0, D3D11-30.0.14011.2006)"],
  ["Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1660 Super Direct3D11 vs_5_0 ps_5_0, D3D11-27.21.14.5671)"],
  ["Google Inc. (Intel)",  "ANGLE (Intel, Intel(R) UHD Graphics 770 Direct3D11 vs_5_0 ps_5_0, D3D11-31.0.101.4692)"],
  ["Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce RTX 4060 Direct3D11 vs_5_0 ps_5_0, D3D11-31.0.15.3598)"],
];
const SCREENS = [
  [1920,1080,1920,1040],[1920,1080,1920,1040],[1920,1080,1920,1040],
  [2560,1440,2560,1400],[1366,768,1366,728],[1440,900,1440,860],
  [1600,900,1600,860],[1280,800,1280,760],[2560,1600,2560,1560],
  [1920,1200,1920,1160],[3840,2160,3840,2120],[1680,1050,1680,1010],
];
const HW_CONC = [4,4,6,6,8,8,8,8,10,12,16,20];
const DEV_MEM = [4,4,8,8,8,8,16,16];
const TZ_OFF  = [300,300,300,360,420,480];

// Concurrency limiter
let _active = 0;
const _queue = [];
function acquire() {
  return new Promise(resolve => {
    if (_active < POOL_SIZE) { _active++; resolve(); }
    else _queue.push(resolve);
  });
}
function release() {
  if (_queue.length > 0) { _queue.shift()(); }
  else { _active--; }
}
function stats() { return { pool: POOL_SIZE, busy: _active, queued: _queue.length }; }

let _browser = null;
let _reqCounter = 0;

async function generateHeaders({ bootText, seedJsText, nonce, targetUrl, seed: seedOverride }) {
  const reqId = _reqCounter++;
  // Use caller-provided seed for session-consistent fingerprints; random otherwise.
  const seed = (seedOverride !== undefined)
    ? (seedOverride >>> 0)
    : (reqId * 1000003) ^ ((Date.now() & 0xFFFFF) * 7);
  const rng = makeRng(seed);

  const gpu    = GPU_LIST[Math.floor(rng() * GPU_LIST.length)];
  const scr    = SCREENS[Math.floor(rng() * SCREENS.length)];
  const hwConc = HW_CONC[Math.floor(rng() * HW_CONC.length)];
  const devMem = DEV_MEM[Math.floor(rng() * DEV_MEM.length)];
  const tzOff  = TZ_OFF[Math.floor(rng() * TZ_OFF.length)];
  const cnvR   = Math.floor(rng() * 256);
  const cnvG   = Math.floor(rng() * 256);
  const cnvB   = Math.floor(rng() * 256);
  const cnvX   = Math.floor(rng() * 200) + 5;
  const cnvY   = Math.floor(rng() * 50) + 5;

  const fingerprint = {
    gpu: gpu[1].match(/\(([^,]+)/)?.[1]?.trim() || gpu[0],
    screen: `${scr[0]}x${scr[1]}`,
    hwConc, devMem, tzOff,
  };

  // Start a per-request localhost seed server with CORS headers so the blank page
  // (null origin) can load the seed. This matches the proven shape_runner6.js approach.
  const seedSrv = await new Promise((resolve, reject) => {
    const s = http.createServer((req, res) => {
      res.writeHead(200, {
        "Content-Type": "application/javascript; charset=utf-8",
        "Access-Control-Allow-Origin": "*",
        "Cache-Control": "no-cache",
      });
      res.end(seedJsText);
    });
    s.on("error", reject);
    s.listen(0, "127.0.0.1", () => resolve(s));
  });
  const seedPort = seedSrv.address().port;

  // Patch the boot text to load seed from our localhost server instead of CDN.
  // Also embed nonce directly and null out script.src so Shape can't self-reference.
  const localSeedUrl = `http://127.0.0.1:${seedPort}/ssx.mod.js`;
  const patchedBoot = bootText
    .replace(/https:\/\/assets\.targetimg1\.com\/ssx\/ssx\.mod\.js\?seed=[^"&\s]+/g, localSeedUrl)
    .replace(/document\.currentScript&&document\.currentScript\.nonce\|\|/g, `"${nonce || ""}"||`)
    .replace(/\(s\|\|\{\}\)&&\(s\|\|\{\}\)\.src\|\|null/g, "null");

  const page = await _browser.newPage();
  const capturedHeaders = {};

  try {
    // Fingerprint patches applied before page content runs
    await page.evaluateOnNewDocument(
      (gpuVendor, gpuRenderer, scrW, scrH, scrAH, hwConc, devMem, tzOff, cnvR, cnvG, cnvB, cnvX, cnvY) => {
        Object.defineProperty(navigator, "webdriver", { get: () => false });
        Object.defineProperty(navigator, "languages", { get: () => ["en-US", "en"] });
        Object.defineProperty(navigator, "hardwareConcurrency", { get: () => hwConc });
        try { Object.defineProperty(navigator, "deviceMemory", { get: () => devMem }); } catch(e) {}

        const _canvasCache = new WeakMap();
        const origToDataURL = HTMLCanvasElement.prototype.toDataURL;
        HTMLCanvasElement.prototype.toDataURL = function(...args) {
          if (!_canvasCache.has(this) && this.width > 20 && this.height > 20) {
            const ctx = this.getContext("2d");
            if (ctx) {
              const prev = ctx.globalAlpha;
              ctx.globalAlpha = 0.005;
              ctx.fillStyle = `rgb(${cnvR},${cnvG},${cnvB})`;
              ctx.fillRect(Math.min(cnvX, this.width-1), Math.min(cnvY, this.height-1), 1, 1);
              ctx.globalAlpha = prev;
            }
            _canvasCache.set(this, true);
          }
          return origToDataURL.apply(this, args);
        };

        const patchWebGL = (proto) => {
          const orig = proto.getParameter;
          proto.getParameter = function(param) {
            if (param === 0x1F00) return gpuVendor;
            if (param === 0x1F01) return gpuRenderer;
            if (param === 0x9245) return gpuVendor;
            if (param === 0x9246) return gpuRenderer;
            return orig.call(this, param);
          };
          const origExt = proto.getExtension;
          proto.getExtension = function(name) {
            if (name === "WEBGL_debug_renderer_info")
              return { UNMASKED_VENDOR_WEBGL: 0x9245, UNMASKED_RENDERER_WEBGL: 0x9246 };
            return origExt.call(this, name);
          };
        };
        if (typeof WebGLRenderingContext !== "undefined") patchWebGL(WebGLRenderingContext.prototype);
        if (typeof WebGL2RenderingContext !== "undefined") patchWebGL(WebGL2RenderingContext.prototype);

        try {
          Object.defineProperty(window, "screen", {
            configurable: true,
            get: () => ({ width: scrW, height: scrH, availWidth: scrW, availHeight: scrAH, colorDepth: 24, pixelDepth: 24 }),
          });
        } catch(e) {}

        Date.prototype.getTimezoneOffset = function() { return tzOff; };
      },
      gpu[0], gpu[1], scr[0], scr[1], scr[3], hwConc, devMem, tzOff, cnvR, cnvG, cnvB, cnvX, cnvY
    );

    await page.setViewport({ width: scr[0], height: scr[1] });
    await page.setUserAgent(CHROME_UA, {
      architecture: "x86", bitness: "64",
      brands: [
        { brand: "Not:A-Brand", version: "8" },
        { brand: "Chromium", version: "136" },
        { brand: "Google Chrome", version: "136" },
      ],
      fullVersionList: [
        { brand: "Not:A-Brand", version: "8.0.0.0" },
        { brand: "Chromium", version: "136.0.7000.0" },
        { brand: "Google Chrome", version: "136.0.7000.0" },
      ],
      mobile: false, model: "", platform: "Windows", platformVersion: "10.0.0", wow64: false,
    });

    // Load a blank page with no scripts — Shape WASM doesn't check window.location in Chrome
    await page.setContent(
      "<!DOCTYPE html><html><head><title>Target : Login</title></head><body><div id=\"app\"></div></body></html>",
      { waitUntil: "domcontentloaded" }
    );

    // exposeFunction creates a Node.js callback accessible from page JS.
    // Used for Shape header capture instead of evaluateOnNewDocument hook so
    // the capture is synchronous with Node.js (no polling of window.__shapeCaptured needed).
    await page.exposeFunction("__captureHeader", (name, value) => {
      const ln = String(name).toLowerCase();
      if (ln.startsWith("x-gyjwza5z-")) capturedHeaders[ln] = value;
    });

    // Inject XHR hook as late-executed code (after setContent, before boot)
    await page.evaluate(() => {
      const orig = XMLHttpRequest.prototype.setRequestHeader;
      XMLHttpRequest.prototype.setRequestHeader = function(name, value) {
        window.__captureHeader(name, value);
        return orig.call(this, name, value);
      };
    });

    // Inject the patched boot script inline (not via src= so it runs synchronously).
    // The boot will dynamically load the seed from our localhost server.
    const t0 = Date.now();
    await page.evaluate((boot) => {
      const el = document.createElement("script");
      el.textContent = boot;
      document.head.appendChild(el);
    }, patchedBoot);
    console.log(`[shape-svc] req${reqId} boot injected, seed server at :${seedPort}`);

    // Wait for Shape WASM to initialize from the seed script
    await new Promise(r => setTimeout(r, 4000));

    // Fire a fake XHR to the target endpoint — Shape hooks into it and sets x-gyjwza5z-* headers.
    // The XHR will fail due to CORS (blank page origin rejected), but headers are captured
    // synchronously in setRequestHeader before the network request fires.
    await page.evaluate((url) => {
      try {
        const xhr = new XMLHttpRequest();
        xhr.open("POST", url);
        xhr.setRequestHeader("Content-Type", "application/json");
        xhr.setRequestHeader("Accept", "application/json");
        xhr.send(JSON.stringify({ username: "test@example.com", device_info: {} }));
      } catch(e) {}
    }, targetUrl);

    await new Promise(r => setTimeout(r, 2000));

    const elapsed = Date.now() - t0;
    const count = Object.keys(capturedHeaders).length;
    const bLen = (capturedHeaders["x-gyjwza5z-b"] || "").length;
    console.log(`[shape-svc] req${reqId} captured ${count} shape headers in ${elapsed}ms, fp=screen:${fingerprint.screen} -b_len:${bLen}`);
    return { headers: capturedHeaders, fingerprint, elapsed };
  } finally {
    await page.close().catch(() => {});
    seedSrv.close();
  }
}

// Fetch a URL using Node's built-in https module and return response body as string.
function httpsGet(url, extraHeaders) {
  return new Promise((resolve, reject) => {
    const https = require("https");
    const parsed = new URL(url);
    const opts = {
      hostname: parsed.hostname,
      path: parsed.pathname + parsed.search,
      headers: Object.assign({ "User-Agent": CHROME_UA, "Accept": "*/*" }, extraHeaders || {}),
    };
    https.get(opts, (res) => {
      let body = "";
      res.on("data", d => { body += d; });
      res.on("end", () => resolve(body));
    }).on("error", reject);
  });
}

// Run one throw-away generate cycle so V8 JIT-compiles the Shape WASM before
// real requests arrive. Without this, the first 1-2 real pages cold-start the
// WASM compiler and produce lower-quality tokens that Shape tends to block.
async function warmupBrowser() {
  console.log("[shape-svc] running warmup (JIT pre-compile)...");
  try {
    const bootText = await httpsGet("https://assets.targetimg1.com/ssx/ssx.mod.js?async");
    const seedMatch = bootText.match(/u="(https:\/\/[^"]+)"/);
    const nonceMatch = bootText.match(/\|\|"([A-Za-z0-9+/=_\-]{20,40})"/);
    const nonce = nonceMatch ? nonceMatch[1] : "";
    const seedJsText = seedMatch ? await httpsGet(seedMatch[1]) : "";
    await generateHeaders({
      bootText, seedJsText, nonce,
      targetUrl: "https://gsp.target.com/gsp/authentications/v1/passwordless_preauthentications",
    });
    console.log("[shape-svc] warmup complete — WASM JIT ready");
  } catch (e) {
    console.log(`[shape-svc] warmup failed (non-fatal): ${e.message}`);
  }
}

async function main() {
  if (!CHROME) {
    console.error("[shape-svc] PUPPETEER_EXECUTABLE_PATH not set — Chrome path required");
    process.exit(1);
  }

  console.log(`[shape-svc] starting pool=${POOL_SIZE} port=${PORT}`);

  _browser = await puppeteer.launch({
    headless: true,
    executablePath: CHROME,
    args: [
      "--no-sandbox", "--disable-setuid-sandbox",
      "--disable-blink-features=AutomationControlled",
      "--disable-dev-shm-usage", "--disable-extensions",
      "--no-first-run", "--disable-default-apps",
      "--disable-background-networking", "--mute-audio",
    ],
    ignoreDefaultArgs: ["--enable-automation"],
  });

  console.log(`[shape-svc] browser ready`);
  await warmupBrowser();

  const server = http.createServer((req, res) => {
    if (req.method === "GET" && req.url === "/health") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ ok: true, ...stats() }));
      return;
    }
    if (req.method !== "POST" || req.url !== "/headers") {
      res.writeHead(404); res.end("not found"); return;
    }
    let body = "";
    req.on("data", d => body += d);
    req.on("end", async () => {
      try {
        const inp = JSON.parse(body);
        if (!inp.bootText || !inp.seedJsText || !inp.targetUrl) {
          res.writeHead(400, { "Content-Type": "application/json" });
          res.end(JSON.stringify({ error: "missing bootText, seedJsText, or targetUrl" }));
          return;
        }
        await acquire();
        try {
          const { headers, fingerprint, elapsed } = await generateHeaders(inp);
          if (!Object.keys(headers).some(k => k.endsWith("-a"))) {
            res.writeHead(500, { "Content-Type": "application/json" });
            res.end(JSON.stringify({ error: "Shape did not init — no -a header", elapsed }));
          } else {
            res.writeHead(200, { "Content-Type": "application/json" });
            res.end(JSON.stringify({ headers, fingerprint, elapsed }));
          }
        } finally {
          release();
        }
      } catch (e) {
        res.writeHead(500, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ error: e.message }));
      }
    });
  });

  server.listen(PORT, "127.0.0.1", () => {
    console.log(`[shape-svc] ready http://127.0.0.1:${PORT}`);
  });

  process.on("SIGTERM", async () => {
    server.close();
    await _browser.close();
    process.exit(0);
  });
}

main().catch(e => {
  console.error("[shape-svc] fatal:", e.message);
  process.exit(1);
});
