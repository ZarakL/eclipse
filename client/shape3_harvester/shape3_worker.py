"""
Shape 3 Camoufox harvest worker — Eclipse sidecar process.

One process handles all N workers (asyncio coroutines). Each worker runs an
infinite loop of Camoufox sessions, writing one shape3_h*.json file per
captured envelope to --temp-dir. The file watcher in Eclipse's harvest_processor
picks them up and imports them into the cookie pool.

Usage (production — spawned by Eclipse manager):
    shape3_worker.exe
        --proxies host:port:user:pass[,host:port:user:pass,...]
        --workers N
        --temp-dir C:\\path\\to\\eclipse_harvests
        --cookie-ttl-seconds 14400
        --captures-per-session 5
        --peak-concurrent N

    shape3_worker.exe --check
        Exit 0 if Camoufox Firefox is installed, 1 if not.

    shape3_worker.exe --setup
        Download Camoufox Firefox to AppData (first-time setup).
        Prints progress lines for Go to capture and forward to UI.

All imported modules are available after PyInstaller bundling. geoip is
intentionally disabled so the GeoLite2 DB (~63MB) can be excluded from the
bundle, keeping the exe size manageable.
"""

from __future__ import annotations

import argparse
import asyncio
import json
import os
import random
import re
import shutil
import signal
import sys
import threading
import time
import uuid
from typing import Any, Dict, List, Optional, Tuple

from browserforge.fingerprints.generator import Screen as BFScreen

# ── Playwright runtime patch ─────────────────────────────────────────────────

_COREBUNDLE_GUARD = "(pageError.location||{url:''}).url"


def _patch_playwright_corebundle() -> None:
    """Null-guard pageError.location in the Playwright Node.js driver.

    Firefox extension errors fire Page.uncaughtException with no location field.
    Playwright's FFPage._onUncaughtError crashes accessing pageError.location.url
    when location is undefined.

    CI (patch_corebundle.py) patches coreBundle.js before PyInstaller bundles it,
    so this function normally hits the guard immediately.  It runs as a fallback
    in case the bundle was built without the CI patch.
    """
    try:
        import playwright as _pw
        pkg_dir = os.path.dirname(_pw.__file__)

        bundle = os.path.join(pkg_dir, "driver", "package", "lib", "coreBundle.js")
        if not os.path.exists(bundle):
            print(f"[shape3] coreBundle.js not found at {bundle}", flush=True)
            return

        with open(bundle, "r", encoding="utf-8", errors="replace") as f:
            content = f.read()

        if _COREBUNDLE_GUARD in content:
            print("[shape3] coreBundle.js already patched", flush=True)
            return

        patched = (content
                   .replace("url: pageError.location.url,",
                            "url: (pageError.location||{url:''}).url,")
                   .replace("line: pageError.location.lineNumber,",
                            "line: (pageError.location||{lineNumber:0}).lineNumber,")
                   # column is the last property — no trailing comma
                   .replace("column: pageError.location.columnNumber",
                            "column: (pageError.location||{columnNumber:0}).columnNumber")
                   .replace("url:pageError.location.url,",
                            "url:(pageError.location||{url:''}).url,")
                   .replace("line:pageError.location.lineNumber,",
                            "line:(pageError.location||{lineNumber:0}).lineNumber,")
                   .replace("column:pageError.location.columnNumber",
                            "column:(pageError.location||{columnNumber:0}).columnNumber"))

        if patched == content:
            print(f"[shape3] Warning: coreBundle.js patterns not found in {bundle}", flush=True)
            return

        with open(bundle, "w", encoding="utf-8") as f:
            f.write(patched)
        print(f"[shape3] Patched coreBundle.js ({bundle})", flush=True)

    except Exception as e:
        print(f"[shape3] Warning: playwright patch failed: {e}", flush=True)


# ── Camoufox Firefox setup check / download ─────────────────────────────────

def _check_firefox() -> bool:
    """Return True if Camoufox Firefox binary is installed and accessible."""
    try:
        from camoufox.pkgman import launch_path
        path = launch_path()
        return os.path.exists(path)
    except Exception:
        return False


