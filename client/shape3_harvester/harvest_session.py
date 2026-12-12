"""
Page-reuse harvest — one Camoufox context + page navigates to the product
once, then loops `click ATC -> capture -> arm -> click ATC -> capture -> ...`
to produce N envelopes from a single session.

Throughput math (the reason this exists):
  per_session_setup ~= 10s  (browser launch is amortized across all workers;
                             nav + Shape JS readiness is the cost per session)
  per_capture      ~= 2-3s  (click + Shape rotation delay + capture latency)
  N=10 captures/session => ~4s per envelope per worker

  At 20 workers concurrent: ~300 envelopes/min (2x Shikari's 150/min claim).

Shape JS rotates x-gyjwza5z-* values per fetch automatically, so each click in
a session produces a distinct rotation set. The session cookies (3YCzT93n,
_abck, bm_sz, ...) stay constant across clicks within the session — that's
fine, they're the "session identity" anchor that the rotation values bind to.

A small inter-click delay (default 1.5s) lets Shape JS finish rotating its A/A0
values before we click again — without it two rapid clicks can capture the
same A0 value, which Target may treat as replay-attack and rate-limit.
"""

from __future__ import annotations

import time
from typing import Any, Dict, List, Optional

from harvest import (
    Envelope,
    HarvestError,
    PRODUCT_URL,
    SHAPE_HEADER_RE,
    SKU,
)

# Third-party domains aborted before they hit the proxy.
# Anything Shape/Akamai/Forter/Target-auth touches stays OFF this list.
_BLOCKED_DOMAINS = (
    "doubleclick.net",
    "googletagmanager.com",
    "google-analytics.com",
    "googleadservices.com",
    "googlesyndication.com",
    "criteo.com",
    "criteo.net",
    "facebook.com",
    "facebook.net",
    "connect.facebook",
    "linkedin.com",
    "bing.com",
    "adsystem.amazon",
    "adnxs.com",
    "doubleverify.com",
    "chartbeat.com",
    "chartbeat.net",
    "newrelic.com",
    "nr-data.net",
    "segment.io",
    "segment.com",
    "branch.io",
    "bizible.com",
    "fullstory.com",
    "fullstory.net",
    "collector-",
    "px-cloud.net",
    "tiktok.com",
    "tiktokcdn.com",
    "snapchat.com",
    "sc-static.net",
    "pinterest.com",
    "pinimg.com",
    "hotjar.com",
    "mouseflow.com",
    "optimizely.com",
)


