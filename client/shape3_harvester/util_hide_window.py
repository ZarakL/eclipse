"""
Win32 helper to hide a process's top-level windows via ShowWindow(SW_HIDE).

Used right after Camoufox launches Firefox so the browser keeps running a
real (non-headless) renderer but stays off-screen / out of the user's way.
Mirrors the shinobi mode in shape2_atc_harvester.go (hideWindowsByPID()).

Why this and not headless: Shape's anti-bot fingerprints headless Firefox
(missing GPU, weird canvas, no real font rendering) and the pass rate drops
hard. A hidden-but-rendered window keeps the full FF environment intact.
"""

from __future__ import annotations

import sys
import time
from typing import List

if sys.platform == "win32":
    import ctypes
    from ctypes import wintypes

    user32 = ctypes.windll.user32
    kernel32 = ctypes.windll.kernel32

    SW_HIDE = 0
    SW_SHOWMINNOACTIVE = 7

    WNDENUMPROC = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.HWND, wintypes.LPARAM)

    user32.GetWindowThreadProcessId.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.DWORD)]
    user32.GetWindowThreadProcessId.restype = wintypes.DWORD
    user32.IsWindowVisible.argtypes = [wintypes.HWND]
    user32.IsWindowVisible.restype = wintypes.BOOL
    user32.ShowWindow.argtypes = [wintypes.HWND, ctypes.c_int]
    user32.ShowWindow.restype = wintypes.BOOL
    user32.EnumWindows.argtypes = [WNDENUMPROC, wintypes.LPARAM]
    user32.EnumWindows.restype = wintypes.BOOL
    user32.GetClassNameW.argtypes = [wintypes.HWND, ctypes.c_wchar_p, ctypes.c_int]
    user32.GetClassNameW.restype = ctypes.c_int
    user32.IsIconic.argtypes = [wintypes.HWND]
    user32.IsIconic.restype = wintypes.BOOL

    # SetWindowPos for off-screen positioning — the renderer-safe hide.
    user32.SetWindowPos.argtypes = [
        wintypes.HWND, wintypes.HWND,
        ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_int,
        wintypes.UINT,
    ]
    user32.SetWindowPos.restype = wintypes.BOOL
    user32.GetWindowRect.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.RECT)]
    user32.GetWindowRect.restype = wintypes.BOOL

    SWP_NOSIZE = 0x0001
    SWP_NOZORDER = 0x0004
    SWP_NOACTIVATE = 0x0010
    SWP_NOREDRAW = 0x0008
    HWND_TOP = 0

    # Off-screen coordinates well outside any conceivable monitor layout.
    # FF still treats the window as visible (renderer keeps running normally),
    # but the user never sees it because no pixels land on a real monitor.
    OFFSCREEN_X = -32000
    OFFSCREEN_Y = -32000


def _is_mozilla_window(hwnd) -> bool:
    """Identify a Camoufox/Firefox top-level window by its WNDCLASS name."""
    if sys.platform != "win32":
        return False
    buf = ctypes.create_unicode_buffer(256)
    user32.GetClassNameW(hwnd, buf, 256)
    cls = buf.value
    # Real FF: "MozillaWindowClass". Sometimes also "GeckoMainThread" for
    # popups. Be permissive — any Mozilla-prefixed class belongs to us.
    return cls.startswith("Mozilla") or cls.startswith("Gecko")


def _enumerate_windows_for_pid(pid: int) -> List[int]:
    """Return all HWNDs owned by the given PID (Windows only)."""
    hwnds: List[int] = []

    def _cb(hwnd, _lparam):
        proc_id = wintypes.DWORD()
        user32.GetWindowThreadProcessId(hwnd, ctypes.byref(proc_id))
        if proc_id.value == pid and user32.IsWindowVisible(hwnd):
            hwnds.append(hwnd)
        return True

    user32.EnumWindows(WNDENUMPROC(_cb), 0)
    return hwnds


def hide_windows_by_pid(pid: int, retries: int = 20, retry_delay_s: float = 0.25) -> int:
    """
    Hide all top-level windows for `pid`. Firefox spawns its main window
    asynchronously after launch, so we poll for up to retries*retry_delay_s
    seconds. Returns the number of windows hidden.

    On non-Windows or when the process has no windows yet, returns 0 and the
    caller should not treat this as an error — the browser still runs fine,
    it's just visible.
    """
    if sys.platform != "win32":
        return 0

    hidden = 0
    for _ in range(retries):
        hwnds = _enumerate_windows_for_pid(pid)
        if hwnds:
            for hwnd in hwnds:
                if user32.ShowWindow(hwnd, SW_HIDE):
                    hidden += 1
            if hidden:
                return hidden
        time.sleep(retry_delay_s)
    return hidden