def _run_setup() -> None:
    """Download Camoufox Firefox (first-time setup). Streams progress to stdout."""
    print("[shape3 setup] Checking Camoufox Firefox installation...", flush=True)
    if _check_firefox():
        print("[shape3 setup] Firefox already installed.", flush=True)
        return

    print("[shape3 setup] Firefox not found — downloading now (first-time setup, ~100MB)...", flush=True)
    print("[shape3 setup] This only happens once. Do not close Eclipse.", flush=True)

    try:
        from camoufox.pkgman import CamoufoxFetcher
        fetcher = CamoufoxFetcher()
        fetcher.install()
        print("[shape3 setup] Firefox installed successfully.", flush=True)
    except Exception as e:
        print(f"[shape3 setup] install() failed ({e}), trying subprocess fallback...", flush=True)
        import subprocess
        result = subprocess.run(
            [sys.executable, "-m", "camoufox", "fetch"],
            capture_output=False,
        )
        if result.returncode != 0:
            print(f"[shape3 setup] ERROR: camoufox fetch failed (exit {result.returncode})", flush=True)
            sys.exit(1)
        print("[shape3 setup] Firefox installed successfully.", flush=True)


# ── Constants matching eclipse_helpers.py / harvest_session.py ──────────────

PRODUCT_URL = (
    "https://www.target.com/p/-/A-47802439"
)
SKU = "47802439"
SHAPE_HEADER_RE = re.compile(r"^x-gyjwza5z-.*$", re.IGNORECASE)

SHAPE_OWNED_COOKIE_NAMES = {
    "3YCzT93n",
    "TealeafAkaSid",
    "ak_bmsc",
    "bm_sv",
    "bm_sz",
    "_abck",
}

# Third-party tracking/analytics domains to block.
# Shape/Akamai/carts/Target core stays OFF this list.
_BLOCKED_DOMAINS = (
    "doubleclick.net", "googletagmanager.com", "google-analytics.com",
    "googleadservices.com", "googlesyndication.com", "criteo.com", "criteo.net",
    "facebook.com", "facebook.net", "connect.facebook", "linkedin.com",
    "bing.com", "adsystem.amazon", "adnxs.com", "doubleverify.com",
    "chartbeat.com", "chartbeat.net", "newrelic.com", "nr-data.net",
    "segment.io", "segment.com", "branch.io", "bizible.com",
    "fullstory.com", "fullstory.net", "collector-", "px-cloud.net",
    "tiktok.com", "tiktokcdn.com", "snapchat.com", "sc-static.net",
    "pinterest.com", "pinimg.com", "hotjar.com", "mouseflow.com", "optimizely.com",
)

FF135_UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:135.0) Gecko/20100101 Firefox/135.0"

_SCREEN_SIZES = [
    (1920, 1080),
    (1920, 1200),
    (2560, 1440),
    (2560, 1600),
    (1440, 900),
    (1366, 768),
    (1280, 800),
    (1600, 900),
    (1680, 1050),
    (1280, 1024),
]


# ── Startup cleanup ─────────────────────────────────────────────────────────

def _cleanup_ubo_if_corrupted() -> None:
    """Delete the camoufox UBO addon dir if it exists but is missing manifest.json.
    Partial extractions left by a crashed previous run cause [WinError 183] on
    the next startup when multiple workers race to re-extract to the same path."""
    localappdata = os.environ.get("LOCALAPPDATA", "")
    if not localappdata:
        return
    ubo_dir = os.path.join(localappdata, "camoufox", "camoufox", "Cache", "addons", "UBO")
    if os.path.isdir(ubo_dir) and not os.path.exists(os.path.join(ubo_dir, "manifest.json")):
        try:
            shutil.rmtree(ubo_dir)
            print("[shape3] Cleared incomplete UBO addon dir — will re-download on first launch", flush=True)
        except Exception as e:
            print(f"[shape3] Warning: could not clear UBO dir: {e}", flush=True)


# ── Proxy distribution ───────────────────────────────────────────────────────

