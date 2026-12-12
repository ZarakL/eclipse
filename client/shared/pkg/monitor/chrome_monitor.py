"""
Chrome Monitor — direct HTTP with TLS fingerprinting via tls-client (bogdanfinn).
Uses the same Chrome_120 JA3/JA4 fingerprint as the legacy Go-based monitor,
which passes Akamai's bot detection where curl_cffi gets captcha'd.

Protocol (stdout lines Go reads):
  [INFO] message
  [PROXY_SWITCH] old_ip -> new_ip — reason
  [SWEEP] n=N ok=N errors=N elapsed=Nms
  [INSTOCK] tcin|product_title          <- Go calls alertManager.PublishAlert
  [OOS] tcin                            <- TCIN reverted to OOS, cooldown started
  [ERROR] code=N tcin=T body=...        <- non-200 detail for debugging
"""

import argparse, asyncio, html as _html, json, os, random, sys, time

sys.stderr = sys.stdout
sys.stdout.reconfigure(line_buffering=True, encoding='utf-8', errors='replace')

try:
    import tls_client as _tls
except ImportError:
    print("[ERROR] tls-client not installed. Run: pip install tls-client", flush=True)
    sys.exit(1)

TLS_PROFILE = "chrome_120"

import random as _random


def _desktop_headers():
    return {
        "User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36",
        "Accept": "application/json",
        "Accept-Language": "en-US,en;q=0.9",
        "Accept-Encoding": "gzip, deflate, br, zstd",
        "referer": "https://www.target.com/",
        "origin": "https://www.target.com",
        "sec-ch-ua": '"Google Chrome";v="149", "Chromium";v="149", "Not)A;Brand";v="24"',
        "sec-ch-ua-mobile": "?0",
        "sec-ch-ua-platform": '"Windows"',
        "sec-fetch-dest": "empty",
        "sec-fetch-mode": "cors",
        "sec-fetch-site": "same-site",
    }


KEY  = "YOUR_API_KEY_HERE"
BASE = (
    "https://redsky.target.com/redsky_aggregations/v1/web/"
    "product_fulfillment_and_variation_hierarchy_v1"
    "?key={key}&is_bot=false&required_store_id=911&store_id=911"
    "&latitude=38.9072&longitude=-77.0369&state=VA&zip=22031"
    "&channel=WEB&tcin={tcin}&page=%2Fp%2FA-{tcin}"
)
PDP_URL = (
    "https://redsky.target.com/redsky_aggregations/v1/web/"
    "pdp_client_v1"
    "?key={key}&tcin={tcin}&store_id=911&zip=22031&state=VA"
    "&latitude=38.9072&longitude=-77.0369&pricing_store_id=911"
    "&channel=WEB&page=/p/A-{tcin}"
)

OOS_COOLDOWN_SEC = 10


def log(level, msg):
    try:
        print(f"[{level}] {msg}", flush=True)
    except (OSError, BrokenPipeError):
        sys.exit(0)


def parse_redsky(body_text):
    """Returns (availability_status, title) or ('UNKNOWN', '') on parse error."""
    try:
        d = json.loads(body_text)
        prod = d["data"]["product"]
        avail = prod["fulfillment"]["shipping_options"]["availability_status"]
        try:
            title = prod["item"]["product_description"]["title"]
        except (KeyError, TypeError):
            title = ""
        return avail, title
    except Exception:
        return "UNKNOWN", ""


def proxy_to_url(p):
    """Convert host:port:user:pass or socks5://host:port:user:pass to proxy URL."""
    if not p:
        return None
    if "://" in p:
        scheme, rest = p.split("://", 1)
        parts = rest.split(":")
        host, port = parts[0], parts[1]
        if len(parts) >= 4:
            return f"{scheme}://{parts[2]}:{parts[3]}@{host}:{port}"
        return f"{scheme}://{host}:{port}"
    parts = p.split(":")
    host, port = parts[0], parts[1]
    if len(parts) >= 4:
        return f"http://{parts[2]}:{parts[3]}@{host}:{port}"
    return f"http://{host}:{port}"


def proxy_ip(p):
    if not p:
        return "direct"
    if "://" in p:
        p = p.split("://", 1)[1]
    return p.split(":")[0]


def _sync_get(proxy_url, url, headers, timeout=10):
    """Synchronous GET with a fresh tls-client session (thread-safe, one-shot)."""
    session = _tls.Session(client_identifier=TLS_PROFILE, random_tls_extension_order=True)
    if proxy_url:
        session.proxies = {"http": proxy_url, "https": proxy_url}
    resp = session.get(url, headers=headers, timeout_seconds=timeout)
    return resp.status_code, resp.text