def start_window_hide_watcher(pid: int, stop_flag, poll_interval_s: float = 1.0) -> None:
    """
    Continuously hide any new windows the process spawns until stop_flag.is_set().
    Run in a background thread so popups / dropdowns get hidden too.
    """
    if sys.platform != "win32":
        return
    while not stop_flag.is_set():
        for hwnd in _enumerate_windows_for_pid(pid):
            user32.ShowWindow(hwnd, SW_HIDE)
        time.sleep(poll_interval_s)


# Window state used to "hide" Camoufox windows while keeping the renderer alive.
#
# SW_HIDE (0) FREEZES Firefox: its main window flag flips to invisible and Gecko
# suspends the renderer's vsync clock, which halts the JS event loop. Pages
# never finish loading, ATC clicks never fire, harvester wedges indefinitely.
#
# SW_SHOWMINNOACTIVE (7) sends the window to the taskbar but keeps Firefox's
# internal render path scheduled — pages load, JS runs, network completes
# normally. The user sees a minimized FF in the taskbar but the desktop stays
# uncluttered. Matches the shinobi-mode pattern in shape2_atc_harvester.go.
MOZILLA_HIDE_SW_CMD = SW_SHOWMINNOACTIVE


def hide_all_mozilla_windows() -> int:
    """
    Minimize every currently-visible top-level window whose class is
    MozillaWindowClass. PID-agnostic — works across any number of concurrent
    Camoufox processes. Returns count minimized.

    KEEP FOR REFERENCE — does NOT work for Camoufox. SW_SHOWMINNOACTIVE
    (and SW_HIDE) both cause Firefox to suspend its renderer; the JS event
    loop freezes and page.goto never completes. Use offscreen_all_mozilla_windows
    instead.
    """
    if sys.platform != "win32":
        return 0

    hidden = [0]

    def _cb(hwnd, _lparam):
        if user32.IsWindowVisible(hwnd) and _is_mozilla_window(hwnd):
            if user32.IsIconic(hwnd):
                return True
            if user32.ShowWindow(hwnd, MOZILLA_HIDE_SW_CMD):
                hidden[0] += 1
        return True

    user32.EnumWindows(WNDENUMPROC(_cb), 0)
    return hidden[0]


# ------------------ OFFSCREEN APPROACH (renderer-safe) ------------------

def _is_already_offscreen(hwnd) -> bool:
    """Check whether a window is already parked off-screen — avoid log spam
    by skipping ones we've already moved."""
    if sys.platform != "win32":
        return False
    rect = wintypes.RECT()
    if not user32.GetWindowRect(hwnd, ctypes.byref(rect)):
        return False
    # Off-screen threshold: any window whose top-left is below -10000 in either
    # axis is considered ours (well outside any real monitor layout).
    return rect.left < -10000 and rect.top < -10000


def move_window_offscreen(hwnd) -> bool:
    """
    Park one window at (-32000, -32000). Doesn't resize, doesn't activate,
    doesn't z-order. Firefox's renderer keeps painting normally because the
    window is still flagged visible to the OS — it just draws to coordinates
    no monitor covers.
    """
    if sys.platform != "win32":
        return False
    flags = SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE
    return bool(user32.SetWindowPos(hwnd, HWND_TOP, OFFSCREEN_X, OFFSCREEN_Y, 0, 0, flags))


def offscreen_all_mozilla_windows() -> int:
    """
    Move every visible Mozilla-class top-level window off-screen.
    PID-agnostic — covers any number of concurrent Camoufox processes in one
    pass. Returns count moved this call (excludes already-offscreen windows).
    """
    if sys.platform != "win32":
        return 0
    moved = [0]

    def _cb(hwnd, _lparam):
        if user32.IsWindowVisible(hwnd) and _is_mozilla_window(hwnd):
            if _is_already_offscreen(hwnd):
                return True
            if move_window_offscreen(hwnd):
                moved[0] += 1
        return True

    user32.EnumWindows(WNDENUMPROC(_cb), 0)
    return moved[0]


def start_global_mozilla_offscreen_watcher(stop_flag, poll_interval_s: float = 0.3) -> None:
    """
    Background loop that continuously parks any newly-spawned Camoufox /
    Firefox window off-screen. Replacement for start_global_mozilla_hide_watcher,
    which used ShowWindow and wedged the FF renderer.

    Single thread, scales to N concurrent Camoufox workers.
    """
    if sys.platform != "win32":
        return
    while not stop_flag.is_set():
        offscreen_all_mozilla_windows()
        time.sleep(poll_interval_s)


# Back-compat alias so existing callers that imported the old name still work
# (they'll get the renderer-safe behaviour).
start_global_mozilla_hide_watcher = start_global_mozilla_offscreen_watcher