def _distribute_proxies(proxy_list: List[str], n_workers: int) -> List[List[str]]:
    """
    Assign proxies to workers with no sharing when possible.
    If len(proxy_list) >= n_workers, each worker gets distinct proxies.
    If len(proxy_list) < n_workers, proxies are distributed round-robin
    so consecutive workers get different ones where available.

    Returns list of length n_workers, each entry is a list of proxy strings
    assigned to that worker (rotated within). Empty proxy list → all workers
    get no proxy (localhost).
    """
    if not proxy_list:
        return [[] for _ in range(n_workers)]

    buckets: List[List[str]] = [[] for _ in range(n_workers)]
    for i, p in enumerate(proxy_list):
        buckets[i % n_workers].append(p)
    return buckets


def _parse_proxy_str(s: str) -> Optional[Dict[str, str]]:
    """
    Parse 'host:port:user:pass' or 'host:port' into a Camoufox proxy dict.
    Returns None for empty/invalid strings.
    """
    if not s:
        return None
    parts = s.strip().split(":")
    if len(parts) < 2:
        return None
    host, port = parts[0], parts[1]
    if len(parts) == 4:
        user, pw = parts[2], parts[3]
        return {"server": f"http://{host}:{port}", "username": user, "password": pw}
    return {"server": f"http://{host}:{port}"}


def _proxy_for_file(proxy_str: str) -> Optional[Dict[str, str]]:
    """Build the proxy dict for the harvest file metadata."""
    if not proxy_str:
        return None
    parts = proxy_str.strip().split(":")
    if len(parts) < 2:
        return None
    d: Dict[str, str] = {"host": parts[0], "port": parts[1]}
    if len(parts) >= 4:
        d["username"] = parts[2]
        d["password"] = parts[3]
    return d


# ── Single-session harvest ────────────────────────────────────────────────────

