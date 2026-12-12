"""
Camoufox-based ATC harvester for Target SKU 95081078.

Per harvest:
  1. Launch Camoufox (real Firefox, not headless) through the requested proxy.
  2. Hide the FF window via Win32 ShowWindow(SW_HIDE) so it stays out of the way.
  3. Hijack network: block gsp/api/fullstory, capture the cart_items POST.
  4. Visit target.com root -> wait briefly -> goto product page.
  5. Click the "Add to cart" button -> the cart_items POST fires.
  6. Intercept that POST: copy the x-gyjwza5z-* headers + UA + cookies,
     then route.abort() so the headers are never spent.
  7. Return an envelope the replayer can later send through curl_cffi.

Mirrors shape2_atc_harvester.go's request-routing logic almost line-for-line,
but in the Camoufox / Playwright sync API.
"""

from __future__ import annotations

import os
import re
import threading
import time
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional

from camoufox.sync_api import Camoufox

from util_hide_window import hide_windows_by_pid, start_window_hide_watcher


SKU = "84081853"
PRODUCT_URL = (
    "https://www.target.com/p/-/A-" + SKU
)
HOME_URL = "https://www.target.com/"

# Same set the Eclipse worker considers Shape-owned (controller/worker
# shapeOwnedCookieNames). Used when shipping the cookie jar back to the replayer.
SHAPE_OWNED_COOKIES = {
    "3YCzT93n",
    "TealeafAkaSid",
    "ak_bmsc",
    "bm_sv",
    "bm_sz",
    "_abck",
}

# x-gyjwza5z- prefix is Target's current Shape header rotation. Match it case-
# insensitively. Also catch the dynamic-suffix variants (x-gyjwza5z-a0 etc.)
SHAPE_HEADER_RE = re.compile(r"^x-gyjwza5z-.*$", re.IGNORECASE)


@dataclass
class Envelope:
    """One captured ATC request, ready for replay."""
    sku: str
    method: str
    url: str
    request_headers: Dict[str, str]
    post_data: Optional[str]
    cookies: List[Dict[str, Any]] = field(default_factory=list)
    user_agent: str = ""
    harvest_ms: int = 0
    proxy_ip: str = ""  # exit IP the FF session was using
    captured_at: float = 0.0


class HarvestError(RuntimeError):
    """Raised when a harvest attempt completes without capturing the ATC."""


