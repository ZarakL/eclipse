"""
Login-context Shape harvest worker — Eclipse sidecar process.

One process handles all N workers (asyncio coroutines). Each worker runs an
infinite loop of Camoufox sessions, capturing login-context Shape headers from
the username_validations POST. Each session produces up to TOKENS_PER_SESSION
tokens, writing one loginshape_h*.json file per token to --temp-dir. The file
watcher in Eclipse's login_harvest_processor picks them up and adds them to the
LoginShapePool, which request_login.go drains instead of calling ClearCaptcha.

Flow per session:
  1. Navigate to target.com homepage (seeds Shape JS + session cookies)
  2. Click "Sign in or create account" button → wait for /login
  3. replaceState to full login URL (actions=create_session_request_username)
  4. Fill abc123@gmail.com and click Continue → intercept + abort username_validations POST
  5. For subsequent tokens: page.goto(LOGIN_URL) directly (session established)

Usage (spawned by Eclipse manager.go):
    login_harvest_worker.exe
        --workers N
        --temp-dir C:\\path\\to\\eclipse_harvests
        --peak-concurrent N
        [--proxy-file path/to/proxies.txt]

    login_harvest_worker.exe --check
        Exit 0 if Camoufox Firefox installed, 1 if not.

    login_harvest_worker.exe --setup
        Download Camoufox Firefox (first-time setup).
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import random
import re
import signal
import sys
import threading
import time
import uuid
from typing import Any, Dict, List, Optional, Tuple

from browserforge.fingerprints.generator import Screen as BFScreen


# ── Camoufox Firefox setup check / download ──────────────────────────────────

def _check_firefox() -> bool:
    try:
        from camoufox.pkgman import launch_path
        return os.path.exists(launch_path())
    except Exception:
        return False


def _run_setup() -> None:
    print("[loginshape setup] Checking Camoufox Firefox installation...", flush=True)
    if _check_firefox():
        print("[loginshape setup] Firefox already installed.", flush=True)
        return
    print("[loginshape setup] Downloading Camoufox Firefox (~100MB)...", flush=True)
    try:
        from camoufox.pkgman import CamoufoxFetcher
        CamoufoxFetcher().install()
        print("[loginshape setup] Firefox installed successfully.", flush=True)
    except Exception as e:
        print(f"[loginshape setup] install() failed ({e}), trying subprocess...", flush=True)
        import subprocess
        r = subprocess.run([sys.executable, "-m", "camoufox", "fetch"], capture_output=False)
        if r.returncode != 0:
            print(f"[loginshape setup] ERROR: camoufox fetch failed (exit {r.returncode})", flush=True)
            sys.exit(1)
        print("[loginshape setup] Firefox installed successfully.", flush=True)


# ── Constants ─────────────────────────────────────────────────────────────────

HOME_URL = "https://www.target.com/"
LOGIN_URL = (
    "https://www.target.com/login"
    "?client_id=ecom-web-1.0.0"
    "&ui_namespace=ui-default"
    "&back_button_action=browser"
    "&keep_me_signed_in=true"
    "&kmsi_default=false"
    "&actions=create_session_request_username"
    "&signin_amr=true"
)
HARVEST_EMAIL = "abc123@gmail.com"
SHAPE_HEADER_RE = re.compile(r"^x-gyjwza5z-.*$", re.IGNORECASE)
MIN_SHAPE_HEADERS = 6
TOKENS_PER_SESSION = 3   # captures per Camoufox browser session
TOKEN_TTL_MS = 600_000   # 10 minutes
FF135_UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:135.0) Gecko/20100101 Firefox/135.0"
SIGNIN_XPATH = "/html/body/div[1]/div[2]/div[2]/nav/div/div[1]/div[6]/div/div/button"

# Common Windows laptop/desktop screen resolutions. Picking a random one each
# session prevents Shape from building a stable device hash on screen dimensions
# + hardware concurrency — the two constants that leaked through even when the
# proxy rotated.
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

_BLOCKED_DOMAINS = (
    "doubleclick.net", "googletagmanager.com", "google-analytics.com",
    "googleadservices.com", "googlesyndication.com", "criteo.com",
    "facebook.com", "facebook.net", "linkedin.com", "bing.com",
    "newrelic.com", "nr-data.net", "segment.io", "segment.com",
    "fullstory.com", "fullstory.net", "px-cloud.net", "tiktok.com",
    "hotjar.com", "mouseflow.com", "chartbeat.com",
)


# ── Proxy helpers ─────────────────────────────────────────────────────────────

def _distribute_proxies(proxy_list: List[str], n: int) -> List[List[str]]:
    if not proxy_list:
        return [[] for _ in range(n)]
    buckets: List[List[str]] = [[] for _ in range(n)]
    for i, p in enumerate(proxy_list):
        buckets[i % n].append(p)
    return buckets


def _parse_proxy_str(s: str) -> Optional[Dict[str, str]]:
    if not s:
        return None
    parts = s.strip().split(":")
    if len(parts) < 2:
        return None
    if len(parts) == 4:
        return {"server": f"http://{parts[0]}:{parts[1]}", "username": parts[2], "password": parts[3]}
    return {"server": f"http://{parts[0]}:{parts[1]}"}


def _proxy_host(s: str) -> str:
    if not s:
        return "localhost"
    return s.split(":")[0]


# ── Single Camoufox session → up to TOKENS_PER_SESSION shape tokens ───────────

async def _harvest_session(
    browser,
    proxy_str: str,
    worker_id: int,
) -> List[Dict[str, Any]]:
    """
    Open one browser context, navigate through the login flow, and capture up to
    TOKENS_PER_SESSION username_validations Shape headers. Returns a list of raw
    token dicts ready for JSON serialisation.
    """
    def _log(msg: str) -> None:
        print(f"[lw{worker_id}] {msg}", flush=True)

    proxy_dict = _parse_proxy_str(proxy_str)
    ctx_kwargs: Dict[str, Any] = {}
    if proxy_dict:
        ctx_kwargs["proxy"] = proxy_dict

    context = await browser.new_context(**ctx_kwargs)
    page = await context.new_page()
    results: List[Dict[str, Any]] = []

    try:
        captured_queue: asyncio.Queue = asyncio.Queue()
        armed = asyncio.Event()

        async def handle_route(route):
            req = route.request
            url = req.url

            for domain in _BLOCKED_DOMAINS:
                if domain in url:
                    return await route.abort("blockedbyclient")

            is_uv = (
                "gsp.target.com" in url
                and "/gsp/authentications/v1/username_validations" in url
                and req.method == "POST"
            )
            if is_uv:
                if armed.is_set():
                    headers = dict(req.headers)
                    shape = {k: v for k, v in headers.items() if SHAPE_HEADER_RE.match(k)}
                    if len(shape) >= MIN_SHAPE_HEADERS:
                        await captured_queue.put({
                            "shapeHeaders": shape,
                            "userAgent": headers.get("user-agent", FF135_UA),
                        })
                        armed.clear()
                return await route.abort("blockedbyclient")

            return await route.continue_()

        await context.route("**/*", handle_route)

        # ── First token: full natural flow ────────────────────────────────────
        _log(f"session start (proxy={_proxy_host(proxy_str)})")
        try:
            await page.goto(HOME_URL, timeout=90_000, wait_until="domcontentloaded")
        except Exception as e:
            _log(f"homepage goto failed: {type(e).__name__} — abandoning")
            return results
        await page.wait_for_timeout(3000)

        # Try XPath first; fall back to text-based sign-in selector.
        try:
            signin_btn = page.locator(f"xpath={SIGNIN_XPATH}")
            try:
                await signin_btn.wait_for(timeout=8_000, state="attached")
            except Exception:
                # XPath may differ across locales/A-B variants — fall back
                signin_btn = page.locator(
                    "button:has-text('Sign in'), a:has-text('Sign in'), "
                    "button:has-text('Sign In'), a:has-text('Sign In')"
                ).first
                await signin_btn.wait_for(timeout=8_000, state="attached")
            await signin_btn.dispatch_event("click")
            await page.wait_for_url("**/login**", timeout=20_000)
            # Wait for the login form JS to finish mounting — networkidle can be slow
            # through proxy, so we wait for the email input to appear in the DOM.
            await page.wait_for_selector(
                "input[type='email'], input[id='username'], "
                "input[id='email-address'], input[data-test='username']",
                timeout=20_000, state="attached",
            )
            await page.wait_for_timeout(3000)  # backend session handshake
        except Exception as e:
            _log(f"sign-in / login page load failed: {type(e).__name__} — abandoning")
            return results

        for capture_idx in range(TOKENS_PER_SESSION):
            if capture_idx == 0:
                # First capture: already on login page from natural flow
                await page.evaluate(f"window.history.replaceState(null, '', {repr(LOGIN_URL)})")
                await page.wait_for_timeout(500)
            else:
                # Subsequent captures: navigate directly (session already established)
                _log(f"capture {capture_idx+1}: navigating to login URL directly")
                try:
                    await page.goto(LOGIN_URL, timeout=30_000, wait_until="domcontentloaded")
                    await page.wait_for_selector(
                        "input[type='email'], input[id='username'], "
                        "input[id='email-address'], input[data-test='username']",
                        timeout=15_000, state="attached",
                    )
                    await page.wait_for_timeout(1000)
                except Exception as e:
                    _log(f"capture {capture_idx+1}: login URL goto failed: {type(e).__name__} — stopping")
                    break

            # Fill email — use attached (not visible) since browser is on background VD
            try:
                email_input = page.locator(
                    "input[type='email'], input[id='username'], "
                    "input[id='email-address'], input[data-test='username'], "
                    "input[placeholder*='Email'], input[placeholder*='email']"
                ).first
                await email_input.wait_for(timeout=15_000, state="attached")
                await email_input.fill(HARVEST_EMAIL, force=True)
                await page.wait_for_timeout(400)
            except Exception as e:
                _log(f"capture {capture_idx+1}: email fill failed: {type(e).__name__} — stopping")
                break

            # Arm and click Continue
            armed.set()
            try:
                continue_btn = page.locator(
                    "button:has-text('Continue'), button[type='submit']"
                ).first
                await continue_btn.wait_for(timeout=8_000, state="attached")
                await continue_btn.dispatch_event("click")
            except Exception as e:
                armed.clear()
                _log(f"capture {capture_idx+1}: Continue click failed: {type(e).__name__} — stopping")
                break

            # Wait for capture (12s max per attempt)
            try:
                token = await asyncio.wait_for(captured_queue.get(), timeout=12.0)
                results.append(token)
                _log(f"capture {capture_idx+1}: OK ({len(token['shapeHeaders'])} shape hdrs)")
            except asyncio.TimeoutError:
                armed.clear()
                _log(f"capture {capture_idx+1}: timeout waiting for intercept — stopping")
                break

        _log(f"session done — {len(results)}/{TOKENS_PER_SESSION} tokens")

    finally:
        try:
            await context.close()
        except Exception:
            pass

    return results


# ── Token → JSON file ─────────────────────────────────────────────────────────

def _write_token_file(
    token: Dict[str, Any],
    worker_id: int,
    proxy_str: str,
    temp_dir: str,
) -> None:
    now_ms = int(time.time() * 1000)
    file_id = f"loginshape_h{worker_id}_{now_ms}_{uuid.uuid4().hex[:6]}"
    data = {
        "id": file_id,
        "shapeHeaders": token["shapeHeaders"],
        "userAgent": token["userAgent"],
        "metadata": {
            "createdAt": now_ms,
            "expiresAt": now_ms + TOKEN_TTL_MS,
            "workerID": worker_id,
            "proxyUsed": _proxy_host(proxy_str),
            "proxyFull": proxy_str,
        },
    }
    path = os.path.join(temp_dir, file_id + ".json")
    with open(path, "w", encoding="utf-8") as f:
        json.dump(data, f)
    print(
        f"[lw{worker_id}] stored {file_id} ({len(token['shapeHeaders'])} shape hdrs)",
        flush=True,
    )


# ── Per-worker infinite loop ───────────────────────────────────────────────────

async def _worker_loop(
    worker_id: int,
    proxy_list: List[str],
    temp_dir: str,
    sem: asyncio.Semaphore,
    stop_event: asyncio.Event,
) -> None:
    from camoufox.async_api import AsyncCamoufox

    proxy_idx = 0
    session_num = 0

    while not stop_event.is_set():
        proxy_str = proxy_list[proxy_idx % len(proxy_list)] if proxy_list else ""
        proxy_idx += 1
        session_num += 1
        proxy_dict = _parse_proxy_str(proxy_str)

        sw, sh = random.choice(_SCREEN_SIZES)
        ww = sw - random.randint(0, 40)
        wh = sh - random.randint(60, 130)
        cm_kwargs: Dict[str, Any] = {
            "headless": False,
            "humanize": False,
            "enable_cache": False,
            "geoip": bool(proxy_dict),
            "os": "windows",
            "screen": BFScreen(min_width=sw, max_width=sw, min_height=sh, max_height=sh),
            "window": (ww, wh),
        }
        if proxy_dict:
            cm_kwargs["proxy"] = proxy_dict

        print(
            f"[lw{worker_id}] session {session_num} "
            f"(proxy={_proxy_host(proxy_str)})",
            flush=True,
        )
        try:
            async with sem:
                async with AsyncCamoufox(**cm_kwargs) as browser:
                    tokens = await _harvest_session(browser, proxy_str, worker_id)

            for tok in tokens:
                if stop_event.is_set():
                    break
                _write_token_file(tok, worker_id, proxy_str, temp_dir)

        except asyncio.CancelledError:
            break
        except Exception as e:
            print(f"[lw{worker_id}] session error: {type(e).__name__}: {e}", flush=True)
            if stop_event.is_set():
                break
            await asyncio.sleep(5)


# ── Main ─────────────────────────────────────────────────────────────────────

def _parse_args() -> argparse.Namespace:
    p = argparse.ArgumentParser(description="Login-context Shape harvest worker")
    p.add_argument("--check", action="store_true", help="Exit 0 if Firefox installed, 1 if not")
    p.add_argument("--setup", action="store_true", help="Download Camoufox Firefox")
    p.add_argument("--proxies", default="", help="Comma-separated host:port:user:pass proxy list")
    p.add_argument("--proxy-file", default="", help="Path to newline-separated proxy list file")
    p.add_argument("--workers", type=int, default=3, help="Number of concurrent workers (max 10)")
    p.add_argument("--temp-dir", default="", help="Directory to write loginshape_h*.json files")
    p.add_argument("--peak-concurrent", type=int, default=0,
                   help="Max simultaneous Camoufox processes (0 = same as --workers)")
    return p.parse_args()


async def _main_async(args: argparse.Namespace) -> None:
    proxy_strings: List[str] = []
    if args.proxy_file:
        try:
            with open(args.proxy_file, "r", encoding="utf-8") as f:
                proxy_strings = [line.strip() for line in f if line.strip()]
        except Exception as e:
            print(f"[loginshape] ERROR reading proxy file: {e}", flush=True)
            sys.exit(1)
    elif args.proxies:
        proxy_strings = [p.strip() for p in args.proxies.split(",") if p.strip()]

    n_workers = max(1, min(10, args.workers))
    peak = args.peak_concurrent if args.peak_concurrent > 0 else n_workers
    temp_dir = args.temp_dir or os.path.join(os.path.dirname(__file__), "harvest_output")
    os.makedirs(temp_dir, exist_ok=True)

    worker_proxies = _distribute_proxies(proxy_strings, n_workers)
    sem = asyncio.Semaphore(peak)
    stop_event = asyncio.Event()

    loop = asyncio.get_event_loop()

    def _shutdown(signum, frame):
        print(f"[loginshape] signal {signum} received — stopping workers", flush=True)
        loop.call_soon_threadsafe(stop_event.set)

    try:
        signal.signal(signal.SIGBREAK, _shutdown)  # Windows Ctrl+Break
    except AttributeError:
        pass
    try:
        signal.signal(signal.SIGTERM, _shutdown)
    except (AttributeError, OSError):
        pass

    # Virtual desktop watcher to hide browser windows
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
        print(f"[loginshape] vd-hide watcher not started: {e}", flush=True)
        vd_stop_flag = None

    print(
        f"[loginshape] Starting {n_workers} workers "
        f"(peak={peak}, proxies={len(proxy_strings)}, "
        f"tokens_per_session={TOKENS_PER_SESSION})",
        flush=True,
    )

    tasks = [
        asyncio.create_task(
            _worker_loop(
                worker_id=i + 1,
                proxy_list=worker_proxies[i],
                temp_dir=temp_dir,
                sem=sem,
                stop_event=stop_event,
            ),
            name=f"lworker-{i+1}",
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
        print("[loginshape] Stopped by interrupt", flush=True)


if __name__ == "__main__":
    main()