async def _harvest_session(
    browser,
    proxy: Optional[Dict[str, str]],
    worker_id: int,
    n_per_session: int,
    inter_click_delay_s: float,
    per_capture_timeout_s: float,
    shape_ready_timeout_s: float,
    min_shape_headers: int,
    silent: bool,
) -> List[Dict[str, Any]]:
    """
    Run one Camoufox context+page session, yielding up to n_per_session
    captured envelopes (as raw dicts ready for JSON serialisation).
    Returns list of envelope dicts (may be shorter than n_per_session on error).
    """
    def _log(msg: str) -> None:
        if not silent:
            print(f"[w{worker_id}] {msg}", flush=True)

    captured_box: List[Dict] = []
    captured_flag = [False]
    armed_flag = [False]
    resp_cookies: Dict[str, Dict[str, Any]] = {}

    ctx_kwargs: Dict[str, Any] = {}
    if proxy:
        ctx_kwargs["proxy"] = proxy

    context = await browser.new_context(**ctx_kwargs)
    page = await context.new_page()
    # Prevent uncaught JS errors on the page from propagating to Firefox's internal
    # error reporter. Without this, errors without location info (common when proxies
    # cause network failures) reach FFPage._onUncaughtError in the Playwright Node.js
    # driver and crash it — killing the browser and flooding logs with
    # "Connection closed while reading from the driver" on every in-flight route.
    await page.add_init_script(
        "window.onerror=function(){return true;};"
        "window.onunhandledrejection=function(e){e.preventDefault();};"
    )
    results: List[Dict[str, Any]] = []

    try:
        def _on_response(response):
            """Capture Set-Cookie headers for shape-owned cookies (esp. 3YCzT93n from SSX)."""
            url = response.url
            if "target" not in url:
                return
            try:
                raw_sc = response.headers.get("set-cookie", "")
            except Exception:
                return
            if not raw_sc:
                return
            for sc_line in raw_sc.split("\n"):
                sc_line = sc_line.strip()
                if not sc_line:
                    continue
                eq = sc_line.find("=")
                if eq < 1:
                    continue
                cname = sc_line[:eq].strip()
                if cname not in SHAPE_OWNED_COOKIE_NAMES:
                    continue
                semi = sc_line.find(";", eq)
                cval = sc_line[eq + 1 : semi] if semi > 0 else sc_line[eq + 1 :]
                domain = ".target.com"
                path = "/"
                secure = False
                http_only = False
                same_site = "Lax"
                attrs = sc_line[semi + 1 :].split(";") if semi > 0 else []
                for part in attrs:
                    part = part.strip()
                    pl = part.lower()
                    if pl.startswith("domain="):
                        domain = part.split("=", 1)[1].strip()
                        if domain and not domain.startswith("."):
                            domain = "." + domain
                    elif pl.startswith("path="):
                        path = part.split("=", 1)[1].strip()
                    elif pl == "secure":
                        secure = True
                    elif pl == "httponly":
                        http_only = True
                    elif pl.startswith("samesite="):
                        same_site = part.split("=", 1)[1].strip().capitalize()
                resp_cookies[cname] = {
                    "name": cname, "value": cval,
                    "domain": domain, "path": path,
                    "secure": secure, "httpOnly": http_only,
                    "sameSite": same_site,
                }

        page.on("response", _on_response)

        async def handle_route(route):
            try:
                req = route.request
                url = req.url
                method = req.method

                # Block shape-header-bearing endpoints unconditionally.
                if "gsp.target.com" in url:
                    return await route.abort("blockedbyclient")
                if "api.target.com" in url:
                    return await route.abort("blockedbyclient")

                # Block third-party trackers/analytics.
                for domain in _BLOCKED_DOMAINS:
                    if domain in url:
                        return await route.abort("blockedbyclient")

                # CORS preflight must pass so browser issues the real POST.
                if method == "OPTIONS" and "carts.target.com" in url:
                    return await route.continue_()

                is_cart_post = "carts.target.com" in url and method == "POST"
                if is_cart_post and armed_flag[0] and not captured_flag[0]:
                    try:
                        headers = dict(req.headers)
                        captured_box.append({
                            "headers": headers,
                            "post_data": req.post_data,
                            "user_agent": headers.get("user-agent", FF135_UA),
                            # The literal Cookie header Camoufox sent with this POST —
                            # shape-owned cookies are extracted from here for the overlay,
                            # not from context.cookies(), matching the working standalone test.
                            "cookie_header": headers.get("cookie") or headers.get("Cookie") or "",
                        })
                        captured_flag[0] = True
                    finally:
                        return await route.abort("blockedbyclient")

                if is_cart_post:
                    return await route.abort("blockedbyclient")

                return await route.continue_()
            except Exception:
                # Browser closed while route was pending — suppress the
                # "Connection closed while reading from the driver" flood.
                pass

        await context.route("**/*", handle_route)

        # ── Navigate to product page ──
        _log("navigating to product page")
        last_err = None
        for attempt in range(1, 4):
            try:
                await page.goto(PRODUCT_URL, timeout=60_000, wait_until="domcontentloaded")
                last_err = None
                break
            except Exception as e:
                last_err = e
                msg = str(e)
                if any(k in msg for k in ("NS_ERROR", "Timeout", "timeout", "Target closed", "navigation")):
                    _log(f"goto attempt {attempt} failed: {type(e).__name__}, retrying")
                    await page.wait_for_timeout(1500)
                else:
                    raise
        if last_err is not None:
            _log(f"goto failed 3x, abandoning session")
            return results

        # ── Inject shape-owned cookies captured from Set-Cookie response headers ──
        jar_names = set()
        try:
            jar_names = {c["name"] for c in await context.cookies()}
        except Exception:
            pass
        to_inject = [
            v for k, v in resp_cookies.items() if k not in jar_names and v.get("value")
        ]
        if to_inject:
            try:
                await context.add_cookies(to_inject)
                injected = [c["name"] for c in to_inject]
                _log(f"injected {len(to_inject)} shape cookies: {injected}")
            except Exception as e:
                _log(f"cookie injection failed: {e}")

        # ── Wait for Shape JS readiness (3YCzT93n cookie) ──
        shape_ready_at = time.time() + shape_ready_timeout_s
        while time.time() < shape_ready_at:
            cookies_now = await context.cookies()
            if any(c.get("name") == "3YCzT93n" for c in cookies_now):
                break
            await page.wait_for_timeout(150)

        # ── Dismiss PX HoldCaptcha overlay if present ──
        try:
            removed = await page.evaluate("""() => {
                const el = document.getElementById('px-captcha-modal');
                if (el) { el.remove(); return true; }
                return false;
            }""")
            if removed:
                _log("dismissed PX captcha overlay")
                await page.wait_for_timeout(500)
        except Exception:
            pass

        # ── Select a fulfillment tab if ATC isn't already visible ──
        try:
            has_atc = await page.evaluate("""() => {
                return Array.from(document.querySelectorAll('button')).some(b => {
                    const t = (b.innerText || '').toLowerCase();
                    return t.includes('add to cart') && !b.disabled;
                });
            }""")
            if not has_atc:
                tab_clicked = await page.evaluate("""() => {
                    const btns = Array.from(document.querySelectorAll('button'));
                    const priorities = ['shipping', 'delivery', 'pickup'];
                    for (const label of priorities) {
                        for (const b of btns) {
                            const t = (b.innerText || '').trim().toLowerCase();
                            if (t === label && !b.disabled) {
                                b.click();
                                return label;
                            }
                        }
                    }
                    return null;
                }""")
                if tab_clicked:
                    _log(f"clicked '{tab_clicked}' fulfillment tab")
                    await page.wait_for_timeout(3000)
        except Exception as e:
            _log(f"fulfillment tab check failed: {e}")

        # ── Wait for ATC button ──
        try:
            await page.wait_for_function(
                """() => {
                    const btns = Array.from(document.querySelectorAll('button'));
                    return btns.some(b => {
                        const t = (b.innerText || b.textContent || '').toLowerCase();
                        const a = (b.getAttribute('aria-label') || '').toLowerCase();
                        return (t.includes('add to cart') || a.includes('add to cart')) && !b.disabled;
                    });
                }""",
                timeout=15_000,
            )
        except Exception:
            _log("ATC button never appeared, abandoning session")
            return results

        _log(f"page ready, clicking {n_per_session} times")
        consecutive_misses = 0

        for capture_idx in range(n_per_session):
            captured_flag[0] = False
            armed_flag[0] = True

            # JS click — avoids actionability checks each iteration.
            try:
                clicked = await page.evaluate(
                    """() => {
                        const btns = Array.from(document.querySelectorAll('button'));
                        for (const b of btns) {
                            const t = (b.innerText || b.textContent || '').toLowerCase();
                            const a = (b.getAttribute('aria-label') || '').toLowerCase();
                            if ((t.includes('add to cart') || a.includes('add to cart')) && !b.disabled) {
                                b.scrollIntoView({block: 'center'});
                                b.click();
                                return true;
                            }
                        }
                        return false;
                    }"""
                )
                if not clicked:
                    _log(f"capture {capture_idx + 1}: no ATC button, ending session")
                    break
            except Exception as e:
                _log(f"capture {capture_idx + 1}: click error: {e}")
                break

            deadline = time.time() + per_capture_timeout_s
            while not captured_flag[0]:
                if time.time() > deadline:
                    break
                await page.wait_for_timeout(100)

            if not captured_flag[0]:
                consecutive_misses += 1
                _log(f"capture {capture_idx + 1}: miss ({consecutive_misses})")
                if consecutive_misses >= 3:
                    _log("3 consecutive misses, ending session")
                    break
                await page.wait_for_timeout(int(inter_click_delay_s * 1000))
                continue

            consecutive_misses = 0
            cap = captured_box[-1]
            shape_count = sum(1 for k in cap["headers"] if SHAPE_HEADER_RE.match(k))

            if shape_count < min_shape_headers:
                _log(f"capture {capture_idx + 1}: partial ({shape_count} shape hdrs), discarding")
                await page.wait_for_timeout(int(inter_click_delay_s * 1000))
                continue

            # Snapshot full cookie jar for the overlay.
            try:
                browser_cookies = await context.cookies()
            except Exception:
                browser_cookies = []

            # Merge shape-owned cookies from response headers if the browser
            # jar is still missing them (cross-origin Set-Cookie rejection).
            jar_names = {c.get("name") for c in browser_cookies}
            for cname, cdata in resp_cookies.items():
                if cname not in jar_names and cdata.get("value"):
                    browser_cookies.append(cdata)

            results.append({
                "headers": cap["headers"],
                "post_data": cap["post_data"],
                "user_agent": cap["user_agent"],
                "cookie_header": cap.get("cookie_header", ""),
                "cookies": browser_cookies,
            })
            _log(f"capture {capture_idx + 1}: OK ({shape_count} shape hdrs)")

            await page.wait_for_timeout(int(inter_click_delay_s * 1000))

        _log(f"session done — {len(results)}/{n_per_session} envelopes")
    finally:
        try:
            await context.close()
        except Exception:
            pass

    return results


