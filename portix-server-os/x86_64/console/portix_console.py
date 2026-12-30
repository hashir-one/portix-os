#!/usr/bin/env python3
"""PortixOS Server — Native GTK3 + Cairo Appliance Console (zero Chromium / zero WebKit).

Runs directly on Xorg (SWcursor) + openbox on the physical server screen (~15-25 MB RAM).
All firewall, hosting, client, DNS, VLAN, Guest AP, and Docker controls stay available
remotely at http://<server-ip>:8443 from any phone or PC browser.
"""

from __future__ import annotations

import argparse
import http.cookiejar
import json
import os
import re
import signal
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Callable, Dict, List, Optional, Tuple

# ---------------------------------------------------------------------------
# Pure-Python ISO/IEC 18004 Byte-mode QR Encoder (V1-V5, EC-L, Mask 0)
# Exact port of verified ui/src/components/QRCode.tsx — 100% offline.
# ---------------------------------------------------------------------------

_GF_EXP = [0] * 512
_GF_LOG = [0] * 256
_x = 1
for _i in range(255):
    _GF_EXP[_i] = _x
    _GF_LOG[_x] = _i
    _x <<= 1
    if _x & 0x100:
        _x ^= 0x11D
for _i in range(255, 512):
    _GF_EXP[_i] = _GF_EXP[_i - 255]

_VER_SPECS: List[Tuple[int, int, int, int, List[int]]] = [
    (1, 21, 19, 7, []),
    (2, 25, 34, 10, [6, 18]),
    (3, 29, 55, 15, [6, 22]),
    (4, 33, 80, 20, [6, 26]),
    (5, 37, 108, 26, [6, 30]),
]


def _gf_mul(a: int, b: int) -> int:
    return 0 if (a == 0 or b == 0) else _GF_EXP[_GF_LOG[a] + _GF_LOG[b]]


def _rs_encode(data: bytes, ec_len: int) -> bytes:
    poly = [1]
    for i in range(ec_len):
        nxt = [0] * (len(poly) + 1)
        g = _GF_EXP[i]
        for j, v in enumerate(poly):
            nxt[j] ^= v
            nxt[j + 1] ^= _gf_mul(v, g)
        poly = nxt
    buf = list(data) + [0] * ec_len
    for i in range(len(data)):
        coef = buf[i]
        if coef:
            for j, v in enumerate(poly):
                buf[i + j] ^= _gf_mul(v, coef)
    return bytes(buf[len(data):])