class ChromeMonitor:
    def __init__(self, tcins, proxies, delay_ms, resume_proxy=""):
        self.tcins        = tcins
        self.proxies      = proxies[:]
        self.resume_proxy = resume_proxy.strip()
        random.shuffle(self.proxies)
        self.delay_ms = max(100, delay_ms)

        self.prev_status    = {}
        self.alerted        = set()
        self.cooldown_until = {}

        self.proxy_idx = 0
        self._headers  = _desktop_headers()
        self._404_logged = set()

    def current_proxy(self):
        if not self.proxies:
            return None
        return self.proxies[self.proxy_idx % len(self.proxies)]

    def advance_proxy(self):
        self.proxy_idx += 1

    async def test_proxy(self, proxy_str):
        """Returns if proxy gets 200 from redsky; raises RuntimeError on failure."""
        ip = proxy_ip(proxy_str)
        log("INFO", f"Testing proxy {ip}...")
        purl = proxy_to_url(proxy_str)
        url = BASE.format(key=KEY, tcin=self.tcins[0])
        try:
            status, body = await asyncio.to_thread(_sync_get, purl, url, self._headers)
            if status == 200:
                return
            raise RuntimeError(f"Got HTTP {status} — proxy blocked")
        except RuntimeError:
            raise
        except Exception as e:
            raise RuntimeError(str(e)[:80])

    async def find_working_proxy(self):
        """Scan proxies until one returns 200 from redsky. Tries resume_proxy first."""
        if self.resume_proxy:
            ip = proxy_ip(self.resume_proxy)
            try:
                log("INFO", f"Trying last proxy {ip}...")
                await self.test_proxy(self.resume_proxy)
                log("PROXY_SWITCH", f"none -> {ip} (resumed)")
                log("PROXY_READY", self.resume_proxy)
                return self.resume_proxy
            except Exception as e:
                log("INFO", f"  {ip} no longer works ({str(e)[:60]}) — scanning list")
            finally:
                self.resume_proxy = ""

        total = len(self.proxies)
        tried = 0
        errors = []
        while tried < total:
            p  = self.current_proxy()
            ip = proxy_ip(p)
            try:
                await self.test_proxy(p)
                log("PROXY_SWITCH", f"none -> {ip} (confirmed 200)")
                log("PROXY_READY", p)
                return p
            except Exception as e:
                msg = str(e)[:80]
                errors.append(f"{ip}: {msg}")
                log("INFO", f"  {ip} failed ({msg}) — trying next")
                self.advance_proxy()
                tried += 1
        detail = "; ".join(errors[-5:])
        raise RuntimeError(f"No working proxy found after {total} attempts. Last: {detail}")

    async def fetch_product_infos(self):
        """One-time fetch of product name and image for each TCIN. Emits [PRODUCT] lines."""
        purl = proxy_to_url(self.current_proxy())

        async def fetch_one(tcin):
            url = PDP_URL.format(key=KEY, tcin=tcin)
            try:
                status, body = await asyncio.to_thread(_sync_get, purl, url, self._headers, 8)
                if status != 200:
                    return
                d = json.loads(body)
                prod = d["data"]["product"]
                item = prod.get("item") or {}
                name = (item.get("product_description") or {}).get("title", "")
                image_url = (
                    (item.get("enrichment") or {})
                    .get("image_info", {})
                    .get("primary_image", {})
                    .get("url", "")
                )
                name = _html.unescape(name).replace("|", " ").strip()
                if name or image_url:
                    log("PRODUCT", f"{tcin}|{name}|{image_url}")
            except Exception:
                pass
        await asyncio.gather(*[fetch_one(t) for t in self.tcins])

    async def switch_proxy(self, reason):
        old_ip = proxy_ip(self.current_proxy())
        self.advance_proxy()
        log("PROXY_SWITCH", f"{old_ip} -> scanning... ({reason})")
        new_proxy = await self.find_working_proxy()
        log("PROXY_SWITCH", f"Locked in {proxy_ip(new_proxy)}")
        log("PROXY_READY", new_proxy)

    def active_tcins(self):
        now = time.monotonic()
        return [t for t in self.tcins if now >= self.cooldown_until.get(t, 0)]

    async def sweep(self, tcins):
        """Concurrent fetch of all active TCINs through the current proxy."""
        purl = proxy_to_url(self.current_proxy())

        async def fetch(tcin):
            url = BASE.format(key=KEY, tcin=tcin)
            try:
                status, body = await asyncio.to_thread(_sync_get, purl, url, self._headers, 8)
                return {"tcin": tcin, "status": status, "body": body}
            except Exception as e:
                return {"tcin": tcin, "status": -1, "body": str(e)[:120]}

        return await asyncio.gather(*[fetch(t) for t in tcins])

    def handle_results(self, results):
        """Process sweep results. Returns True if a 403 was seen (triggers proxy switch)."""
        has_403 = False
        for r in results:
            tcin = r["tcin"]
            code = r["status"]
            body = r.get("body", "")

            if code == -1:
                log("ERROR", f"code=network_error tcin={tcin} body={body[:120]}")
                continue
            if code == 403:
                has_403 = True
                log("ERROR", f"code=403 tcin={tcin} body={body[:80]}")
                continue
            if code == 404:
                if tcin not in self._404_logged:
                    self._404_logged.add(tcin)
                    log("INFO", f"TCIN {tcin} — not found on Target (404), will keep checking")
                continue
            if code != 200:
                log("ERROR", f"code={code} tcin={tcin} body={body[:80]}")
                continue

            status_str, title = parse_redsky(body)
            is_in_stock  = status_str in ("IN_STOCK", "PRE_ORDER_SELLABLE")
            was_in_stock = tcin in self.alerted

            prev = self.prev_status.get(tcin)
            if status_str != prev:
                log("INFO", f"TCIN {tcin} | {title[:50]} | {prev or 'unknown'} -> {status_str}")
                self.prev_status[tcin] = status_str

            if is_in_stock and not was_in_stock:
                self.alerted.add(tcin)
                print(f"[INSTOCK] {tcin}|{title}", flush=True)
            elif not is_in_stock and was_in_stock:
                self.alerted.discard(tcin)
                self.cooldown_until[tcin] = time.monotonic() + OOS_COOLDOWN_SEC
                print(f"[OOS] {tcin}", flush=True)
                log("INFO", f"TCIN {tcin} went OOS — {OOS_COOLDOWN_SEC}s cooldown")

        return has_403

    async def run(self):
        log("INFO", f"Initializing fingerprint...")
        log("INFO", f"Starting — {len(self.tcins)} TCINs, {self.delay_ms}ms sweep interval")

        await self.find_working_proxy()
        log("INFO", f"Monitor running — sweeping {len(self.tcins)} TCINs every {self.delay_ms}ms")

        await self.fetch_product_infos()

        sweep_n = 0
        while True:
            t0     = time.monotonic()
            active = self.active_tcins()
            sweep_n += 1

            if active:
                try:
                    log("SWEEPING", "")
                    results   = await self.sweep(active)
                    has_403   = self.handle_results(results)
                    log("STATUS", f"in_stock={len(self.alerted)}")
                    ok_count  = sum(1 for r in results if r["status"] == 200)
                    err_count = len(results) - ok_count
                    elapsed   = int((time.monotonic() - t0) * 1000)
                    log("SWEEP", f"n={sweep_n} active={len(active)} ok={ok_count} err={err_count} elapsed={elapsed}ms")

                    if has_403:
                        try:
                            await self.switch_proxy("403 from redsky")
                        except Exception as e:
                            log("ERROR", f"Proxy switch failed: {e} — retrying in 10s")
                            await asyncio.sleep(10)
                        continue

                except Exception as e:
                    log("ERROR", f"Sweep exception: {str(e)[:120]}")
                    try:
                        await self.switch_proxy("sweep exception")
                    except Exception as e2:
                        log("ERROR", f"Proxy switch failed: {str(e2)[:80]} — retrying in 10s")
                        await asyncio.sleep(10)
                    continue

            elapsed_ms = (time.monotonic() - t0) * 1000
            wait_ms    = max(0.0, self.delay_ms - elapsed_ms)
            if wait_ms > 0:
                await asyncio.sleep(wait_ms / 1000)


async def main():
    p = argparse.ArgumentParser()
    p.add_argument("--tcins",         required=True)
    p.add_argument("--proxy-file",    required=True)
    p.add_argument("--delay-ms",      type=int, default=2000)
    p.add_argument("--chrome-path",   default="")
    p.add_argument("--resume-proxy",  default="")
    args = p.parse_args()

    tcins = [t.strip() for t in args.tcins.split(",") if t.strip()]
    if not tcins:
        log("ERROR", "No TCINs provided — exiting")
        sys.exit(1)

    proxies = []
    if args.proxy_file and os.path.exists(args.proxy_file):
        with open(args.proxy_file) as f:
            proxies = [ln.strip() for ln in f if ln.strip()]

    if not proxies:
        log("ERROR", f"No proxies loaded from {args.proxy_file!r} — exiting")
        sys.exit(1)

    log("INFO", f"Loaded {len(proxies)} proxies, {len(tcins)} TCINs")

    monitor = ChromeMonitor(tcins=tcins, proxies=proxies, delay_ms=args.delay_ms,
                             resume_proxy=args.resume_proxy)
    await monitor.run()


asyncio.run(main())