# ── Envelope → HarvestFileData JSON ──────────────────────────────────────────

def _build_harvest_file(
    cap: Dict[str, Any],
    worker_id: int,
    proxy_str: str,
    cookie_ttl_seconds: int,
) -> Dict[str, Any]:
    """
    Convert a raw capture dict into the HarvestFileData JSON schema that
    Eclipse's harvest_processor.go / importHarvestFile expects.
    """
    now_ms = int(time.time() * 1000)
    harvest_id = f"shape3_h{worker_id}_{now_ms}_{uuid.uuid4().hex[:6]}"

    # Extract x-gyjwza5z-* shape headers into shapeData.
    shape_data: Dict[str, str] = {}
    for k, v in cap["headers"].items():
        if SHAPE_HEADER_RE.match(k):
            shape_data[k.lower()] = v

    # Convert Playwright cookie dicts to the CookieItem format.
    cookie_items = []
    for c in cap["cookies"]:
        cookie_items.append({
            "name": c.get("name", ""),
            "value": c.get("value", ""),
            "domain": c.get("domain", ""),
            "path": c.get("path", "/"),
            "expires": int(c.get("expires", -1)),
            "httpOnly": bool(c.get("httpOnly", False)),
            "secure": bool(c.get("secure", False)),
            "sameSite": c.get("sameSite", "None") or "None",
        })

    ua = cap.get("user_agent") or FF135_UA
    # The raw Cookie header from the captured POST — same source used by the
    # standalone test (eclipse_helpers.py:atc_eclipse_style) that achieved 89% GOOD.
    # Shape JS binds its tokens to these exact session cookie values; Eclipse must
    # overlay them onto the account jar when replaying, not use context.cookies().
    request_cookie_header = cap.get("cookie_header", "")
    proxy_data = _proxy_for_file(proxy_str)
    proxy_host = proxy_data["host"] if proxy_data else "localhost"

    return {
        "id": harvest_id,
        "shapeData": shape_data,
        # Single-element headerSets — matches shape2's pattern.
        "headerSets": [shape_data],
        "deviceInfo": None,
        "fingerprint": {
            "user_agent": ua,
            # Firefox has NO UA Client Hints — empty headers here signals the
            # checkout worker to skip sec-ch-ua-* headers in its TLS request.
            "headers": {},
        },
        "proxy": proxy_data,
        "cookies": cookie_items,
        # Raw Cookie header from the intercepted ATC POST. Eclipse parses
        # shape-owned cookies (3YCzT93n, _abck, bm_sz, etc.) from this string
        # to build the overlay — same approach as the working standalone test.
        "requestCookieHeader": request_cookie_header,
        "metadata": {
            "createdAt": now_ms,
            "expiresAt": now_ms + cookie_ttl_seconds * 1000,
            "source": "shape3-atc",
            "harvesterID": worker_id,
            "proxyUsed": proxy_host,
            "browserProfile": "firefox135",
        },
        "browser": "firefox",
    }