def encode_qr(text: str) -> Tuple[List[List[bool]], bool]:
    raw = text.encode("utf-8")
    max_spec = _VER_SPECS[-1]
    if len(raw) + 2 > max_spec[2]:
        return [], True
    spec = max_spec
    for cand in _VER_SPECS:
        if len(raw) + 2 <= cand[2]:
            spec = cand
            break
    _, size, data_cap, ec_len, align = spec

    bits: List[int] = []

    def push(val: int, length: int) -> None:
        for i in range(length - 1, -1, -1):
            bits.append((val >> i) & 1)

    push(0b0100, 4)
    push(len(raw), 8)
    for b in raw:
        push(b, 8)
    rem = data_cap * 8 - len(bits)
    for _ in range(min(4, rem)):
        bits.append(0)
    while len(bits) % 8 != 0:
        bits.append(0)

    data = bytearray(data_cap)
    for i in range(len(bits) // 8):
        v = 0
        for j in range(8):
            v = (v << 1) | bits[i * 8 + j]
        data[i] = v
    pads = (0xEC, 0x11)
    for p_idx, i in enumerate(range(len(bits) // 8, data_cap)):
        data[i] = pads[p_idx & 1]

    full = bytes(data) + _rs_encode(bytes(data), ec_len)
    grid = [[False] * size for _ in range(size)]
    used = [[False] * size for _ in range(size)]

    def set_mod(r: int, c: int, val: bool, mark: bool = True) -> None:
        if 0 <= r < size and 0 <= c < size:
            grid[r][c] = val
            if mark:
                used[r][c] = True

    def finder(r0: int, c0: int) -> None:
        for dr in range(-1, 8):
            for dc in range(-1, 8):
                inside = 0 <= dr <= 6 and 0 <= dc <= 6
                dark = inside and (
                    dr in (0, 6) or dc in (0, 6) or (2 <= dr <= 4 and 2 <= dc <= 4)
                )
                set_mod(r0 + dr, c0 + dc, dark)

    finder(0, 0)
    finder(0, size - 7)
    finder(size - 7, 0)
    for i in range(8, size - 8):
        set_mod(6, i, i % 2 == 0)
        set_mod(i, 6, i % 2 == 0)
    for ar in align:
        for ac in align:
            if used[ar][ac]:
                continue
            for dr in range(-2, 3):
                for dc in range(-2, 3):
                    set_mod(ar + dr, ac + dc, max(abs(dr), abs(dc)) != 1)
    set_mod(size - 8, 8, True)
    for i in range(9):
        if i != 6:
            used[8][i] = True
            used[i][8] = True
    for i in range(8):
        used[8][size - 1 - i] = True
        used[size - 1 - i][8] = True

    bit_idx = 0
    up = True
    col = size - 1
    while col > 0:
        if col == 6:
            col -= 1
        for step in range(size):
            r = size - 1 - step if up else step
            for dc in range(2):
                c = col - dc
                if used[r][c]:
                    continue
                if bit_idx < len(full) * 8:
                    bit = ((full[bit_idx >> 3] >> (7 - (bit_idx & 7))) & 1) == 1
                else:
                    bit = False
                bit_idx += 1
                grid[r][c] = (not bit) if (r + c) % 2 == 0 else bit
        up = not up
        col -= 2

    fmt = 0x77C4
    for i in range(15):
        bit = ((fmt >> i) & 1) == 1
        if i < 6:
            grid[i][8] = bit
        elif i < 8:
            grid[i + 1][8] = bit
        else:
            grid[size - 15 + i][8] = bit

        if i < 8:
            grid[8][size - 1 - i] = bit
        elif i < 9:
            grid[8][15 - i] = bit
        else:
            grid[8][14 - i] = bit
    return grid, False


# ---------------------------------------------------------------------------
# Pure-Python Local API Client (in-memory cookie jar + CSRF Origin header)
# ---------------------------------------------------------------------------

HOSTNAME_RE = re.compile(r"^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

TIMEZONES = [
    "UTC",
    "Asia/Kolkata",
    "Asia/Dubai",
    "Asia/Singapore",
    "Asia/Tokyo",
    "Europe/London",
    "Europe/Berlin",
    "Europe/Paris",
    "America/New_York",
    "America/Chicago",
    "America/Los_Angeles",
    "Australia/Sydney",
]

KEYMAPS = [
    ("us", "US English (QWERTY)"),
    ("gb", "UK English"),
    ("de", "German (QWERTZ)"),
    ("fr", "French (AZERTY)"),
    ("es", "Spanish"),
    ("in", "Indian English"),
]


class APIError(RuntimeError):
    def __init__(self, message: str, status: int = 0) -> None:
        super().__init__(message)
        self.status = status


class PortixClient:
    def __init__(self, base_url: str = "http://127.0.0.1:8443", timeout: float = 12.0) -> None:
        self.base_url = base_url.rstrip("/")
        self.timeout = timeout
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))

    def request(self, method: str, path: str, body: Any = None, timeout: Optional[float] = None) -> Any:
        url = self.base_url + path
        headers: Dict[str, str] = {"Origin": self.base_url, "Accept": "application/json"}
        data: Optional[bytes] = None
        if body is not None:
            data = json.dumps(body).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(url, data=data, headers=headers, method=method.upper())
        try:
            with self.opener.open(req, timeout=timeout or self.timeout) as resp:
                raw = resp.read().decode("utf-8", errors="replace")
                if not raw:
                    return None
                return json.loads(raw)
        except urllib.error.HTTPError as exc:
            msg = f"HTTP {exc.code}"
            try:
                err_obj = json.loads(exc.read().decode("utf-8", errors="replace"))
                err_str = str(err_obj.get("error", "")).strip()
                det_str = str(err_obj.get("detail", "")).strip()
                if err_str and det_str and det_str != err_str:
                    msg = f"{err_str} ({det_str})"
                elif err_str:
                    msg = err_str
            except Exception:
                pass
            raise APIError(msg, exc.code) from exc
        except urllib.error.URLError as exc:
            raise APIError(f"Daemon unreachable: {exc.reason}", 0) from exc
        except json.JSONDecodeError as exc:
            raise APIError("Unexpected non-JSON response from daemon", 0) from exc

    def get(self, path: str, timeout: Optional[float] = None) -> Any:
        return self.request("GET", path, None, timeout)

    def post(self, path: str, body: Any = None, timeout: Optional[float] = None) -> Any:
        return self.request("POST", path, body if body is not None else {}, timeout)

    def put(self, path: str, body: Any, timeout: Optional[float] = None) -> Any:
        return self.request("PUT", path, body, timeout)

    def delete(self, path: str, timeout: Optional[float] = None) -> Any:
        return self.request("DELETE", path, None, timeout)

    def clear_cookies(self) -> None:
        self.jar.clear()


def is_valid_ipv4(ip: str) -> bool:
    parts = ip.split(".")
    if len(parts) != 4:
        return False
    return all(p.isdigit() and 0 <= int(p) <= 255 for p in parts)


def primary_access_url(status: Optional[Dict[str, Any]]) -> str:
    if not status:
        return "http://portix.local:8443"
    for item in status.get("access_urls") or []:
        if item.get("primary") and item.get("url"):
            return str(item["url"])
    ip = str(status.get("primary_ip") or "")
    if is_valid_ipv4(ip):
        return f"http://{ip}:8443"
    hn = str(status.get("hostname") or "portix-server")
    return f"http://{hn}.local:8443"


def detect_default_mode() -> str:
    live = os.path.exists("/etc/portix/.live-iso")
    try_live = os.path.exists("/etc/portix/.try-live")
    return "installer" if (live and not try_live) else "console"


# ---------------------------------------------------------------------------
# Swiss Precision Graphite GTK3 Styling & Widgets
# ---------------------------------------------------------------------------

SWISS_CSS = b"""
window, .canvas-bg {
    background-color: #0C0D0F;
    color: #F4F5F7;
    font-family: "DejaVu Sans", "Liberation Sans", sans-serif;
    font-size: 13px;
}
.rail {
    background-color: #111316;
    border-right: 1px solid #23272F;
}
.topbar {
    background-color: #111316;
    border-bottom: 1px solid #23272F;
}
.card {
    background-color: #16191E;
    border: 1px solid #23272F;
    border-radius: 6px;
    padding: 14px 16px;
}
.card-tight {
    background-color: #16191E;
    border: 1px solid #23272F;
    border-radius: 6px;
    padding: 10px 12px;
}
.card-sub {
    background-color: #0C0D0F;
    border: 1px solid #23272F;
    border-radius: 5px;
    padding: 8px 10px;
}
.mono {
    font-family: "DejaVu Sans Mono", "Liberation Mono", monospace;
}
.title {
    font-size: 20px;
    font-weight: 700;
    color: #F4F5F7;
}
.heading {
    font-size: 15px;
    font-weight: 600;
    color: #F4F5F7;
}
.label-muted {
    color: #A1AAB8;
    font-size: 12px;
}
.label-dim {
    color: #8B95A5;
    font-size: 11px;
}
.metric-val {
    font-family: "DejaVu Sans Mono", monospace;
    font-size: 22px;
    font-weight: 700;
    color: #F4F5F7;
}
.pill {
    background-color: #0C0D0F;
    border: 1px solid #23272F;
    border-radius: 4px;
    padding: 3px 8px;
    font-family: "DejaVu Sans Mono", monospace;
    font-size: 11px;
    color: #A1AAB8;
}
.pill-ok {
    background-color: #12261C;
    border: 1px solid #1E5C3A;
    color: #4ADE80;
}
.pill-warn {
    background-color: #261E0F;
    border: 1px solid #6E4E14;
    color: #FBBF24;
}
.pill-bad {
    background-color: #291517;
    border: 1px solid #73262A;
    color: #F87171;
}
.pill-cobalt {
    background-color: #122036;
    border: 1px solid #244F8C;
    color: #60A5FA;
}
.banner-err {
    background-color: #291517;
    border: 1px solid #73262A;
    border-radius: 4px;
    padding: 8px 12px;
    color: #F87171;
    font-size: 12px;
}
.banner-ok {
    background-color: #12261C;
    border: 1px solid #1E5C3A;
    border-radius: 4px;
    padding: 8px 12px;
    color: #4ADE80;
    font-size: 12px;
}
.banner-warn {
    background-color: #261E0F;
    border: 1px solid #6E4E14;
    border-radius: 4px;
    padding: 8px 12px;
    color: #FBBF24;
    font-size: 12px;
}
button {
    background-image: none;
    background-color: #1D2128;
    color: #F4F5F7;
    border: 1px solid #2D333E;
    border-radius: 4px;
    padding: 6px 12px;
    min-height: 30px;
    font-size: 12px;
    font-weight: 500;
    box-shadow: none;
}
button:hover {
    background-color: #262C36;
    border-color: #3C4554;
}
button:disabled {
    opacity: 0.5;
}
button.btn-primary {
    background-color: #2563EB;
    border-color: #2563EB;
    color: #FFFFFF;
}
button.btn-primary:hover {
    background-color: #1D4ED8;
    border-color: #1D4ED8;
}
button.btn-danger {
    background-color: #DC2626;
    border-color: #DC2626;
    color: #FFFFFF;
}
button.btn-danger:hover {
    background-color: #B91C1C;
    border-color: #B91C1C;
}
button.btn-selected {
    background-color: #122036;
    border-color: #60A5FA;
    color: #60A5FA;
}
button.osk-key {
    background-color: #1D2128;
    border: 1px solid #2D333E;
    color: #F4F5F7;
    font-family: "DejaVu Sans Mono", monospace;
    font-size: 12px;
    font-weight: 600;
    min-height: 34px;
    min-width: 28px;
    padding: 4px 6px;
}
button.osk-key:hover {
    border-color: #60A5FA;
}
.osk-panel {
    background-color: #111316;
    border-top: 1px solid #23272F;
}
entry, combobox button {
    background-image: none;
    background-color: #0C0D0F;
    color: #F4F5F7;
    border: 1px solid #2D333E;
    border-radius: 4px;
    min-height: 32px;
    padding: 4px 8px;
    font-family: "DejaVu Sans Mono", monospace;
    font-size: 12px;
    box-shadow: none;
}
entry:focus {
    border-color: #2563EB;
}
progressbar trough {
    background-color: #1D2128;
    border-radius: 3px;
    min-height: 7px;
    border: none;
}
progressbar progress {
    background-color: #2563EB;
    border-radius: 3px;
    min-height: 7px;
    border: none;
}
progressbar.bar-ok progress {
    background-color: #4ADE80;
}
progressbar.bar-warn progress {
    background-color: #FBBF24;
}
progressbar.bar-bad progress {
    background-color: #F87171;
}
textview, textview text {
    background-color: #0C0D0F;
    color: #A1AAB8;
    font-family: "DejaVu Sans Mono", monospace;
    font-size: 11px;
}
dialog {
    background-color: #16191E;
    color: #F4F5F7;
}
.step-row {
    border-radius: 4px;
    padding: 6px 8px;
    color: #8B95A5;
    font-size: 12px;
}
.step-active {
    background-color: #1D2128;
    color: #F4F5F7;
    font-weight: 600;
}
.step-done {
    color: #4ADE80;
}
"""


def run_gui(args: argparse.Namespace) -> int:
    import math
    import gi

    os.environ.setdefault("NO_AT_BRIDGE", "1")
    gi.require_version("Gtk", "3.0")
    gi.require_version("Gdk", "3.0")
    gi.require_version("Pango", "1.0")
    from gi.repository import Gdk, GLib, Gtk, Pango
    import cairo

    provider = Gtk.CssProvider()
    try:
        provider.load_from_data(SWISS_CSS)
        screen = Gdk.Screen.get_default()
        if screen is not None:
            Gtk.StyleContext.add_provider_for_screen(
                screen, provider, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION
            )
    except Exception as exc:
        print(f"portix-console: warning: CSS theme load failed ({exc})", file=sys.stderr, flush=True)

    def add_cls(widget: Gtk.Widget, *names: str) -> Gtk.Widget:
        ctx = widget.get_style_context()
        for n in names:
            ctx.add_class(n)
        return widget

    def make_label(text: str, *classes: str, xalign: float = 0.0, wrap: bool = False) -> Gtk.Label:
        lbl = Gtk.Label(label=text)
        lbl.set_xalign(xalign)
        lbl.set_line_wrap(wrap)
        if wrap:
            lbl.set_line_wrap_mode(Pango.WrapMode.WORD_CHAR)
        add_cls(lbl, *classes)
        return lbl

    def make_logo(size: int = 34) -> Gtk.DrawingArea:
        area = Gtk.DrawingArea()
        area.set_size_request(size, size)

        def on_draw(_w: Gtk.Widget, cr: cairo.Context) -> bool:
            cx = cy = size / 2.0
            r = size * 0.42
            pts = [
                (cx + r * math.sin(math.radians(60 * i)), cy - r * math.cos(math.radians(60 * i)))
                for i in range(6)
            ]
            cr.set_line_width(max(1.8, size * 0.065))
            cr.set_line_join(cairo.LINE_JOIN_ROUND)
            cr.set_line_cap(cairo.LINE_CAP_ROUND)
            cr.set_source_rgb(0.957, 0.961, 0.969)
            cr.move_to(*pts[0])
            for pt in pts[1:]:
                cr.line_to(*pt)
            cr.close_path()
            cr.stroke()
            # Inner `>`
            s = size * 0.14
            cr.move_to(cx - s * 1.15, cy - s * 1.0)
            cr.line_to(cx + s * 0.15, cy)
            cr.line_to(cx - s * 1.15, cy + s * 1.0)
            cr.stroke()
            # Cobalt `_`
            cr.set_source_rgb(0.231, 0.510, 0.965)
            cr.move_to(cx + s * 0.45, cy + s * 0.95)
            cr.line_to(cx + s * 1.45, cy + s * 0.95)
            cr.stroke()
            return False

        area.connect("draw", on_draw)
        return area

    class QRWidget(Gtk.DrawingArea):
        def __init__(self, size: int = 148) -> None:
            super().__init__()
            self.qr_size = size
            self.value = "http://portix.local:8443"
            self.grid: List[List[bool]] = []
            self.too_long = False
            self.set_size_request(size, size)
            self.set_halign(Gtk.Align.START)
            self.set_valign(Gtk.Align.START)
            self.connect("draw", self._draw)
            self.set_value(self.value)

        def set_value(self, val: str) -> None:
            clean = val or "http://portix.local:8443"
            if clean == self.value and self.grid:
                return
            self.value = clean
            self.grid, self.too_long = encode_qr(clean)
            self.queue_draw()

        def _draw(self, _w: Gtk.Widget, cr: cairo.Context) -> bool:
            s = float(self.qr_size)
            cr.set_source_rgb(1, 1, 1)
            cr.rectangle(0, 0, s, s)
            cr.fill()
            if self.too_long or not self.grid:
                cr.set_source_rgb(0.05, 0.05, 0.06)
                cr.select_font_face("DejaVu Sans Mono", cairo.FONT_SLANT_NORMAL, cairo.FONT_WEIGHT_BOLD)
                cr.set_font_size(11)
                cr.move_to(12, s / 2)
                cr.show_text("URL > 106B")
                return False
            quiet = 4
            dim = len(self.grid) + quiet * 2
            cell = s / dim
            cr.set_source_rgb(0.047, 0.051, 0.059)
            for r, row in enumerate(self.grid):
                for c, dark in enumerate(row):
                    if dark:
                        cr.rectangle((c + quiet) * cell, (r + quiet) * cell, cell + 0.15, cell + 0.15)
            cr.fill()
            return False

    class NativeOSK(Gtk.Box):
        def __init__(self, get_target: Callable[[], Optional[Gtk.Entry]]) -> None:
            super().__init__(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            add_cls(self, "osk-panel")
            self.set_border_width(8)
            self.get_target = get_target
            self.layout_mode = "qwerty"
            self.shift = False
            self.caps = False

            hdr = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
            self.title_lbl = make_label("ON-SCREEN KEYBOARD", "label-dim", "mono")
            hdr.pack_start(self.title_lbl, True, True, 0)
            self.btn_modes: Dict[str, Gtk.Button] = {}
            for m, lbl in (("qwerty", "ABC"), ("sym", "SYM"), ("num", "123")):
                b = Gtk.Button(label=lbl)
                b.set_can_focus(False)
                b.connect("clicked", lambda _w, mode=m: self.set_layout(mode))
                add_cls(b, "osk-key")
                self.btn_modes[m] = b
                hdr.pack_start(b, False, False, 0)
            b_hide = Gtk.Button(label="Hide")
            b_hide.set_can_focus(False)
            b_hide.connect("clicked", lambda _w: self.hide())
            hdr.pack_start(b_hide, False, False, 0)
            self.pack_start(hdr, False, False, 0)

            self.rows_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            self.pack_start(self.rows_box, False, False, 0)
            self.set_layout("qwerty")
            self.set_no_show_all(True)
            self.hide()

        def set_layout(self, mode: str) -> None:
            self.layout_mode = mode
            for m, b in self.btn_modes.items():
                ctx = b.get_style_context()
                if m == mode:
                    ctx.add_class("btn-primary")
                else:
                    ctx.remove_class("btn-primary")
            self._rebuild_rows()

        def _tap(self, key: str) -> None:
            ent = self.get_target()
            if ent is None or not ent.get_editable():
                return
            pos = ent.get_position()
            if key == "Backspace":
                if ent.get_selection_bounds():
                    ent.delete_selection()
                elif pos > 0:
                    ent.delete_text(pos - 1, pos)
                    ent.set_position(pos - 1)
                return
            if key == "Clear":
                ent.set_text("")
                return
            if ent.get_selection_bounds():
                ent.delete_selection()
                pos = ent.get_position()
            ent.insert_text(key, pos)
            ent.set_position(pos + len(key))
            if self.shift and not self.caps and len(key) == 1:
                self.shift = False
                self._rebuild_rows()

        def _key_btn(self, label: str, val: str, expand: bool = True, primary: bool = False) -> Gtk.Button:
            b = Gtk.Button(label=label)
            b.set_can_focus(False)
            add_cls(b, "osk-key")
            if primary:
                add_cls(b, "btn-primary")
            if val == "__shift__":
                b.connect("clicked", self._toggle_shift)
            elif val == "__done__":
                b.connect("clicked", lambda _w: self.hide())
            else:
                b.connect("clicked", lambda _w, v=val: self._tap(v))
            b.set_hexpand(expand)
            return b

        def _toggle_shift(self, _w: Gtk.Button) -> None:
            if self.shift and not self.caps:
                self.caps = True
                self.shift = False
            elif self.caps:
                self.caps = False
            else:
                self.shift = True
            self._rebuild_rows()

        def _rebuild_rows(self) -> None:
            for child in self.rows_box.get_children():
                self.rows_box.remove(child)
            upper = self.shift or self.caps
            if self.layout_mode == "num":
                rows = [["7", "8", "9"], ["4", "5", "6"], ["1", "2", "3"], [".", "0", "-"]]
                for r in rows:
                    hb = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=4)
                    hb.set_homogeneous(True)
                    for ch in r:
                        hb.pack_start(self._key_btn(ch, ch), True, True, 0)
                    self.rows_box.pack_start(hb, False, False, 0)
                last = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=4)
                last.pack_start(self._key_btn("Backspace", "Backspace"), True, True, 0)
                last.pack_start(self._key_btn("Clear", "Clear"), True, True, 0)
                last.pack_start(self._key_btn("Done", "__done__", primary=True), True, True, 0)
                self.rows_box.pack_start(last, False, False, 0)
            else:
                if self.layout_mode == "sym":
                    rows = [
                        list("!@#$%^&*()"),
                        list("_+=[]{}|;:"),
                        list("'\",<>?/\\~`"),
                    ]
                else:
                    rows = [
                        list("1234567890"),
                        list("qwertyuiop"),
                        list("asdfghjkl"),
                        list("zxcvbnm.-"),
                    ]
                for idx, r in enumerate(rows):
                    hb = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=4)
                    if self.layout_mode == "qwerty" and idx == 3:
                        lbl = "CAPS" if self.caps else "Shift"
                        hb.pack_start(
                            self._key_btn(lbl, "__shift__", expand=False, primary=(self.shift or self.caps)),
                            False,
                            False,
                            0,
                        )
                    for ch in r:
                        out = ch.upper() if (self.layout_mode == "qwerty" and upper and ch.isalpha()) else ch
                        hb.pack_start(self._key_btn(out, out), True, True, 0)
                    self.rows_box.pack_start(hb, False, False, 0)
                last = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=4)
                last.pack_start(self._key_btn("Space", " "), True, True, 0)
                last.pack_start(self._key_btn("_", "_", expand=False), False, False, 0)
                last.pack_start(self._key_btn("/", "/", expand=False), False, False, 0)
                last.pack_start(self._key_btn("Back", "Backspace", expand=False), False, False, 0)
                last.pack_start(self._key_btn("Done", "__done__", expand=False, primary=True), False, False, 0)
                self.rows_box.pack_start(last, False, False, 0)
            self.rows_box.show_all()

    class PortixConsoleApp(Gtk.Window):
        def __init__(self) -> None:
            super().__init__(title="PortixOS Server Console")
            self.client = PortixClient(args.api_url)
            self.mode = args.mode or detect_default_mode()
            self.closing = False
            self.unlocked = False
            self.last_status: Optional[Dict[str, Any]] = None
            self.active_entry: Optional[Gtk.Entry] = None
            self.poll_inflight = False

            self.set_decorated(False)
            disp_w = 1024
            disp_h = 768
            if args.windowed:
                self.set_default_size(1200, 720)
                disp_w, disp_h = 1200, 720
            else:
                dpy = Gdk.Display.get_default()
                mon = None
                if dpy is not None:
                    mon = dpy.get_primary_monitor() or (dpy.get_monitor(0) if dpy.get_n_monitors() > 0 else None)
                if mon is not None:
                    geo = mon.get_geometry()
                    disp_w = geo.width or 1024
                    disp_h = geo.height or 768
                self.fullscreen()
            self.compact = disp_w < 860
            add_cls(self, "canvas-bg")
            self.connect("destroy", self._on_destroy)

            self.root_vbox = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
            self.add(self.root_vbox)

            self.stack = Gtk.Stack()
            self.stack.set_transition_type(Gtk.StackTransitionType.NONE)
            self.root_vbox.pack_start(self.stack, True, True, 0)

            self.osk = NativeOSK(lambda: self.active_entry)
            self.root_vbox.pack_start(self.osk, False, False, 0)

            self._build_installer_page()
            self._build_status_page()
            self._build_admin_page()

            self.show_all()
            self._inst_update_nav()

            if self.mode == "installer":
                self.stack.set_visible_child_name("installer")
                self._inst_load_disks()
                self._inst_check_resume()
            else:
                self.stack.set_visible_child_name("status")
                self._refresh_status()
                GLib.timeout_add(3000, self._tick_status)

            # Enable subtle fade for user navigation AFTER initial page is mapped
            self.stack.set_transition_type(Gtk.StackTransitionType.CROSSFADE)
            self.stack.set_transition_duration(140)
            self.present()

        def run_selftest(self) -> bool:
            """Exercise every installer step, OSK layout, status view, and admin tab."""
            # Walk all installer steps + synthetic progress/error/done states
            for st_idx in (0, 1, 2, 3, 4, 5):
                self.inst_step = st_idx
                if st_idx == 4:
                    self.inst_selected_disk = "/dev/sda"
                    self._inst_populate_review()
                if st_idx == 5:
                    self.inst_start_ts = time.monotonic() - 12.0
                    self._inst_apply_status({
                        "running": True, "done": False, "pct": 42,
                        "stage": "Extracting Debian 12 rootfs...", "logs": ["[ 42%] Extracting..."],
                    })
                    self._inst_apply_status({
                        "running": False, "done": True, "pct": 42, "error": "simulated test error",
                        "stage": "Failed", "logs": ["[ERR] simulated test error"],
                    })
                    self._inst_apply_status({
                        "running": False, "done": True, "pct": 100, "error": "",
                        "stage": "Installation complete!", "logs": ["[100%] Done!"],
                    })
                self._inst_update_nav()
                while Gtk.events_pending():
                    Gtk.main_iteration()
            # Exercise NativeOSK across all layouts & Shift/CAPS
            self.osk.show()
            self.active_entry = self.in_host
            for m in ("qwerty", "sym", "num", "qwerty"):
                self.osk.set_layout(m)
            self.osk._toggle_shift(Gtk.Button())
            self.osk._tap("a")
            self.osk._toggle_shift(Gtk.Button())
            self.osk._toggle_shift(Gtk.Button())
            self.osk._tap("Backspace")
            self.osk.hide()
            # Exercise Status Home + Quick Admin tabs
            self.stack.set_visible_child_name("status")
            self._apply_status(self.client.get("/api/status/public"))
            self.stack.set_visible_child_name("admin")
            self._admin_refresh_all()
            while Gtk.events_pending():
                Gtk.main_iteration()
            print("SELFTEST_OK", flush=True)
            self.closing = True
            Gtk.main_quit()
            return False

        def _on_destroy(self, *_a: Any) -> None:
            self.closing = True
            Gtk.main_quit()

        def _track_entry(self, entry: Gtk.Entry) -> Gtk.Entry:
            def on_focus(w: Gtk.Entry, _ev: Any) -> bool:
                self.active_entry = w
                return False

            entry.connect("focus-in-event", on_focus)
            return entry

        def _toggle_osk(self, *_a: Any) -> None:
            if self.osk.get_visible():
                self.osk.hide()
            else:
                self.osk.show()

        def _bg(self, fn: Callable[[], Any], on_ok: Callable[[Any], None], on_err: Optional[Callable[[str], None]] = None) -> None:
            def worker() -> None:
                try:
                    res = fn()
                    if not self.closing:
                        GLib.idle_add(lambda r=res: (on_ok(r), False)[1])
                except Exception as exc:
                    if not self.closing and on_err is not None:
                        msg = str(exc)
                        GLib.idle_add(lambda m=msg: (on_err(m), False)[1])

            threading.Thread(target=worker, daemon=True).start()

        def _confirm(self, title: str, body: str, ok_label: str, danger: bool = False) -> bool:
            dlg = Gtk.MessageDialog(
                transient_for=self,
                flags=0,
                message_type=Gtk.MessageType.WARNING if danger else Gtk.MessageType.QUESTION,
                buttons=Gtk.ButtonsType.NONE,
                text=title,
            )
            dlg.format_secondary_text(body)
            dlg.add_button("Cancel", Gtk.ResponseType.CANCEL)
            btn = dlg.add_button(ok_label, Gtk.ResponseType.OK)
            add_cls(btn, "btn-danger" if danger else "btn-primary")
            resp = dlg.run()
            dlg.destroy()
            return resp == Gtk.ResponseType.OK

        def _prompt_power(self, action: str) -> None:
            label = "Reboot Now" if action == "reboot" else "Power Off"
            body = (
                "Active services, containers, and SSH sessions will stop cleanly."
                if action == "poweroff"
                else "PortixOS Server will flush disks and restart cleanly."
            )
            if not self._confirm(f"{label}?", body, label, danger=(action == "poweroff")):
                return

            def done(_r: Any) -> None:
                self._show_status_banner(
                    "Reboot command sent — restarting cleanly..." if action == "reboot" else "Power off command sent — shutting down safely...",
                    ok=True,
                )

            self._bg(
                lambda: self.client.post("/api/server/power", {"key": action, "value": "now"}),
                done,
                lambda m: self._show_status_banner(f"{label} failed: {m}", ok=False),
            )

        # ------------------------------------------------------------------
        # 1. NATIVE 6-STEP DISK INSTALLER
        # ------------------------------------------------------------------
        def _build_installer_page(self) -> None:
            self.inst_step = 0
            self.inst_disks: List[Dict[str, Any]] = []
            self.inst_selected_disk = ""
            self.inst_scheme = "mbr"
            self.inst_profile = "full"
            self.inst_lid = "server"
            self.inst_gw_mode = "host"
            self.inst_polling = False
            self.inst_done = False
            self.inst_err = ""
            self.inst_start_ts = 0.0

            outer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=0)
            rail = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10 if self.compact else 12)
            rail.set_size_request(156 if self.compact else 220, -1)
            rail.set_border_width(12 if self.compact else 18)
            add_cls(rail, "rail")

            brand = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8 if self.compact else 10)
            brand.pack_start(make_logo(26 if self.compact else 32), False, False, 0)
            bv = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=1)
            bv.pack_start(make_label("PortixOS", "heading"), False, False, 0)
            bv.pack_start(make_label("Native Installer", "label-dim", "mono"), False, False, 0)
            brand.pack_start(bv, True, True, 0)
            rail.pack_start(brand, False, False, 0)

            self.inst_step_labels: List[Gtk.Label] = []
            names = ["1  Welcome", "2  Identity", "3  Mode & Lid", "4  Target Disk", "5  Review", "6  Install"]
            steps_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            for nm in names:
                sl = make_label(nm, "step-row")
                self.inst_step_labels.append(sl)
                steps_box.pack_start(sl, False, False, 0)
            rail.pack_start(steps_box, False, False, 6)

            rail_foot = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
            osk_btn = Gtk.Button(label="OSK" if self.compact else "On-Screen Keyboard")
            osk_btn.connect("clicked", self._toggle_osk)
            rail_foot.pack_start(osk_btn, False, False, 0)
            rail_foot.pack_start(make_label("Debian 12 · BIOS/UEFI" if self.compact else "Debian 12 LTS · BIOS/UEFI", "label-dim", "mono"), False, False, 0)
            rail.pack_end(rail_foot, False, False, 0)
            outer.pack_start(rail, False, False, 0)

            main_col = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12 if self.compact else 14)
            main_col.set_border_width(14 if self.compact else 26)
            inst_scroll = Gtk.ScrolledWindow()
            inst_scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
            self.inst_stack = Gtk.Stack()
            inst_scroll.add(self.inst_stack)
            main_col.pack_start(inst_scroll, True, True, 0)

            # Step 0: Welcome
            s0 = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10 if self.compact else 14)
            s0.pack_start(make_label("Install PortixOS Server", "title"), False, False, 0)
            s0.pack_start(
                make_label(
                    "All-in-one Hosting Server, Home Firewall & Bandwidth Controller built on Debian 12 "
                    "(systemd, NetworkManager, nftables, Docker, Nginx, PHP, MariaDB) — zero browser engine on the console.",
                    "label-muted",
                    wrap=True,
                ),
                False,
                False,
                0,
            )
            grid0 = Gtk.Grid(column_spacing=12, row_spacing=10)
            grid0.set_column_homogeneous(True)
            for idx, (t, d) in enumerate([
                ("All-in-One Stack", "Docker, Nginx, PHP-FPM, MariaDB & Tunnels built in."),
                ("Firewall & Quotas", "Single-NIC or Dual-NIC GW with Mbps caps & GB quotas."),
                ("Legacy + UEFI", "Dual GRUB2 boots Toshiba A505 BIOS/MBR & modern UEFI."),
            ]):
                card = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=5)
                add_cls(card, "card-tight" if self.compact else "card")
                card.pack_start(make_label(t, "heading"), False, False, 0)
                card.pack_start(make_label(d, "label-muted", wrap=True), False, False, 0)
                if self.compact:
                    grid0.attach(card, 0, idx, 1, 1)
                else:
                    grid0.attach(card, idx, 0, 1, 1)
            s0.pack_start(grid0, False, False, 6)
            self.inst_stack.add_named(s0, "0")

            # Step 1: Identity
            s1 = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
            s1.pack_start(make_label("Server Identity & Security", "title"), False, False, 0)
            self.in_host = self._track_entry(Gtk.Entry(text="portix-server"))
            self.in_host.set_max_length(63)
            self.in_pw = self._track_entry(Gtk.Entry())
            self.in_pw.set_visibility(False)
            self.in_pw.set_placeholder_text("Min 8 chars (blank locks SSH password login)")
            self.in_pw2 = self._track_entry(Gtk.Entry())
            self.in_pw2.set_visibility(False)
            self.in_pw2.set_placeholder_text("Re-enter password")
            self.in_tz = Gtk.ComboBoxText()
            for tz in TIMEZONES:
                self.in_tz.append(tz, tz)
            self.in_tz.set_active_id("Asia/Kolkata")
            self.in_km = Gtk.ComboBoxText()
            for code, lbl in KEYMAPS:
                self.in_km.append(code, lbl)
            self.in_km.set_active_id("us")
            for lbl, w in [
                ("Hostname", self.in_host),
                ("Root / SSH Password", self.in_pw),
                ("Confirm Password", self.in_pw2),
                ("Timezone", self.in_tz),
                ("Keyboard Layout", self.in_km),
            ]:
                s1.pack_start(make_label(lbl, "label-muted"), False, False, 0)
                s1.pack_start(w, False, False, 0)
            self.in_id_err = make_label("", "banner-err", wrap=True)
            self.in_id_err.set_no_show_all(True)
            self.in_id_err.hide()
            s1.pack_start(self.in_id_err, False, False, 4)
            self.inst_stack.add_named(s1, "1")

            # Step 2: Mode / Profile / Lid
            s2 = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
            s2.pack_start(make_label("Default Mode, Profile & Lid Care", "title"), False, False, 0)
            self.gw_btns: Dict[str, Gtk.Button] = {}
            hb_gw = Gtk.Box(orientation=Gtk.Orientation.VERTICAL if self.compact else Gtk.Orientation.HORIZONTAL, spacing=8)
            hb_gw.set_homogeneous(True)
            for m, lbl in [("host", "Host Only\n(Safe default)"), ("single-nic-gw", "Single-NIC GW\n(1 port DHCP)"), ("dual-nic-gw", "Dual-NIC GW\n(WAN + LAN)")]:
                b = Gtk.Button(label=lbl)
                b.connect("clicked", lambda _w, mode=m: self._inst_set_gw(mode))
                self.gw_btns[m] = b
                hb_gw.pack_start(b, True, True, 0)
            s2.pack_start(hb_gw, False, False, 0)

            self.prof_btns: Dict[str, Gtk.Button] = {}
            hb_pr = Gtk.Box(orientation=Gtk.Orientation.VERTICAL if self.compact else Gtk.Orientation.HORIZONTAL, spacing=8)
            hb_pr.set_homogeneous(True)
            for p, lbl in [("full", "Full Hosting + NetOS\n(Docker, Nginx, PHP, DB)"), ("minimal", "Minimal Gateway\n(Firewall, SSH & Panel)")]:
                b = Gtk.Button(label=lbl)
                b.connect("clicked", lambda _w, pr=p: self._inst_set_prof(pr))
                self.prof_btns[p] = b
                hb_pr.pack_start(b, True, True, 0)
            s2.pack_start(hb_pr, False, False, 0)

            self.lid_btns: Dict[str, Gtk.Button] = {}
            hb_ld = Gtk.Box(orientation=Gtk.Orientation.VERTICAL if self.compact else Gtk.Orientation.HORIZONTAL, spacing=8)
            hb_ld.set_homogeneous(True)
            for ld, lbl in [("server", "Lid: Server (LCD Off)"), ("ignore", "Lid: Ignore"), ("suspend", "Lid: Suspend")]:
                b = Gtk.Button(label=lbl)
                b.connect("clicked", lambda _w, l=ld: self._inst_set_lid(l))
                self.lid_btns[ld] = b
                hb_ld.pack_start(b, True, True, 0)
            s2.pack_start(hb_ld, False, False, 0)
            self.inst_stack.add_named(s2, "2")

            # Step 3: Target Disk
            s3 = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
            hd3 = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            hd3.pack_start(make_label("Select Target Disk", "title"), True, True, 0)
            rel_btn = Gtk.Button(label="Reload Disks")
            rel_btn.connect("clicked", lambda _w: self._inst_load_disks())
            hd3.pack_start(rel_btn, False, False, 0)
            s3.pack_start(hd3, False, False, 0)
            self.inst_disk_err = make_label("", "banner-err", wrap=True)
            self.inst_disk_err.set_no_show_all(True)
            self.inst_disk_err.hide()
            s3.pack_start(self.inst_disk_err, False, False, 0)
            self.inst_disks_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
            s3.pack_start(self.inst_disks_box, False, False, 0)
            hb_sc = Gtk.Box(orientation=Gtk.Orientation.VERTICAL if self.compact else Gtk.Orientation.HORIZONTAL, spacing=8)
            hb_sc.set_homogeneous(True)
            self.scheme_btns: Dict[str, Gtk.Button] = {}
            for sc, lbl in [("mbr", "MBR (Legacy BIOS / A505)"), ("gpt", "GPT (UEFI + bios_grub)")]:
                b = Gtk.Button(label=lbl)
                b.connect("clicked", lambda _w, val=sc: self._inst_set_scheme(val))
                self.scheme_btns[sc] = b
                hb_sc.pack_start(b, True, True, 0)
            s3.pack_start(hb_sc, False, False, 6)
            self._inst_sync_mode_btns()
            self.inst_stack.add_named(s3, "3")

            # Step 4: Review
            s4 = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
            s4.pack_start(make_label("Review & Confirm", "title"), False, False, 0)
            self.inst_review_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
            add_cls(self.inst_review_box, "card")
            s4.pack_start(self.inst_review_box, False, False, 0)
            self.inst_warn_lbl = make_label("", "banner-warn", wrap=True)
            s4.pack_start(self.inst_warn_lbl, False, False, 0)
            self.inst_stack.add_named(s4, "4")

            # Step 5: Install Progress
            s5 = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
            h5 = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            self.inst_p_title = make_label("Installing PortixOS Server...", "title")
            self.inst_elapsed = make_label("0:00 elapsed", "label-dim", "mono", xalign=1.0)
            h5.pack_start(self.inst_p_title, True, True, 0)
            h5.pack_start(self.inst_elapsed, False, False, 0)
            s5.pack_start(h5, False, False, 0)

            st_row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            self.inst_stage = make_label("Ready", "label-muted", "mono")
            self.inst_pct_lbl = make_label("0%", "mono", xalign=1.0)
            st_row.pack_start(self.inst_stage, True, True, 0)
            st_row.pack_start(self.inst_pct_lbl, False, False, 0)
            s5.pack_start(st_row, False, False, 0)

            self.inst_bar = Gtk.ProgressBar()
            s5.pack_start(self.inst_bar, False, False, 0)

            self.inst_banner = make_label("", "banner-err", wrap=True)
            self.inst_banner.set_no_show_all(True)
            self.inst_banner.hide()
            s5.pack_start(self.inst_banner, False, False, 0)

            sw = Gtk.ScrolledWindow()
            sw.set_min_content_height(240)
            self.inst_log_view = Gtk.TextView()
            self.inst_log_view.set_editable(False)
            self.inst_log_view.set_cursor_visible(False)
            self.inst_log_view.set_wrap_mode(Gtk.WrapMode.WORD_CHAR)
            self.inst_log_buf = self.inst_log_view.get_buffer()
            sw.add(self.inst_log_view)
            add_cls(sw, "card-sub")
            s5.pack_start(sw, True, True, 0)
            self.inst_stack.add_named(s5, "5")

            # Footer controls
            nav = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            self.inst_back_btn = Gtk.Button(label="Back")
            self.inst_back_btn.set_no_show_all(True)
            self.inst_back_btn.hide()
            self.inst_back_btn.connect("clicked", self._inst_back)
            self.inst_console_btn = Gtk.Button(label="Live Status" if self.compact else "Open Live Status")
            self.inst_console_btn.connect("clicked", self._inst_open_status)
            self.inst_next_btn = Gtk.Button(label="Continue")
            add_cls(self.inst_next_btn, "btn-primary")
            self.inst_next_btn.connect("clicked", self._inst_next)
            self.inst_reboot_btn = Gtk.Button(label="Reboot Now")
            add_cls(self.inst_reboot_btn, "btn-primary")
            self.inst_reboot_btn.set_no_show_all(True)
            self.inst_reboot_btn.hide()
            self.inst_reboot_btn.connect("clicked", self._inst_reboot)

            nav.pack_start(self.inst_console_btn, False, False, 0)
            nav.pack_end(self.inst_next_btn, False, False, 0)
            nav.pack_end(self.inst_reboot_btn, False, False, 0)
            nav.pack_end(self.inst_back_btn, False, False, 0)
            main_col.pack_end(nav, False, False, 0)

            outer.pack_start(main_col, True, True, 0)
            self.stack.add_named(outer, "installer")
            self._inst_update_nav()

        def _inst_sync_mode_btns(self) -> None:
            for k, b in self.gw_btns.items():
                (b.get_style_context().add_class if k == self.inst_gw_mode else b.get_style_context().remove_class)("btn-selected")
            for k, b in self.prof_btns.items():
                (b.get_style_context().add_class if k == self.inst_profile else b.get_style_context().remove_class)("btn-selected")
            for k, b in self.lid_btns.items():
                (b.get_style_context().add_class if k == self.inst_lid else b.get_style_context().remove_class)("btn-selected")
            for k, b in self.scheme_btns.items():
                (b.get_style_context().add_class if k == self.inst_scheme else b.get_style_context().remove_class)("btn-selected")

        def _inst_set_gw(self, m: str) -> None:
            self.inst_gw_mode = m
            self._inst_sync_mode_btns()

        def _inst_set_prof(self, p: str) -> None:
            self.inst_profile = p
            self._inst_sync_mode_btns()

        def _inst_set_lid(self, l: str) -> None:
            self.inst_lid = l
            self._inst_sync_mode_btns()

        def _inst_set_scheme(self, s: str) -> None:
            self.inst_scheme = s
            self._inst_sync_mode_btns()

        def _inst_load_disks(self) -> None:
            self.inst_disk_err.hide()

            def ok(data: Any) -> None:
                self.inst_disks = data or []
                if not any(d.get("path") == self.inst_selected_disk and not d.get("is_boot") for d in self.inst_disks):
                    self.inst_selected_disk = next((d["path"] for d in self.inst_disks if not d.get("is_boot")), "")
                self._inst_render_disks()
                self._inst_update_nav()

            def err(msg: str) -> None:
                self.inst_disk_err.set_text(f"Failed to list disks: {msg}")
                self.inst_disk_err.show()

            self._bg(lambda: self.client.get("/api/installer/disks"), ok, err)

        def _inst_render_disks(self) -> None:
            for ch in self.inst_disks_box.get_children():
                self.inst_disks_box.remove(ch)
            if not self.inst_disks:
                self.inst_disks_box.pack_start(make_label("No disks detected. Click Reload Disks.", "label-muted"), False, False, 4)
            for d in self.inst_disks:
                path = str(d.get("path", ""))
                is_boot = bool(d.get("is_boot"))
                sz = float(d.get("size_gb", 0.0))
                tag = "LOCKED · BOOT" if is_boot else ("SELECTED" if path == self.inst_selected_disk else str(d.get("smart", "")))
                lbl = f"{path}   {d.get('model', '')}   ({sz:.1f} GB · {d.get('transport', '')})   [{tag}]"
                b = Gtk.Button(label=lbl)
                b.set_sensitive(not is_boot)
                if path == self.inst_selected_disk and not is_boot:
                    add_cls(b, "btn-selected")
                b.connect("clicked", lambda _w, p=path: self._inst_pick_disk(p))
                self.inst_disks_box.pack_start(b, False, False, 0)
            self.inst_disks_box.show_all()

        def _inst_pick_disk(self, path: str) -> None:
            self.inst_selected_disk = path
            self._inst_render_disks()
            self._inst_update_nav()

        def _inst_populate_review(self) -> None:
            for ch in self.inst_review_box.get_children():
                self.inst_review_box.remove(ch)
            pw = self.in_pw.get_text()
            rows = [
                ("Target Disk", self.inst_selected_disk or "—"),
                ("Partition Table", self.inst_scheme.upper()),
                ("Hostname", self.in_host.get_text().strip()),
                ("Root Password", "Custom password set" if pw else "Locked (console / SSH key only)"),
                ("Timezone", self.in_tz.get_active_id() or "UTC"),
                ("Keyboard Layout", (self.in_km.get_active_id() or "us").upper()),
                ("Profile", self.inst_profile),
                ("Default Gateway Mode", self.inst_gw_mode),
                ("Lid Policy", self.inst_lid),
            ]
            for k, v in rows:
                hb = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
                hb.pack_start(make_label(k, "label-muted"), True, True, 0)
                hb.pack_start(make_label(v, "mono", xalign=1.0), False, False, 0)
                self.inst_review_box.pack_start(hb, False, False, 0)
            self.inst_review_box.show_all()
            self.inst_warn_lbl.set_text(f"All existing data on {self.inst_selected_disk} will be permanently erased.")

        def _inst_update_nav(self) -> None:
            for i, sl in enumerate(self.inst_step_labels):
                ctx = sl.get_style_context()
                ctx.remove_class("step-active")
                ctx.remove_class("step-done")
                if i == self.inst_step:
                    ctx.add_class("step-active")
                elif i < self.inst_step:
                    ctx.add_class("step-done")
            self.inst_stack.set_visible_child_name(str(self.inst_step))
            self.inst_back_btn.set_visible(0 < self.inst_step < 5 or (self.inst_step == 5 and self.inst_done and bool(self.inst_err)))
            self.inst_reboot_btn.hide()
            if self.inst_step < 4:
                self.inst_next_btn.set_label("Continue")
                self.inst_next_btn.set_sensitive(self.inst_step != 3 or bool(self.inst_selected_disk))
                self.inst_next_btn.get_style_context().remove_class("btn-danger")
                self.inst_next_btn.get_style_context().add_class("btn-primary")
                self.inst_next_btn.show()
            elif self.inst_step == 4:
                self.inst_next_btn.set_label("Erase & Install")
                self.inst_next_btn.set_sensitive(bool(self.inst_selected_disk))
                self.inst_next_btn.get_style_context().remove_class("btn-primary")
                self.inst_next_btn.get_style_context().add_class("btn-danger")
                self.inst_next_btn.show()
            else:
                if self.inst_done and not self.inst_err:
                    self.inst_next_btn.hide()
                    self.inst_reboot_btn.show()
                elif self.inst_done and self.inst_err:
                    self.inst_next_btn.set_label("Retry Install")
                    self.inst_next_btn.set_sensitive(bool(self.inst_selected_disk))
                    self.inst_next_btn.get_style_context().remove_class("btn-danger")
                    self.inst_next_btn.get_style_context().add_class("btn-primary")
                    self.inst_next_btn.show()
                else:
                    self.inst_next_btn.hide()

        def _inst_back(self, *_a: Any) -> None:
            if self.inst_step == 5:
                self.inst_step = 4
                self.inst_err = ""
            elif self.inst_step > 0:
                self.inst_step -= 1
            self._inst_update_nav()

        def _inst_next(self, *_a: Any) -> None:
            if self.inst_step == 1:
                hn = self.in_host.get_text().strip()
                pw = self.in_pw.get_text()
                pw2 = self.in_pw2.get_text()
                if not HOSTNAME_RE.match(hn):
                    self.in_id_err.set_text("Hostname must be 1–63 chars (letters, digits, hyphens).")
                    self.in_id_err.show()
                    return
                if "\n" in pw or "\r" in pw or "\x00" in pw:
                    self.in_id_err.set_text("Password cannot contain line breaks.")
                    self.in_id_err.show()
                    return
                if pw and len(pw) < 8:
                    self.in_id_err.set_text("Password must be at least 8 characters (or leave blank).")
                    self.in_id_err.show()
                    return
                if pw != pw2:
                    self.in_id_err.set_text("Password confirmation does not match.")
                    self.in_id_err.show()
                    return
                self.in_id_err.hide()
            if self.inst_step == 3 and not self.inst_selected_disk:
                return
            if self.inst_step == 3:
                self._inst_populate_review()
            if self.inst_step == 4 or (self.inst_step == 5 and self.inst_done and self.inst_err):
                self._inst_start()
                return
            self.inst_step += 1
            self._inst_update_nav()

        def _inst_start(self) -> None:
            self.inst_step = 5
            self.inst_done = False
            self.inst_err = ""
            self.inst_start_ts = time.monotonic()
            self.inst_p_title.set_text("Installing PortixOS Server...")
            self.inst_banner.hide()
            self.inst_bar.set_fraction(0.0)
            self.inst_bar.get_style_context().remove_class("bar-ok")
            self.inst_bar.get_style_context().remove_class("bar-bad")
            self.inst_log_buf.set_text("Starting installer...\n")
            self._inst_update_nav()
            payload = {
                "disk": self.inst_selected_disk,
                "scheme": self.inst_scheme,
                "hostname": self.in_host.get_text().strip(),
                "password": self.in_pw.get_text(),
                "timezone": self.in_tz.get_active_id() or "UTC",
                "keymap": self.in_km.get_active_id() or "us",
                "profile": self.inst_profile,
                "lid": self.inst_lid,
                "gw_mode": self.inst_gw_mode,
            }

            def ok(_r: Any) -> None:
                self._inst_start_poll()

            def err(msg: str) -> None:
                if "already running" in msg.lower():
                    self._inst_start_poll()
                    return
                self.inst_err = msg
                self.inst_done = True
                self.inst_p_title.set_text("Installation Failed")
                self.inst_banner.set_text(msg)
                add_cls(self.inst_banner, "banner-err")
                self.inst_banner.show()
                add_cls(self.inst_bar, "bar-bad")
                self._inst_update_nav()

            self._bg(lambda: self.client.post("/api/installer/start", payload, timeout=15.0), ok, err)

        def _inst_check_resume(self) -> None:
            def ok(st: Any) -> None:
                if st and (st.get("running") or (st.get("pct", 0) > 0 and not st.get("done"))):
                    self.inst_step = 5
                    self.inst_start_ts = time.monotonic()
                    self._inst_apply_status(st)
                    self._inst_start_poll()

            self._bg(lambda: self.client.get("/api/installer/status"), ok)

        def _inst_start_poll(self) -> None:
            if self.inst_polling:
                return
            self.inst_polling = True
            GLib.timeout_add(650, self._inst_poll_tick)

        def _inst_poll_tick(self) -> bool:
            if self.closing or self.inst_done:
                self.inst_polling = False
                return False

            def ok(st: Any) -> None:
                if st:
                    self._inst_apply_status(st)

            self._bg(lambda: self.client.get("/api/installer/status"), ok)
            return True

        def _inst_apply_status(self, st: Dict[str, Any]) -> None:
            pct = max(0, min(100, int(st.get("pct") or 0)))
            self.inst_bar.set_fraction(pct / 100.0)
            self.inst_pct_lbl.set_text(f"{pct}%")
            self.inst_stage.set_text(str(st.get("stage") or ""))
            el = int(max(0, time.monotonic() - self.inst_start_ts))
            self.inst_elapsed.set_text(f"{el // 60}:{el % 60:02d} elapsed")
            logs = st.get("logs") or []
            if logs:
                self.inst_log_buf.set_text("\n".join(str(x) for x in logs))
                end_it = self.inst_log_buf.get_end_iter()
                self.inst_log_view.scroll_to_iter(end_it, 0.0, False, 0.0, 1.0)
            err = str(st.get("error") or "")
            if err:
                self.inst_err = err
                self.inst_banner.get_style_context().remove_class("banner-ok")
                add_cls(self.inst_banner, "banner-err")
                self.inst_banner.set_text(err)
                self.inst_banner.show()
                add_cls(self.inst_bar, "bar-bad")
            if st.get("done"):
                self.inst_done = True
                self.inst_polling = False
                if err:
                    self.inst_p_title.set_text("Installation Failed")
                else:
                    self.inst_p_title.set_text("Installation Complete!")
                    add_cls(self.inst_bar, "bar-ok")
                    self.inst_banner.get_style_context().remove_class("banner-err")
                    add_cls(self.inst_banner, "banner-ok")
                    self.inst_banner.set_text("Installed cleanly! Click Reboot Now and remove installation media.")
                    self.inst_banner.show()
            self._inst_update_nav()

        def _inst_reboot(self, *_a: Any) -> None:
            if not self._confirm(
                "Reboot Into Installed PortixOS?",
                f"The live installer will restart now. Remove the ISO/USB so the system boots from {self.inst_selected_disk}.",
                "Reboot Now",
            ):
                return
            self.inst_reboot_btn.set_sensitive(False)

            def ok(_r: Any) -> None:
                self.inst_banner.get_style_context().remove_class("banner-err")
                add_cls(self.inst_banner, "banner-ok")
                self.inst_banner.set_text("Rebooting now — remove installation media when the screen goes dark.")
                self.inst_banner.show()

            def err(msg: str) -> None:
                self.inst_reboot_btn.set_sensitive(True)
                self.inst_banner.get_style_context().remove_class("banner-ok")
                add_cls(self.inst_banner, "banner-err")
                self.inst_banner.set_text(f"Reboot failed: {msg}")
                self.inst_banner.show()

            self._bg(lambda: self.client.post("/api/installer/reboot"), ok, err)

        def _inst_open_status(self, *_a: Any) -> None:
            if self.inst_step == 5 and not self.inst_done:
                if not self._confirm("Leave Installer While Running?", "Installation continues in the background.", "Open Status"):
                    return
            self.stack.set_visible_child_name("status")
            self._refresh_status()
            GLib.timeout_add(3000, self._tick_status)

        # ------------------------------------------------------------------
        # 2. NATIVE SERVER STATUS HOME (Tier 1 — zero password needed)
        # ------------------------------------------------------------------
        def _build_status_page(self) -> None:
            outer = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)

            top = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
            top.set_border_width(12)
            add_cls(top, "topbar")
            top.pack_start(make_logo(28), False, False, 0)
            top.pack_start(make_label("PortixOS", "heading"), False, False, 0)
            top.pack_start(make_label("Native Server Console", "label-dim", "mono"), False, False, 4)

            spacer = Gtk.Label()
            top.pack_start(spacer, True, True, 0)

            self.st_osk_btn = Gtk.Button(label="OSK")
            self.st_osk_btn.connect("clicked", self._toggle_osk)
            top.pack_start(self.st_osk_btn, False, False, 0)

            b_reb = Gtk.Button(label="Reboot")
            b_reb.connect("clicked", lambda _w: self._prompt_power("reboot"))
            top.pack_start(b_reb, False, False, 0)

            b_off = Gtk.Button(label="Power Off")
            b_off.connect("clicked", lambda _w: self._prompt_power("poweroff"))
            top.pack_start(b_off, False, False, 0)

            self.st_admin_btn = Gtk.Button(label="Unlock Admin")
            add_cls(self.st_admin_btn, "btn-primary")
            self.st_admin_btn.connect("clicked", self._on_unlock_click)
            top.pack_start(self.st_admin_btn, False, False, 0)
            outer.pack_start(top, False, False, 0)

            scroll = Gtk.ScrolledWindow()
            scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
            content = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
            content.set_border_width(20)
            content.set_halign(Gtk.Align.FILL)
            scroll.add(content)
            outer.pack_start(scroll, True, True, 0)

            self.st_banner = make_label("", "banner-ok", wrap=True)
            self.st_banner.set_no_show_all(True)
            self.st_banner.hide()
            content.pack_start(self.st_banner, False, False, 0)

            # Hero
            hero = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=14)
            add_cls(hero, "card")
            hero.pack_start(make_logo(40 if self.compact else 46), False, False, 0)
            hv = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            hrow = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            self.st_hostname = make_label("PortixOS Server", "title")
            self.st_ver = make_label("v1.0.0-alpha.7 · Kestrel", "pill")
            self.st_health = make_label("Checking...", "pill", "pill-warn")
            self.st_mode = make_label("Host Only", "pill")
            hrow.pack_start(self.st_hostname, False, False, 0)
            hrow.pack_start(self.st_ver, False, False, 0)
            hrow.pack_start(self.st_health, False, False, 0)
            hrow.pack_start(self.st_mode, False, False, 0)
            hv.pack_start(hrow, False, False, 0)
            self.st_sub = make_label("Connecting to local portixosd daemon...", "label-muted", "mono", wrap=True)
            hv.pack_start(self.st_sub, False, False, 0)
            hero.pack_start(hv, True, True, 0)
            b_wiz = Gtk.Button(label="Setup Wizard")
            b_wiz.connect("clicked", lambda _w: self._open_setup_wizard())
            hero.pack_end(b_wiz, False, False, 0)
            content.pack_start(hero, False, False, 0)

            # Quick Chips
            chips = Gtk.Grid(column_spacing=12, row_spacing=10)
            chips.set_column_homogeneous(True)
            self.st_chips: Dict[str, Gtk.Label] = {}
            for i, (key, lbl) in enumerate([("ip", "SERVER IP"), ("wifi", "WI-FI"), ("pwr", "POWER & LID"), ("wan", "WAN WATCHDOG")]):
                c = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=3)
                add_cls(c, "card-tight")
                c.pack_start(make_label(lbl, "label-dim", "mono"), False, False, 0)
                val = make_label("—", "heading", "mono")
                self.st_chips[key] = val
                c.pack_start(val, False, False, 0)
                if self.compact:
                    chips.attach(c, i % 2, i // 2, 1, 1)
                else:
                    chips.attach(c, i, 0, 1, 1)
            content.pack_start(chips, False, False, 0)

            # Resource bars
            bars = Gtk.Grid(column_spacing=12, row_spacing=10)
            bars.set_column_homogeneous(True)
            self.st_bars: Dict[str, Tuple[Gtk.Label, Gtk.Label, Gtk.ProgressBar]] = {}
            for i, (key, lbl) in enumerate([("cpu", "CPU"), ("mem", "MEMORY"), ("disk", "STORAGE"), ("svc", "SERVICES")]):
                c = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
                add_cls(c, "card")
                c.pack_start(make_label(lbl, "label-muted"), False, False, 0)
                v = make_label("—", "metric-val")
                s = make_label("—", "label-dim", "mono")
                pb = Gtk.ProgressBar()
                c.pack_start(v, False, False, 0)
                c.pack_start(s, False, False, 0)
                c.pack_start(pb, False, False, 2)
                self.st_bars[key] = (v, s, pb)
                if self.compact:
                    bars.attach(c, i % 2, i // 2, 1, 1)
                else:
                    bars.attach(c, i, 0, 1, 1)
            content.pack_start(bars, False, False, 0)

            # Bottom row: Tunnels + Phone QR Access
            split = Gtk.Box(orientation=Gtk.Orientation.VERTICAL if self.compact else Gtk.Orientation.HORIZONTAL, spacing=12)
            tcard = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
            add_cls(tcard, "card")
            tcard.pack_start(make_label("CLOUDFLARE TUNNELS & CORE SERVICES", "label-dim", "mono"), False, False, 0)
            self.st_tunnels_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
            tcard.pack_start(self.st_tunnels_box, False, False, 0)
            self.st_svc_flow = Gtk.FlowBox()
            self.st_svc_flow.set_selection_mode(Gtk.SelectionMode.NONE)
            self.st_svc_flow.set_column_spacing(6)
            self.st_svc_flow.set_row_spacing(6)
            tcard.pack_start(self.st_svc_flow, False, False, 4)
            split.pack_start(tcard, True, True, 0)

            qcard = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=14)
            add_cls(qcard, "card")
            self.st_qr = QRWidget(132)
            qcard.pack_start(self.st_qr, False, False, 0)
            qv = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
            qv.pack_start(make_label("MANAGE FROM PHONE / PC", "label-dim", "mono"), False, False, 0)
            self.st_url_lbl = make_label("http://portix.local:8443", "heading", "mono", wrap=True)
            qv.pack_start(self.st_url_lbl, False, False, 0)
            qv.pack_start(
                make_label(
                    "Scan to open the full web panel (Firewall, Clients, Guest AP, VLANs, DNS, Docker & Sites). "
                    "Zero web browser runs on this physical console.",
                    "label-muted",
                    wrap=True,
                ),
                False,
                False,
                0,
            )
            qcard.pack_start(qv, True, True, 0)
            split.pack_start(qcard, True, True, 0)
            content.pack_start(split, False, False, 0)

            foot = make_label(
                "PortixOS Server · Native GTK3 Console · by Muhammed Hashir M (hashir.one)",
                "label-dim",
                "mono",
                xalign=0.5,
            )
            foot.set_margin_top(6)
            content.pack_end(foot, False, False, 0)

            self.stack.add_named(outer, "status")

        def _show_status_banner(self, text: str, ok: bool) -> None:
            ctx = self.st_banner.get_style_context()
            ctx.remove_class("banner-ok")
            ctx.remove_class("banner-err")
            ctx.add_class("banner-ok" if ok else "banner-err")
            self.st_banner.set_text(text)
            self.st_banner.show()

        def _tick_status(self) -> bool:
            if self.closing or self.stack.get_visible_child_name() == "installer":
                return False
            self._refresh_status()
            return True

        def _refresh_status(self) -> None:
            if self.poll_inflight:
                return
            self.poll_inflight = True

            def ok(st: Any) -> None:
                self.poll_inflight = False
                if st:
                    self._apply_status(st)

            def err(msg: str) -> None:
                self.poll_inflight = False
                self.st_sub.set_text(f"Waiting for portixosd: {msg}")

            self._bg(lambda: self.client.get("/api/status/public", timeout=5.0), ok, err)

        def _apply_status(self, st: Dict[str, Any]) -> None:
            self.last_status = st
            self.st_hostname.set_text(str(st.get("hostname") or "PortixOS Server"))
            self.st_ver.set_text(f"v{st.get('version') or '1.0.0-alpha.7'} · {st.get('codename') or 'Kestrel'}")
            health = st.get("health") or {}
            h_ok = health.get("healthy", 0)
            h_tot = health.get("total", 0)
            all_ok = h_tot > 0 and h_ok == h_tot
            self.st_health.set_text(str(health.get("label") or f"{h_ok}/{h_tot}"))
            hctx = self.st_health.get_style_context()
            hctx.remove_class("pill-ok")
            hctx.remove_class("pill-warn")
            hctx.add_class("pill-ok" if all_ok else "pill-warn")
            mode_map = {"host": "Host Only", "single-nic-gw": "Single-NIC GW", "dual-nic-gw": "Dual-NIC GW"}
            self.st_mode.set_text(mode_map.get(str(st.get("mode", "host")), str(st.get("mode", "host"))))
            self.st_sub.set_text(
                f"{st.get('base_os', 'Debian 12')} · Up {st.get('uptime', '—')} · {st.get('primary_iface', 'net')} {st.get('primary_ip') or 'offline'}"
            )
            self.st_chips["ip"].set_text(str(st.get("primary_ip") or "Offline"))
            self.st_chips["wifi"].set_text("Connected" if st.get("wifi_connected") else "Disconnected")
            bat = int(st.get("battery_pct", -1))
            pwr = ("AC" if st.get("ac_online") else "BAT") + (f" {bat}%" if bat >= 0 else "")
            self.st_chips["pwr"].set_text(f"{pwr} · {str(st.get('lid_policy', 'server')).upper()}")
            wd = st.get("watchdog") or {}
            wds = str(wd.get("status", "checking"))
            if wds == "online":
                self.st_chips["wan"].set_text(f"OK · {float(wd.get('internet_ms', 0)):.1f} ms")
            elif wds == "isp_down":
                self.st_chips["wan"].set_text("ISP Down")
            elif wds == "modem_down":
                self.st_chips["wan"].set_text("Modem Down")
            else:
                self.st_chips["wan"].set_text("Checking...")

            cpu = float(st.get("cpu_pct", 0.0))
            mem_u = float(st.get("mem_used_mb", 0.0))
            mem_t = max(1.0, float(st.get("mem_total_mb", 1.0)))
            dsk_u = float(st.get("disk_used_gb", 0.0))
            dsk_t = float(st.get("disk_total_gb", 0.0))
            for key, val, sub, frac, cls in [
                ("cpu", f"{cpu:.0f}%", f"{st.get('cpu_cores', 0)} cores · {st.get('temp_c', 0)}°C" if st.get("temp_c", 0) > 0 else f"{st.get('cpu_cores', 0)} cores", cpu / 100.0, "bar-bad" if cpu > 85 else ""),
                ("mem", f"{mem_u / 1024:.1f}G", f"of {mem_t / 1024:.1f}G · ZRAM {float(st.get('zram_mb', 0)) / 1024:.1f}G", mem_u / mem_t, "bar-warn" if mem_u / mem_t > 0.88 else "bar-ok"),
                ("disk", f"{dsk_u:.1f}G" if dsk_t > 0 else "—", f"of {dsk_t:.1f}G" if dsk_t > 0 else "—", (dsk_u / dsk_t) if dsk_t > 0 else 0.0, "bar-bad" if (dsk_t > 0 and dsk_u / dsk_t > 0.88) else ""),
                ("svc", f"{h_ok}/{h_tot}", "All running" if all_ok else "Check services", (h_ok / h_tot) if h_tot > 0 else 0.0, "bar-ok" if all_ok else "bar-warn"),
            ]:
                vl, sl, pb = self.st_bars[key]
                vl.set_text(val)
                sl.set_text(sub)
                pb.set_fraction(max(0.0, min(1.0, frac)))
                pctx = pb.get_style_context()
                for c in ("bar-ok", "bar-warn", "bar-bad"):
                    pctx.remove_class(c)
                if cls:
                    pctx.add_class(cls)

            for ch in self.st_tunnels_box.get_children():
                self.st_tunnels_box.remove(ch)
            tuns = st.get("tunnels") or []
            if not tuns:
                self.st_tunnels_box.pack_start(make_label("No tunnels configured yet.", "label-dim", "mono"), False, False, 0)
            for t in tuns:
                row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
                add_cls(row, "card-sub")
                row.pack_start(make_label(str(t.get("name", "Tunnel")), "heading"), False, False, 0)
                badge = make_label(str(t.get("status", "stopped")).upper(), "pill", "pill-ok" if t.get("ready") else "pill-warn")
                row.pack_start(badge, False, False, 0)
                row.pack_end(make_label(str(t.get("domain") or "domain unset"), "label-dim", "mono", xalign=1.0), False, False, 0)
                self.st_tunnels_box.pack_start(row, False, False, 0)
            self.st_tunnels_box.show_all()

            for ch in self.st_svc_flow.get_children():
                self.st_svc_flow.remove(ch)
            for svc in st.get("services") or []:
                lbl = make_label(str(svc.get("name", "")), "pill", "pill-ok" if svc.get("active") else "pill-bad")
                self.st_svc_flow.add(lbl)
            self.st_svc_flow.show_all()

            url = primary_access_url(st)
            self.st_url_lbl.set_text(url)
            self.st_qr.set_value(url)
            self.st_admin_btn.set_label("Open Quick Admin" if self.unlocked else "Unlock Admin")

        # ------------------------------------------------------------------
        # 3. FIRST-RUN SETUP WIZARD & UNLOCK DIALOG
        # ------------------------------------------------------------------
        def _on_unlock_click(self, *_a: Any) -> None:
            if self.unlocked:
                self.stack.set_visible_child_name("admin")
                self._admin_refresh_all()
                return
            if self.last_status and self.last_status.get("needs_setup"):
                self._open_setup_wizard()
                return
            dlg = Gtk.Dialog(title="Unlock Network & Admin", transient_for=self, flags=0)
            dlg.set_default_size(380, 180)
            box = dlg.get_content_area()
            box.set_border_width(16)
            box.set_spacing(10)
            box.pack_start(make_label("Enter admin password to manage Network Mode, Wi-Fi, and Power.", "label-muted", wrap=True), False, False, 0)
            u_ent = self._track_entry(Gtk.Entry(text="admin"))
            u_ent.set_placeholder_text("Username")
            p_ent = self._track_entry(Gtk.Entry())
            p_ent.set_visibility(False)
            p_ent.set_placeholder_text("Password")
            p_ent.set_activates_default(True)
            box.pack_start(u_ent, False, False, 0)
            box.pack_start(p_ent, False, False, 0)
            err_lbl = make_label("", "banner-err", wrap=True)
            err_lbl.set_no_show_all(True)
            err_lbl.hide()
            box.pack_start(err_lbl, False, False, 0)
            dlg.add_button("Cancel", Gtk.ResponseType.CANCEL)
            ok_btn = dlg.add_button("Unlock", Gtk.ResponseType.OK)
            add_cls(ok_btn, "btn-primary")
            dlg.set_default_response(Gtk.ResponseType.OK)
            box.show_all()
            while True:
                if dlg.run() != Gtk.ResponseType.OK:
                    break
                try:
                    self.client.post("/api/auth/login", {"username": u_ent.get_text().strip() or "admin", "password": p_ent.get_text()})
                    self.unlocked = True
                    dlg.destroy()
                    self.stack.set_visible_child_name("admin")
                    self._admin_refresh_all()
                    return
                except Exception as exc:
                    err_lbl.set_text(str(exc))
                    err_lbl.show()
            dlg.destroy()

        def _open_setup_wizard(self) -> None:
            dlg = Gtk.Dialog(title="PortixOS Setup Wizard", transient_for=self, flags=0)
            dlg.set_default_size(460, 320)
            box = dlg.get_content_area()
            box.set_border_width(18)
            box.set_spacing(10)
            st_lbl = make_label("Step 1 of 2 — Set Admin Password", "heading")
            box.pack_start(st_lbl, False, False, 0)
            pw_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
            u_ent = self._track_entry(Gtk.Entry(text="admin"))
            p_ent = self._track_entry(Gtk.Entry())
            p_ent.set_visibility(False)
            p_ent.set_placeholder_text("New admin password (min 8 chars)")
            pw_box.pack_start(make_label("Admin Username", "label-muted"), False, False, 0)
            pw_box.pack_start(u_ent, False, False, 0)
            pw_box.pack_start(make_label("Admin Password", "label-muted"), False, False, 0)
            pw_box.pack_start(p_ent, False, False, 0)
            err_lbl = make_label("", "banner-err", wrap=True)
            err_lbl.set_no_show_all(True)
            err_lbl.hide()
            pw_box.pack_start(err_lbl, False, False, 0)
            box.pack_start(pw_box, False, False, 0)

            qr_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
            qr_box.set_halign(Gtk.Align.CENTER)
            qr_w = QRWidget(160)
            qr_w.set_value(primary_access_url(self.last_status))
            qr_url = make_label(primary_access_url(self.last_status), "mono", xalign=0.5)
            qr_box.pack_start(qr_w, False, False, 0)
            qr_box.pack_start(qr_url, False, False, 0)
            qr_box.pack_start(make_label("Scan on your phone or PC to open the full web panel.", "label-muted", xalign=0.5), False, False, 0)
            qr_box.set_no_show_all(True)
            qr_box.hide()
            box.pack_start(qr_box, False, False, 0)

            close_btn = dlg.add_button("Close", Gtk.ResponseType.CLOSE)
            save_btn = dlg.add_button("Save Password", Gtk.ResponseType.OK)
            add_cls(save_btn, "btn-primary")
            box.show_all()

            need_setup = bool(self.last_status and self.last_status.get("needs_setup"))
            if not need_setup:
                st_lbl.set_text("Phone / PC Access Link")
                pw_box.hide()
                qr_box.show()
                save_btn.hide()
                dlg.run()
                dlg.destroy()
                return

            while True:
                resp = dlg.run()
                if resp != Gtk.ResponseType.OK:
                    break
                pw = p_ent.get_text()
                if len(pw) < 8:
                    err_lbl.set_text("Password must be at least 8 characters.")
                    err_lbl.show()
                    continue
                try:
                    self.client.post("/api/auth/setup", {"username": u_ent.get_text().strip() or "admin", "password": pw})
                    self.unlocked = True
                    st_lbl.set_text("Step 2 of 2 — Open From Phone / PC")
                    pw_box.hide()
                    save_btn.hide()
                    close_btn.set_label("Done")
                    qr_w.set_value(primary_access_url(self.last_status))
                    qr_box.show()
                    self._refresh_status()
                except Exception as exc:
                    err_lbl.set_text(str(exc))
                    err_lbl.show()
            dlg.destroy()

        # ------------------------------------------------------------------
        # 4. NATIVE QUICK ADMIN (Mode Switcher, Wi-Fi + OSK, Power & Lid)
        # ------------------------------------------------------------------
        def _build_admin_page(self) -> None:
            outer = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)

            top = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            top.set_border_width(12)
            add_cls(top, "topbar")
            b_back = Gtk.Button(label="← Status")
            b_back.connect("clicked", lambda _w: self.stack.set_visible_child_name("status"))
            top.pack_start(b_back, False, False, 0)
            top.pack_start(make_label("Quick Admin Console", "heading"), False, False, 6)
            top.pack_start(Gtk.Label(), True, True, 0)
            b_osk = Gtk.Button(label="OSK")
            b_osk.connect("clicked", self._toggle_osk)
            top.pack_start(b_osk, False, False, 0)
            b_lock = Gtk.Button(label="Lock Console")
            b_lock.connect("clicked", self._lock_console)
            top.pack_start(b_lock, False, False, 0)
            outer.pack_start(top, False, False, 0)

            nb = Gtk.Notebook()
            nb.set_border_width(16)
            outer.pack_start(nb, True, True, 0)

            # Tab 1: Gateway Mode
            t_mode = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
            t_mode.set_border_width(14)
            self.adm_mode_msg = make_label("", "banner-ok", wrap=True)
            self.adm_mode_msg.set_no_show_all(True)
            self.adm_mode_msg.hide()
            t_mode.pack_start(self.adm_mode_msg, False, False, 0)

            self.adm_mode_combo = Gtk.ComboBoxText()
            for m, lbl in [("host", "Host Only (Safe Server Default)"), ("single-nic-gw", "Single-NIC Gateway"), ("dual-nic-gw", "Dual-NIC Inline Router")]:
                self.adm_mode_combo.append(m, lbl)
            self.adm_wan_combo = Gtk.ComboBoxText()
            self.adm_lan_combo = Gtk.ComboBoxText()
            for lbl, w in [("Gateway Mode", self.adm_mode_combo), ("WAN Port", self.adm_wan_combo), ("LAN Port", self.adm_lan_combo)]:
                t_mode.pack_start(make_label(lbl, "label-muted"), False, False, 0)
                t_mode.pack_start(w, False, False, 0)
            row_mb = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            b_apply_m = Gtk.Button(label="Apply Mode")
            add_cls(b_apply_m, "btn-primary")
            b_apply_m.connect("clicked", self._admin_apply_mode)
            b_reset_m = Gtk.Button(label="Safe Reset -> Host")
            add_cls(b_reset_m, "btn-danger")
            b_reset_m.connect("clicked", self._admin_safe_reset)
            row_mb.pack_start(b_apply_m, False, False, 0)
            row_mb.pack_start(b_reset_m, False, False, 0)
            t_mode.pack_start(row_mb, False, False, 6)
            nb.append_page(t_mode, make_label("Gateway Mode"))

            # Tab 2: Wi-Fi
            t_wifi = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
            t_wifi.set_border_width(14)
            self.adm_wifi_info = make_label("Adapter: —", "label-muted", "mono")
            self.adm_wifi_msg = make_label("", "banner-ok", wrap=True)
            self.adm_wifi_msg.set_no_show_all(True)
            self.adm_wifi_msg.hide()
            t_wifi.pack_start(self.adm_wifi_info, False, False, 0)
            t_wifi.pack_start(self.adm_wifi_msg, False, False, 0)
            wrow = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            self.adm_ssid = self._track_entry(Gtk.Entry())
            self.adm_ssid.set_placeholder_text("Wi-Fi SSID")
            self.adm_psk = self._track_entry(Gtk.Entry())
            self.adm_psk.set_visibility(False)
            self.adm_psk.set_placeholder_text("Password (blank=Open)")
            b_wconn = Gtk.Button(label="Connect")
            add_cls(b_wconn, "btn-primary")
            b_wconn.connect("clicked", self._admin_wifi_connect)
            b_wscan = Gtk.Button(label="Scan")
            b_wscan.connect("clicked", lambda _w: self._admin_load_wifi(rescan=True))
            wrow.pack_start(self.adm_ssid, True, True, 0)
            wrow.pack_start(self.adm_psk, True, True, 0)
            wrow.pack_start(b_wconn, False, False, 0)
            wrow.pack_start(b_wscan, False, False, 0)
            t_wifi.pack_start(wrow, False, False, 0)
            sw_n = Gtk.ScrolledWindow()
            sw_n.set_min_content_height(220)
            self.adm_nearby_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            sw_n.add(self.adm_nearby_box)
            t_wifi.pack_start(sw_n, True, True, 0)
            nb.append_page(t_wifi, make_label("Wi-Fi"))

            # Tab 3: Power & Lid
            t_pwr = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
            t_pwr.set_border_width(14)
            self.adm_pwr_msg = make_label("", "banner-ok", wrap=True)
            self.adm_pwr_msg.set_no_show_all(True)
            self.adm_pwr_msg.hide()
            t_pwr.pack_start(self.adm_pwr_msg, False, False, 0)
            t_pwr.pack_start(make_label("Laptop Lid-Close Policy", "heading"), False, False, 0)
            hb_l = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            for pol, lbl in [("server", "Server (LCD Off)"), ("ignore", "Ignore"), ("suspend", "Suspend")]:
                b = Gtk.Button(label=lbl)
                b.connect("clicked", lambda _w, p=pol: self._admin_set_power("lid", p))
                hb_l.pack_start(b, False, False, 0)
            t_pwr.pack_start(hb_l, False, False, 0)
            t_pwr.pack_start(make_label("CPU Power Profile", "heading"), False, False, 0)
            hb_p = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            for pm, lbl in [("eco", "Eco"), ("balanced", "Balanced"), ("turbo", "Turbo")]:
                b = Gtk.Button(label=lbl)
                b.connect("clicked", lambda _w, p=pm: self._admin_set_power("power", p))
                hb_p.pack_start(b, False, False, 0)
            t_pwr.pack_start(hb_p, False, False, 0)
            t_pwr.pack_start(make_label("System Power", "heading"), False, False, 0)
            hb_sys = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=8)
            br = Gtk.Button(label="Reboot Server")
            br.connect("clicked", lambda _w: self._prompt_power("reboot"))
            bp = Gtk.Button(label="Power Off Server")
            add_cls(bp, "btn-danger")
            bp.connect("clicked", lambda _w: self._prompt_power("poweroff"))
            hb_sys.pack_start(br, False, False, 0)
            hb_sys.pack_start(bp, False, False, 0)
            t_pwr.pack_start(hb_sys, False, False, 0)
            nb.append_page(t_pwr, make_label("Power & Lid"))

            self.stack.add_named(outer, "admin")

        def _lock_console(self, *_a: Any) -> None:
            def done(_r: Any = None) -> None:
                self.client.clear_cookies()
                self.unlocked = False
                self.stack.set_visible_child_name("status")
                self._refresh_status()

            self._bg(lambda: self.client.post("/api/auth/logout"), done, lambda _m: done())

        def _admin_refresh_all(self) -> None:
            def ok_nics(nics: Any) -> None:
                self.adm_wan_combo.remove_all()
                self.adm_lan_combo.remove_all()
                for n in nics or []:
                    nm = str(n.get("name", ""))
                    self.adm_wan_combo.append(nm, f"{nm} ({n.get('ip') or 'no IP'})")
                    self.adm_lan_combo.append(nm, f"{nm} ({n.get('ip') or 'no IP'})")
                if nics:
                    self.adm_wan_combo.set_active(0)
                    self.adm_lan_combo.set_active(min(1, len(nics) - 1))

            self._bg(lambda: self.client.get("/api/netctl/nics"), ok_nics)
            self._bg(lambda: self.client.get("/api/config"), lambda c: self.adm_mode_combo.set_active_id(str((c or {}).get("mode", "host"))))
            self._admin_load_wifi(rescan=False)

        def _show_banner(self, lbl: Gtk.Label, text: str, ok: bool) -> None:
            ctx = lbl.get_style_context()
            ctx.remove_class("banner-ok")
            ctx.remove_class("banner-err")
            ctx.add_class("banner-ok" if ok else "banner-err")
            lbl.set_text(text)
            lbl.show()

        def _admin_apply_mode(self, *_a: Any) -> None:
            mode = self.adm_mode_combo.get_active_id() or "host"
            wan = self.adm_wan_combo.get_active_id() or ""
            lan = wan if mode == "single-nic-gw" else (self.adm_lan_combo.get_active_id() or wan)
            self._bg(
                lambda: self.client.post("/api/netctl/mode", {"mode": mode, "wan_iface": wan, "lan_iface": lan, "auto_revert": False}),
                lambda _r: self._show_banner(self.adm_mode_msg, f"Switched to {mode}.", True),
                lambda m: self._show_banner(self.adm_mode_msg, m, False),
            )

        def _admin_safe_reset(self, *_a: Any) -> None:
            if not self._confirm("Safe Reset to Host Only?", "Stops DHCP/shaping and keeps SSH, Panel & Docker running.", "Execute Reset", danger=True):
                return
            self._bg(
                lambda: self.client.post("/api/netctl/safe-reset"),
                lambda _r: self._show_banner(self.adm_mode_msg, "Reverted to Host Only mode.", True),
                lambda m: self._show_banner(self.adm_mode_msg, m, False),
            )

        def _admin_load_wifi(self, rescan: bool) -> None:
            path = "/api/wifi?rescan=1" if rescan else "/api/wifi"

            def ok(ov: Any) -> None:
                if not ov:
                    return
                self.adm_wifi_info.set_text(f"Adapter: {ov.get('iface') or '—'} ({ov.get('driver') or 'unknown'}) · Active: {ov.get('connected') or 'Disconnected'}")
                for ch in self.adm_nearby_box.get_children():
                    self.adm_nearby_box.remove(ch)
                for n in ov.get("nearby") or []:
                    ssid = str(n.get("ssid", ""))
                    b = Gtk.Button(label=f"{ssid}   ({n.get('security', '')} · {n.get('signal_pct', 0)}%)")
                    b.connect("clicked", lambda _w, s=ssid: (self.adm_ssid.set_text(s), self.adm_psk.set_text("")))
                    self.adm_nearby_box.pack_start(b, False, False, 0)
                self.adm_nearby_box.show_all()

            self._bg(lambda: self.client.get(path), ok, lambda m: self._show_banner(self.adm_wifi_msg, m, False))

        def _admin_wifi_connect(self, *_a: Any) -> None:
            ssid = self.adm_ssid.get_text().strip()
            psk = self.adm_psk.get_text()
            if not ssid:
                self._show_banner(self.adm_wifi_msg, "Enter or pick a Wi-Fi SSID.", False)
                return
            self._show_banner(self.adm_wifi_msg, f"Connecting to {ssid}...", True)
            self._bg(
                lambda: self.client.post("/api/wifi/connect", {"ssid": ssid, "password": psk, "priority": 80, "hidden": False, "auto_connect": True}),
                lambda _r: (self.adm_psk.set_text(""), self._show_banner(self.adm_wifi_msg, f"Connected to {ssid}.", True), self._admin_load_wifi(False)),
                lambda m: self._show_banner(self.adm_wifi_msg, m, False),
            )

        def _admin_set_power(self, key: str, val: str) -> None:
            self._bg(
                lambda: self.client.post("/api/server/power", {"key": key, "value": val}),
                lambda _r: self._show_banner(self.adm_pwr_msg, f"Applied {key}={val}.", True),
                lambda m: self._show_banner(self.adm_pwr_msg, m, False),
            )

    app = PortixConsoleApp()

    if args.selftest:
        GLib.timeout_add(400, app.run_selftest)

    def handle_term(*_a: Any) -> bool:
        app.closing = True
        Gtk.main_quit()
        return False

    if hasattr(GLib, "unix_signal_add"):
        GLib.unix_signal_add(GLib.PRIORITY_DEFAULT, signal.SIGTERM, handle_term)
        GLib.unix_signal_add(GLib.PRIORITY_DEFAULT, signal.SIGINT, handle_term)

    Gtk.main()
    return 0