async def harvest_session_async(
    browser,
    proxy: Optional[Dict[str, str]] = None,
    *,
    n_per_session: int = 10,
    inter_click_delay_s: float = 0.5,
    per_capture_timeout_s: float = 30.0,
    worker_id: int = 0,
    silent: bool = False,
    min_shape_headers: int = 6,
    shape_ready_timeout_s: float = 3.0,
    skip_shape_ready_if_present: bool = True,
    warmup_clicks: int = 0,
):
    """
    Open ONE context+page, navigate ONCE, then yield up to `n_per_session`
    envelopes by clicking ATC repeatedly. Async generator — caller iterates
    and ships each envelope to the pool / replay as it arrives.

    Yields: Envelope (one per successful capture)
    """
    start = time.time()

    def _log(msg: str) -> None:
        if not silent:
            print(f"[w{worker_id} session] {msg}")

    captured_box: List[Envelope] = []
    captured_flag = [False]
    armed_flag = [False]

    ctx_kwargs: Dict[str, Any] = {}
    if proxy:
        ctx_kwargs["proxy"] = proxy

    context = await browser.new_context(**ctx_kwargs)
    page = await context.new_page()

    try:
        async def handle_route(route):
            req = route.request
            url = req.url
            method = req.method
            rtype = req.resource_type

            if "gsp.target.com" in url:
                return await route.abort("blockedbyclient")
            if "api.target.com" in url:
                return await route.abort("blockedbyclient")

            if method == "OPTIONS" and "carts.target.com" in url:
                return await route.continue_()

            is_cart_post = "carts.target.com" in url and method == "POST"
            if is_cart_post and armed_flag[0] and not captured_flag[0]:
                try:
                    headers = dict(req.headers)
                    env = Envelope(
                        sku=SKU,
                        method="POST",
                        url=url,
                        request_headers=headers,
                        post_data=req.post_data,
                        user_agent=headers.get("user-agent", ""),
                        captured_at=time.time(),
                    )
                    captured_box.append(env)
                    captured_flag[0] = True
                finally:
                    return await route.abort("blockedbyclient")

            if is_cart_post:
                return await route.abort("blockedbyclient")

            return await route.continue_()

        await context.route("**/*", handle_route)

        _log("navigating to product (once)")
        last_err: Optional[BaseException] = None
        for attempt in (1, 2, 3):
            try:
                await page.goto(PRODUCT_URL, timeout=60_000, wait_until="domcontentloaded")
                last_err = None
                break
            except Exception as e:
                last_err = e
                msg = str(e)
                if ("NS_ERROR" in msg or "Timeout" in msg or "timeout" in msg
                        or "Target closed" in msg or "navigation" in msg.lower()):
                    _log(f"goto attempt {attempt} failed: {type(e).__name__}: retrying")
                    await page.wait_for_timeout(1500)
                    continue
                raise
        if last_err is not None:
            _log(f"goto failed {attempt}x, abandoning session: {last_err}")
            return

        # Wait for Shape JS readiness via the 3YCzT93n session cookie.
        # Quick path: if it's already in the jar (re-used context), skip.
        # Otherwise short wait — click anyway if not present (partial captures
        # get filtered out at the yield boundary by min_shape_headers).
        already_ready = False
        if skip_shape_ready_if_present:
            cookies_now = await context.cookies()
            already_ready = any(c.get("name") == "3YCzT93n" for c in cookies_now)
        if not already_ready:
            shape_ready_at = time.time() + shape_ready_timeout_s
            while time.time() < shape_ready_at:
                cookies_now = await context.cookies()
                if any(c.get("name") == "3YCzT93n" for c in cookies_now):
                    break
                await page.wait_for_timeout(150)

        # Wait for ATC button to exist before the first click.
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
            _log("cart button never appeared")
            return  # nothing to yield

        total_clicks = n_per_session + warmup_clicks
        _log(f"page ready, looping {total_clicks} clicks ({warmup_clicks} warmup + {n_per_session} kept)")
        captures_done = 0
        consecutive_misses = 0

        for capture_idx in range(total_clicks):
            is_warmup = capture_idx < warmup_clicks
            # Re-arm for next capture.
            captured_flag[0] = False
            armed_flag[0] = True

            # Click the ATC button. Use JS-driven click so we don't fight
            # with Playwright's actionability checks each iteration.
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
                    _log(f"capture {capture_idx + 1}: no cart button found, ending session")
                    break
            except Exception as e:
                _log(f"capture {capture_idx + 1}: click failed: {e}")
                break

            # Wait for the route handler to capture, with a per-capture deadline.
            deadline = time.time() + per_capture_timeout_s
            while not captured_flag[0]:
                if time.time() > deadline:
                    break
                await page.wait_for_timeout(100)

            if not captured_flag[0]:
                consecutive_misses += 1
                _log(f"capture {capture_idx + 1}: timeout (miss {consecutive_misses})")
                if consecutive_misses >= 3:
                    _log("3 consecutive misses, ending session")
                    break
                continue

            consecutive_misses = 0
            env = captured_box[-1]
            shape_count = len([k for k in env.request_headers if SHAPE_HEADER_RE.match(k)])
            env.harvest_ms = int((time.time() - start) * 1000)
            try:
                env.cookies = await context.cookies()
            except Exception:
                env.cookies = []

            if shape_count < min_shape_headers:
                _log(f"capture {capture_idx + 1}: dropping partial ({shape_count} hdrs)")
                await page.wait_for_timeout(int(inter_click_delay_s * 1000))
                continue

            if is_warmup:
                _log(f"capture {capture_idx + 1}: warmup discarded")
                await page.wait_for_timeout(int(inter_click_delay_s * 1000))
                continue

            captures_done += 1
            yield env

            # Tiny pause so Shape JS can rotate A/A0 for the next click.
            # Without this two rapid clicks can capture identical rotation
            # values, which Target flags as replay and rejects.
            await page.wait_for_timeout(int(inter_click_delay_s * 1000))

        _log(f"session done — produced {captures_done}/{n_per_session} envelopes in {int(time.time() - start)}s")

    finally:
        try:
            await context.close()
        except Exception:
            pass