# ── Per-worker infinite loop ──────────────────────────────────────────────────

async def _worker_loop(
    worker_id: int,
    proxy_list: List[str],
    temp_dir: str,
    cookie_ttl_seconds: int,
    captures_per_session: int,
    inter_click_delay_s: float,
    shape_ready_timeout_s: float,
    min_shape_headers: int,
    sem: asyncio.Semaphore,
    stop_event: asyncio.Event,
    headless: bool = False,
) -> None:
    """
    Infinite harvest loop for one worker. Rotates through its assigned proxy
    list. Respects the concurrency semaphore so we cap peak Camoufox processes.
    """
    from camoufox.async_api import AsyncCamoufox

    proxy_idx = 0
    session_idx = 0

    while not stop_event.is_set():
        current_proxy_str = proxy_list[proxy_idx % len(proxy_list)] if proxy_list else ""
        proxy_idx += 1
        session_idx += 1

        proxy_dict = _parse_proxy_str(current_proxy_str)

        sw, sh = random.choice(_SCREEN_SIZES)
        ww = sw - random.randint(0, 40)
        wh = sh - random.randint(60, 130)
        cm_kwargs: Dict[str, Any] = {
            "headless": headless,
            "humanize": False,
            "enable_cache": False,
            "geoip": False,  # Excluded from PyInstaller bundle (saves 63MB)
            "os": "windows",  # pin OS so the harvested UA always matches the
                              # Firefox_135/Windows replay profile in Eclipse
                              # (ffShape3Profile). Camoufox otherwise roams
                              # OS per launch -> Shape sensor/replay mismatch
                              # -> TMX cancels the order.
            "screen": BFScreen(min_width=sw, max_width=sw, min_height=sh, max_height=sh),
            "window": (ww, wh),
        }
        if proxy_dict:
            cm_kwargs["proxy"] = proxy_dict

        print(f"[w{worker_id}] session {session_idx} starting "
              f"(proxy={current_proxy_str.split(':')[0] if current_proxy_str else 'localhost'})",
              flush=True)

        try:
            async with sem:
                async with AsyncCamoufox(**cm_kwargs) as browser:
                    captures = await _harvest_session(
                        browser=browser,
                        proxy=proxy_dict,
                        worker_id=worker_id,
                        n_per_session=captures_per_session,
                        inter_click_delay_s=inter_click_delay_s,
                        per_capture_timeout_s=30.0,
                        shape_ready_timeout_s=shape_ready_timeout_s,
                        min_shape_headers=min_shape_headers,
                        silent=False,
                    )

            for cap in captures:
                if stop_event.is_set():
                    break
                file_data = _build_harvest_file(cap, worker_id, current_proxy_str, cookie_ttl_seconds)
                fname = os.path.join(temp_dir, file_data["id"] + ".json")
                with open(fname, "w", encoding="utf-8") as f:
                    json.dump(file_data, f)
                print(
                    f"[w{worker_id}] stored {file_data['id']} "
                    f"({len(file_data['shapeData'])} shape hdrs)",
                    flush=True,
                )

        except asyncio.CancelledError:
            break
        except Exception as e:
            print(f"[w{worker_id}] session error: {type(e).__name__}: {e}", flush=True)
            if stop_event.is_set():
                break
            await asyncio.sleep(5)


