"""
Virtual-desktop based window hide for Camoufox/Firefox.

Why this and not win32 ShowWindow / off-screen positioning:
  - SW_HIDE and SW_SHOWMINNOACTIVE both suspend FF's renderer (wedge).
  - SetWindowPos off-screen still suspends WebRender compositing (no shape JS).
  - Disabling WebRender + off-screen still wedges.

Windows virtual desktops are the only approach that keeps FF's renderer fully
active while keeping the windows off the user's view: the FF window is still
on a real monitor with a real compositor, but it's on a different desktop the
user isn't looking at. FF can't tell the difference.

This module uses pyvda (a thin ctypes/COM wrapper) to:
  1. Ensure a 2nd virtual desktop exists
  2. Continuously move any visible Mozilla-class window to it

The user stays on desktop #1 the whole time. Hidden harvesting is invisible.
"""

from __future__ import annotations

import sys
import time
from typing import List, Optional

if sys.platform == "win32":
    import ctypes
    from ctypes import wintypes

    user32 = ctypes.windll.user32

    WNDENUMPROC = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.HWND, wintypes.LPARAM)

    user32.IsWindowVisible.argtypes = [wintypes.HWND]
    user32.IsWindowVisible.restype = wintypes.BOOL
    user32.GetClassNameW.argtypes = [wintypes.HWND, ctypes.c_wchar_p, ctypes.c_int]
    user32.GetClassNameW.restype = ctypes.c_int
    user32.EnumWindows.argtypes = [WNDENUMPROC, wintypes.LPARAM]
    user32.EnumWindows.restype = wintypes.BOOL
    user32.GetForegroundWindow.restype = wintypes.HWND
    user32.SetForegroundWindow.argtypes = [wintypes.HWND]
    user32.SetForegroundWindow.restype = wintypes.BOOL


def _is_mozilla(hwnd) -> bool:
    if sys.platform != "win32":
        return False
    buf = ctypes.create_unicode_buffer(256)
    user32.GetClassNameW(hwnd, buf, 256)
    cls = buf.value
    return cls.startswith("Mozilla") or cls.startswith("Gecko")


def _enumerate_visible_mozilla_hwnds() -> List[int]:
    out: List[int] = []

    def _cb(hwnd, _lparam):
        if user32.IsWindowVisible(hwnd) and _is_mozilla(hwnd):
            out.append(hwnd)
        return True

    user32.EnumWindows(WNDENUMPROC(_cb), 0)
    return out


_TARGET_DESKTOP = None  # cached pyvda.VirtualDesktop for the hidden desktop


def ensure_hidden_desktop():
    """
    Return a pyvda.VirtualDesktop pointing at a "hidden" desktop (not the one
    the user is currently on). Creates a second desktop if only one exists.
    Cached after first call so we don't re-resolve every poll.
    """
    global _TARGET_DESKTOP
    if _TARGET_DESKTOP is not None:
        return _TARGET_DESKTOP

    # Lazy import so non-win32 callers don't break.
    from pyvda import VirtualDesktop, get_virtual_desktops

    desks = get_virtual_desktops()
    current = VirtualDesktop.current()
    # Pick the first desktop that isn't the user's current one.
    target = None
    for d in desks:
        if d.number != current.number:
            target = d
            break
    if target is None:
        # Only one desktop exists — create a second.
        target = VirtualDesktop.create()
    _TARGET_DESKTOP = target
    return target


def move_all_mozilla_to_hidden_desktop() -> int:
    """
    Move every visible Mozilla-class top-level window to the hidden desktop.

    Important UX detail: when Windows moves a FOREGROUND window between virtual
    desktops, it can drag the user's view to follow it. We work around this
    by capturing the current foreground HWND BEFORE moving any FF windows, and
    restoring focus to it AFTER the move. Net effect: user stays on their
    current desktop even as FF windows fly off to the hidden one.

    Returns count moved this call.
    """
    if sys.platform != "win32":
        return 0

    from pyvda import AppView, VirtualDesktop

    target = ensure_hidden_desktop()
    user_desktop_before = VirtualDesktop.current()
    saved_foreground = user32.GetForegroundWindow()

    moved = 0
    for hwnd in _enumerate_visible_mozilla_hwnds():
        try:
            view = AppView(hwnd=hwnd)
            try:
                cur = view.desktop
                if cur is not None and cur.number == target.number:
                    continue  # already on hidden desktop, no-op
            except Exception:
                pass
            view.move(target)
            moved += 1
        except Exception:
            continue

    if moved > 0:
        # If Windows followed the moved FF window to the hidden desktop,
        # snap back to where the user actually was.
        try:
            now_desktop = VirtualDesktop.current()
            if now_desktop.number != user_desktop_before.number:
                user_desktop_before.go(allow_set_foreground=False)
        except Exception:
            pass
        # Restore focus to whatever window the user had before our move.
        if saved_foreground:
            try:
                user32.SetForegroundWindow(saved_foreground)
            except Exception:
                pass

    return moved


def start_virtual_desktop_hide_watcher(stop_flag, poll_interval_s: float = 0.3) -> None:
    """
    Background loop that continuously parks any newly-spawned Camoufox /
    Firefox window off-screen. Off-screen positioning (SetWindowPos to
    -32000,-32000) keeps the FF renderer fully active while hiding the window
    from the user — identical to the VD approach but without the COM API
    dependency that fails on Windows Server editions.
    """
    if sys.platform != "win32":
        return
    from util_hide_window import start_global_mozilla_offscreen_watcher
    start_global_mozilla_offscreen_watcher(stop_flag, poll_interval_s)