def harvest_one(
    proxy: Optional[Dict[str, str]] = None,
    *,
    hide_window: bool = True,
    timeout_s: float = 120.0,
) -> Envelope:
    """
    Run a single Camoufox session and return one harvested envelope.

    proxy: {"server": "http://host:port", "username": "...", "password": "..."} or None
           (None = localhost / direct).
    hide_window: hide the Firefox window via Win32 after launch.
    timeout_s: max wall-clock per attempt.
    """
    start = time.time()
    captured_box: List[Envelope] = []
    # NOTE: must NOT be a threading.Event. Playwright sync_api runs the route
    # handler in the same Python thread as the main flow (via greenlets); a
    # threading.Event.wait() blocks the greenlet scheduler so the route
    # handler can never deliver. Poll a mutable flag with page.wait_for_timeout
    # instead, which cooperatively yields back to the route handler greenlet.
    captured_flag = [False]
    proxy_ip = ""

    # Camoufox accepts the same proxy shape as Playwright: dict with server+auth.
    cm_proxy = proxy if proxy else None

    # geoip=True -> Camoufox auto-aligns locale/timezone/lat-lng to the proxy
    # exit IP. With no proxy, leave it off so we don't randomize the user's
    # natural locale and cause a Shape mismatch.
    cm_kwargs: Dict[str, Any] = {
        "headless": False,
        "humanize": True,  # adds small mouse / scroll jitter
        "os": "windows",   # pin OS so the harvested UA always matches the
                           # Firefox_135/Windows replay profile in Eclipse
                           # (ffShape3Profile). Camoufox otherwise roams OS
                           # per launch -> Shape sensor/replay mismatch -> TMX
                           # cancels the order.
    }
    if cm_proxy:
        cm_kwargs["proxy"] = cm_proxy
        cm_kwargs["geoip"] = True

    with Camoufox(**cm_kwargs) as browser:
        # Try to identify the FF child PID so we can hide its window.
        ff_pid = None
        try:
            # camoufox.Browser wraps a Playwright Browser; the underlying process
            # is browser._impl_obj._connection._transport._proc on most versions.
            ff_pid = getattr(getattr(browser, "process", None), "pid", None)
        except Exception:
            ff_pid = None

        watcher_stop = threading.Event()
        if hide_window and ff_pid:
            hide_windows_by_pid(ff_pid)
            # Background thread keeps any post-launch popup windows hidden.
            t = threading.Thread(
                target=start_window_hide_watcher,
                args=(ff_pid, watcher_stop),
                daemon=True,
            )
            t.start()
        elif hide_window:
            # No PID resolved — log it but keep going. The browser still works,
            # it's just visible. Caller can run hide_window=False to silence this.
            print("[harvest] could not resolve Firefox PID; window will be visible")

        try:
            context = browser.contexts[0] if browser.contexts else browser.new_context()
            page = context.pages[0] if context.pages else context.new_page()

            armed_flag = [False]
            class _Armed:
                def is_set(self): return armed_flag[0]
                def set(self): armed_flag[0] = True
            armed = _Armed()

            def handle_route(route):
                req = route.request
                url = req.url

                # Only log cart_items POSTs (the events that actually matter).
                # The page itself fires lots of cart-stub GETs we don't care about.
                if "carts.target.com" in url and req.method == "POST":
                    print(f"[route] {req.method} {url[:120]}  armed={armed.is_set()}")

                # Block analytics / shape-bearing telemetry endpoints so the
                # x-gyjwza5z-* headers don't leak to anything that would spend them.
                if "gsp.target.com" in url:
                    return route.abort("blockedbyclient")
                if "api.target.com" in url:
                    return route.abort("blockedbyclient")
                if "fullstory" in url.lower():
                    return route.abort("blockedbyclient")
                if "collector-" in url and "px-cloud.net" in url:
                    return route.abort("blockedbyclient")

                # CORS preflight: must pass through so the browser issues the real POST.
                if req.method == "OPTIONS" and "carts.target.com" in url:
                    return route.continue_()

                # Capture an armed POST to carts.target.com. Match on host +
                # method only — Target sometimes uses cart_items or lite_carts
                # endpoints depending on rollout. We block both paths whether
                # armed or not so shape headers never leave the harness.
                is_cart_post = "carts.target.com" in url and req.method == "POST"
                if is_cart_post and armed.is_set() and not captured_flag[0]:
                    try:
                        headers = dict(req.headers)
                        post_data = req.post_data
                        env = Envelope(
                            sku=SKU,
                            method="POST",
                            url=url,
                            request_headers=headers,
                            post_data=post_data,
                            user_agent=headers.get("user-agent", ""),
                            captured_at=time.time(),
                        )
                        captured_box.append(env)
                        captured_flag[0] = True
                        print(f"[route] *** CAPTURED *** {url[:120]} ({len(headers)} headers)")
                    finally:
                        return route.abort("blockedbyclient")

                # Any other cart POST (e.g., pre-armed background sync) — block it
                # so shape headers don't drain unnoticed.
                if is_cart_post:
                    return route.abort("blockedbyclient")

                return route.continue_()

            context.route("**/*", handle_route)

            # ipify check skipped — saves ~5s and the proxy IP can be inferred
            # from the user's proxy config anyway. Caller can still pass it in
            # if they want it in the envelope.

            # Single navigation directly to the product page. Akamai's _abck,
            # bm_sz, ak_bmsc, TealeafAkaSid are all set on the FIRST response
            # from target.com domain — visiting `/` first then `/p/...` was 2x
            # the network cost for the same end-state.
            print(f"[harvest] navigating to product: {PRODUCT_URL}")
            page.goto(PRODUCT_URL, timeout=60_000, wait_until="domcontentloaded")

            # Shape JS (ssx.mod.js) injects the x-gyjwza5z-* headers into
            # subsequent fetches. If we click ATC before the JS has fully
            # initialized its header rotation, the captured POST has only a
            # partial header set and Target rejects with T83072242. Poll for
            # the Shape session cookie (3YCzT93n) as the readiness signal —
            # it's set right after the JS finishes its init handshake.
            shape_ready_at = time.time() + 12.0
            shape_ready = False
            while time.time() < shape_ready_at:
                cookies_now = context.cookies()
                if any(c.get("name") == "3YCzT93n" for c in cookies_now):
                    shape_ready = True
                    break
                page.wait_for_timeout(150)
            if not shape_ready:
                print("[harvest] 3YCzT93n not present after 12s — clicking anyway")

            # Step 3: arm the capture and find/click the ATC button.
            armed.set()

            # Wait until at least one button with "cart" in its text exists.
            # Target's React app hydrates async; selectors can fail just because
            # we asked too early. Polling for any cart-looking button is more
            # robust than guessing data-test IDs which drift between rollouts.
            try:
                page.wait_for_function(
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
            except Exception as e:
                print(f"[harvest] cart button never appeared: {type(e).__name__}: {e}")

            # Snapshot what buttons exist so we can debug selector misses.
            try:
                buttons_info = page.evaluate(
                    """() => Array.from(document.querySelectorAll('button')).slice(0, 50).map(b => ({
                        text: (b.innerText || b.textContent || '').trim().slice(0, 60),
                        dataTest: b.getAttribute('data-test') || '',
                        ariaLabel: b.getAttribute('aria-label') || '',
                        disabled: b.disabled,
                        visible: b.offsetParent !== null,
                    }))"""
                )
                cart_buttons = [b for b in buttons_info if 'cart' in (b['text'] + b['ariaLabel'] + b['dataTest']).lower()]
                print(f"[harvest] cart-related buttons found: {len(cart_buttons)}")
                for b in cart_buttons[:5]:
                    print(f"          text={b['text']!r}  data-test={b['dataTest']!r}  aria={b['ariaLabel']!r}  visible={b['visible']} disabled={b['disabled']}")
            except Exception as e:
                print(f"[harvest] DOM snapshot failed: {e}")

            # Selectors ordered most-specific-first. shippingButton is the one
            # the DOM scan above confirmed is the real ATC for SKU 95081078.
            atc_selectors = [
                'button[data-test="shippingButton"]',
                'button[data-test="chooseOptionsButton"]',
                'button[data-test="orderPickupAndShipItButton"]',
                'button[data-test="addToCartButton"]',
                'button[data-test="orderPickupButton"]',
                '[aria-label^="Add to cart for"]',
                'button:has-text("Add to cart")',
            ]

            clicked = False
            tried = []
            for sel in atc_selectors:
                try:
                    btn = page.locator(sel).first
                    btn.wait_for(state="visible", timeout=5_000)
                    btn.scroll_into_view_if_needed(timeout=2_000)
                    btn.click(timeout=4_000)
                    print(f"[harvest] clicked selector: {sel}")
                    clicked = True
                    break
                except Exception as e:
                    tried.append(f"{sel} -> {type(e).__name__}")
                    continue

            # JS click fallback: find the first cart button in DOM and click it.
            if not clicked:
                print(f"[harvest] no static selector matched. trying JS-based click")
                try:
                    js_clicked = page.evaluate(
                        """() => {
                            const btns = Array.from(document.querySelectorAll('button'));
                            for (const b of btns) {
                                const t = (b.innerText || b.textContent || '').toLowerCase();
                                const a = (b.getAttribute('aria-label') || '').toLowerCase();
                                if ((t.includes('add to cart') || a.includes('add to cart')) && !b.disabled) {
                                    b.scrollIntoView({block: 'center'});
                                    b.click();
                                    return {ok: true, text: t.slice(0, 60), dataTest: b.getAttribute('data-test') || ''};
                                }
                            }
                            return {ok: false};
                        }"""
                    )
                    if js_clicked and js_clicked.get("ok"):
                        print(f"[harvest] JS-clicked button: text={js_clicked.get('text')!r} data-test={js_clicked.get('dataTest')!r}")
                        clicked = True
                except Exception as e:
                    print(f"[harvest] JS click failed: {e}")

            if not clicked:
                print(f"[harvest] no selector matched. current URL: {page.url}")
                print(f"[harvest] selectors tried: {tried}")
                try:
                    debug_path = os.path.join(
                        os.path.dirname(__file__),
                        "output",
                        f"debug_no_atc_{int(time.time())}.png",
                    )
                    os.makedirs(os.path.dirname(debug_path), exist_ok=True)
                    page.screenshot(path=debug_path, full_page=True)
                    print(f"[harvest] saved screenshot: {debug_path}")
                except Exception as e:
                    print(f"[harvest] screenshot failed: {e}")

                # Last-ditch: in-page fetch with cookies. Use a JS template that
                # doesn't go through Python's % formatter (the URL contains %2C
                # which Python tries to interpret as a format directive).
                print("[harvest] falling back to in-page fetch()")
                fetch_js = """
                async (sku) => {
                  try {
                    await fetch(
                      'https://carts.target.com/web_checkouts/v1/cart_items'
                      + '?field_groups=CART%2CCART_ITEMS%2CSUMMARY'
                      + '&key=YOUR_API_KEY_HERE',
                      {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json' },
                        credentials: 'include',
                        body: JSON.stringify({
                          cart_type: 'REGULAR',
                          cart_item: { tcin: sku, quantity: 1, item_channel_id: '10' },
                          channel_id: '10',
                          shopping_context: 'DIGITAL'
                        })
                      }
                    );
                  } catch (e) {}
                }
                """
                page.evaluate(fetch_js, SKU)

            # Poll the captured flag with page.wait_for_timeout — yields
            # cooperatively to the route handler greenlet so it actually gets
            # a chance to run and deliver our capture. threading.Event.wait()
            # blocks the greenlet scheduler in Playwright sync_api land.
            deadline = start + timeout_s
            min_shape_headers = 6  # full rotation: A, A0, B, C, D, F (+ optional Z)
            for retry in range(3):
                while not captured_flag[0]:
                    if time.time() > deadline:
                        raise HarvestError("ATC request was never observed within timeout")
                    page.wait_for_timeout(150)

                env = captured_box[-1]
                shape_count = len([k for k in env.request_headers if SHAPE_HEADER_RE.match(k)])
                if shape_count >= min_shape_headers:
                    break
                # Partial capture — clear the flag and click again. Shape JS
                # often finishes a header rotation a fraction-of-a-second after
                # the first ATC click; a second click ~500ms later usually
                # captures the full set.
                print(f"[harvest] partial capture ({shape_count} shape hdrs) — retrying click ({retry + 1}/3)")
                captured_flag[0] = False
                page.wait_for_timeout(600)
                # Click again. We don't care which selector matches; the JS
                # path is guaranteed to find one because the earlier wait
                # already proved the button exists.
                try:
                    page.evaluate(
                        """() => {
                            const btns = Array.from(document.querySelectorAll('button'));
                            for (const b of btns) {
                                const t = (b.innerText || b.textContent || '').toLowerCase();
                                const a = (b.getAttribute('aria-label') || '').toLowerCase();
                                if ((t.includes('add to cart') || a.includes('add to cart')) && !b.disabled) {
                                    b.click();
                                    return;
                                }
                            }
                        }"""
                    )
                except Exception:
                    pass

            env = captured_box[-1]

            # Snapshot the cookie jar AFTER the click — Akamai may have rotated
            # session cookies during the page load.
            try:
                env.cookies = context.cookies()
            except Exception:
                env.cookies = []

            env.proxy_ip = proxy_ip
            env.harvest_ms = int((time.time() - start) * 1000)
            return env

        finally:
            watcher_stop.set()


def filter_shape_headers(headers: Dict[str, str]) -> Dict[str, str]:
    """Subset of the request headers that look Shape-generated."""
    out: Dict[str, str] = {}
    for k, v in headers.items():
        if SHAPE_HEADER_RE.match(k):
            out[k] = v
    return out


def filter_shape_cookies(cookies: List[Dict[str, Any]]) -> Dict[str, str]:
    """Subset of the cookie jar that's Shape/Akamai session state."""
    out: Dict[str, str] = {}
    for c in cookies:
        if c.get("name") in SHAPE_OWNED_COOKIES:
            out[c["name"]] = c.get("value", "")
    return out