# ── Main ─────────────────────────────────────────────────────────────────────

def _parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Shape 3 Camoufox harvest worker")
    p.add_argument("--check", action="store_true",
                   help="Exit 0 if Firefox installed, 1 if not")
    p.add_argument("--setup", action="store_true",
                   help="Download Camoufox Firefox (first-time setup)")
    p.add_argument("--proxies", default="",
                   help="Comma-separated host:port:user:pass proxy list (small lists only)")
    p.add_argument("--proxy-file", default="",
                   help="Path to newline-separated proxy list file (use for large lists)")
    p.add_argument("--workers", type=int, default=1,
                   help="Number of concurrent Camoufox workers")
    p.add_argument("--temp-dir", default="",
                   help="Directory to write shape3_h*.json files")
    p.add_argument("--cookie-ttl-seconds", type=int, default=14400)
    p.add_argument("--captures-per-session", type=int, default=5)
    p.add_argument("--peak-concurrent", type=int, default=0,
                   help="Max simultaneous Camoufox processes (0 = same as --workers)")
    p.add_argument("--headless", action="store_true", default=False,
                   help="Run Camoufox in headless mode")
    return p.parse_args()


async def _main_async(args: argparse.Namespace) -> None:
    _patch_playwright_corebundle()
    _cleanup_ubo_if_corrupted()
    proxy_strings = []
    if args.proxy_file:
        try:
            with open(args.proxy_file, "r", encoding="utf-8") as f:
                proxy_strings = [line.strip() for line in f if line.strip()]
        except Exception as e:
            print(f"[shape3] ERROR reading proxy file: {e}", flush=True)
            sys.exit(1)
    elif args.proxies:
        proxy_strings = [p.strip() for p in args.proxies.split(",") if p.strip()]
    n_workers = max(1, args.workers)
    peak = args.peak_concurrent if args.peak_concurrent > 0 else n_workers
    temp_dir = args.temp_dir or os.path.join(os.path.dirname(__file__), "harvest_output")
    os.makedirs(temp_dir, exist_ok=True)

    # Distribute proxies: each worker gets its own slice, rotated if not enough.
    worker_proxies = _distribute_proxies(proxy_strings, n_workers)

    sem = asyncio.Semaphore(peak)
    stop_event = asyncio.Event()

    loop = asyncio.get_event_loop()

    def _shutdown(signum, frame):
        print(f"[shape3] signal {signum} received — stopping workers", flush=True)
        loop.call_soon_threadsafe(stop_event.set)

    try:
        signal.signal(signal.SIGBREAK, _shutdown)  # Windows Ctrl+Break
    except AttributeError:
        pass
    try:
        signal.signal(signal.SIGTERM, _shutdown)
    except (AttributeError, OSError):
        pass

    # Start persistent virtual-desktop watcher — polls every 300ms and moves
    # any Mozilla-class window to the hidden desktop. Running it here (once,
    # for all workers) avoids the race where a one-shot call fires before
    # Firefox's window is fully rendered.
    vd_stop_flag = threading.Event()
    try:
        from util_hide_vd import start_virtual_desktop_hide_watcher
        vd_thread = threading.Thread(
            target=start_virtual_desktop_hide_watcher,
            args=(vd_stop_flag,),
            kwargs={"poll_interval_s": 0.3},
            daemon=True,
            name="vd-hide-watcher",
        )
        vd_thread.start()
    except Exception as e:
        print(f"[shape3] vd-hide watcher not started: {e}", flush=True)
        vd_thread = None
        vd_stop_flag = None

    print(f"[shape3] Starting {n_workers} workers (peak={peak}, "
          f"proxies={len(proxy_strings)}, captures_per_session={args.captures_per_session})",
          flush=True)

    tasks = [
        asyncio.create_task(
            _worker_loop(
                worker_id=i + 1,
                proxy_list=worker_proxies[i],
                temp_dir=temp_dir,
                cookie_ttl_seconds=args.cookie_ttl_seconds,
                captures_per_session=args.captures_per_session,
                inter_click_delay_s=1.5,
                shape_ready_timeout_s=8.0,
                min_shape_headers=6,
                sem=sem,
                stop_event=stop_event,
                headless=args.headless,
            ),
            name=f"worker-{i+1}",
        )
        for i in range(n_workers)
    ]

    try:
        await asyncio.gather(*tasks)
    except KeyboardInterrupt:
        stop_event.set()
        for t in tasks:
            t.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)
    finally:
        if vd_stop_flag is not None:
            vd_stop_flag.set()


def main() -> None:
    args = _parse_args()

    if args.check:
        sys.exit(0 if _check_firefox() else 1)

    if args.setup:
        _run_setup()
        sys.exit(0)

    if not args.temp_dir:
        print("ERROR: --temp-dir is required in worker mode", flush=True)
        sys.exit(1)

    try:
        asyncio.run(_main_async(args))
    except KeyboardInterrupt:
        print("[shape3] Stopped by interrupt", flush=True)


if __name__ == "__main__":
    main()