def _show_fatal_fallback(tb: str) -> None:
    crash_path = os.path.join(os.path.expanduser("~"), "portix-console.crash.log")
    try:
        with open(crash_path, "w", encoding="utf-8") as fh:
            fh.write(tb)
    except Exception:
        pass
    print(tb, file=sys.stderr, flush=True)
    try:
        import gi
        gi.require_version("Gtk", "3.0")
        from gi.repository import Gtk
        dlg = Gtk.MessageDialog(
            flags=0,
            message_type=Gtk.MessageType.ERROR,
            buttons=Gtk.ButtonsType.CLOSE,
            text="PortixOS Console encountered an unexpected error",
        )
        dlg.format_secondary_text(
            f"Details saved to {crash_path}.\nPress Ctrl+Alt+F2 for a recovery console.\n\n{tb[-600:]}"
        )
        dlg.run()
        dlg.destroy()
    except Exception:
        pass


def main() -> int:
    import traceback

    parser = argparse.ArgumentParser(description="PortixOS Server Native GTK3 Console")
    parser.add_argument("--api-url", default=os.environ.get("PORTIX_API_URL", "http://127.0.0.1:8443"))
    parser.add_argument("--mode", choices=["auto", "installer", "console"], default="auto")
    parser.add_argument("--windowed", action="store_true", help="Run windowed instead of fullscreen (for testing)")
    parser.add_argument("--selftest", action="store_true", help="Walk all UI views/layouts and exit cleanly")
    args = parser.parse_args()
    if args.mode == "auto":
        args.mode = ""
    try:
        return run_gui(args)
    except Exception:
        _show_fatal_fallback(traceback.format_exc())
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
