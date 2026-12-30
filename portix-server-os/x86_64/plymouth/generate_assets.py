#!/usr/bin/env python3
"""Generate ultra-lightweight Concept G (Boot) + Concept F (Shutdown) Plymouth assets.

PortixOS Server 1.0 "Kestrel" — Swiss Precision Graphite (#0C0D0F), zero neon slop,
real 6-stage hexagon-side progress locked 1:1 with systemd milestones.
"""

from __future__ import annotations

import math
import os
import sys
from pathlib import Path
from typing import List, Tuple

from PIL import Image, ImageDraw, ImageFont

BG = (12, 13, 15)          # #0C0D0F (matches Xorg console — zero flash!)
WHITE = (244, 245, 247)    # #F4F5F7
DIM_HEX = (33, 37, 45)     # #21252D
COBALT = (59, 130, 246)    # #3B82F6
MUTED = (107, 114, 128)    # #6B7280
SOFT = (168, 174, 184)     # #A8AEB8
WAIT_TXT = (75, 80, 90)    # #4B505A
PILL_BG = (32, 34, 39)     # #202227

ROOT = Path(__file__).resolve().parent
OUT_DIR = ROOT / "portix-server"
SS = 2
HEX_SZ = 200


def find_font(size: int, mono: bool = False, bold: bool = False) -> ImageFont.FreeTypeFont | ImageFont.ImageFont:
    if mono:
        cands = [
            "C:/Windows/Fonts/consolab.ttf" if bold else "C:/Windows/Fonts/consola.ttf",
            "/usr/share/fonts/truetype/dejavu/DejaVuSansMono-Bold.ttf" if bold else "/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf",
        ]
    else:
        cands = [
            "C:/Windows/Fonts/segoeuib.ttf" if bold else "C:/Windows/Fonts/segoeui.ttf",
            "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf" if bold else "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
        ]
    for p in cands:
        if os.path.exists(p):
            return ImageFont.truetype(p, size=size)
    return ImageFont.load_default()


def hex_pts(cx: float, cy: float, r: float) -> List[Tuple[float, float]]:
    return [(cx + r * math.sin(math.radians(60 * i)), cy - r * math.cos(math.radians(60 * i))) for i in range(6)]


def thick_seg(draw: ImageDraw.ImageDraw, p0: Tuple[float, float], p1: Tuple[float, float], w: int, col: Tuple[int, int, int, int]) -> None:
    draw.line((p0, p1), fill=col, width=w)
    r = w / 2.0
    for x, y in (p0, p1):
        draw.ellipse((x - r, y - r, x + r, y + r), fill=col)


def save_png(img: Image.Image, path: Path) -> None:
    img.save(path, format="PNG", optimize=True, compress_level=9)


def build_hex_stage(done_sides: int, active_side: bool = False) -> Image.Image:
    sz = HEX_SZ * SS
    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    d = ImageDraw.Draw(img, "RGBA")
    cx = cy = sz * 0.5
    pts = hex_pts(cx, cy, 76 * SS)
    sw = int(5.4 * SS)

    # Ghost frame for all 6 sides
    for i in range(6):
        thick_seg(d, pts[i], pts[(i + 1) % 6], sw, (*DIM_HEX, 255))
    # Completed sides locked crisp white
    for i in range(min(6, done_sides)):
        thick_seg(d, pts[i], pts[(i + 1) % 6], int(5.8 * SS), (*WHITE, 255))
    # Active side in cobalt #3B82F6 (draws 72% across current side)
    if active_side and 0 <= done_sides < 6:
        p0, p1 = pts[done_sides], pts[(done_sides + 1) % 6]
        mid = (p0[0] + (p1[0] - p0[0]) * 0.72, p0[1] + (p1[1] - p0[1]) * 0.72)
        thick_seg(d, p0, mid, int(5.8 * SS), (*COBALT, 255))

    # Crisp inner `>` chevron
    thick_seg(d, (cx - 23 * SS, cy - 22 * SS), (cx + 2 * SS, cy), int(5.6 * SS), (*WHITE, 255))
    thick_seg(d, (cx + 2 * SS, cy), (cx - 23 * SS, cy + 22 * SS), int(5.6 * SS), (*WHITE, 255))
    return img.resize((HEX_SZ, HEX_SZ), resample=Image.Resampling.LANCZOS)


def build_cursor(col: Tuple[int, int, int]) -> Image.Image:
    w, h = 32 * SS, 14 * SS
    img = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    d = ImageDraw.Draw(img, "RGBA")
    thick_seg(d, (6 * SS, h // 2), (26 * SS, h // 2), int(5.6 * SS), (*col, 255))
    return img.resize((32, 14), resample=Image.Resampling.LANCZOS)


def build_dot(kind: str) -> Image.Image:
    sz = 14 * SS
    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    d = ImageDraw.Draw(img, "RGBA")
    m = 3 * SS
    if kind == "done":
        d.ellipse((m, m, sz - m, sz - m), fill=(*WHITE, 255))
    elif kind == "active":
        d.ellipse((m, m, sz - m, sz - m), fill=(*COBALT, 255))
    else:
        d.ellipse((m, m, sz - m, sz - m), outline=(62, 67, 78, 255), width=int(1.8 * SS))
    return img.resize((14, 14), resample=Image.Resampling.LANCZOS)


def build_header() -> Image.Image:
    w, h = 380, 62
    img = Image.new("RGBA", (w * SS, h * SS), (0, 0, 0, 0))
    d = ImageDraw.Draw(img, "RGBA")
    d.text((0, 4 * SS), "PortixOS  1.0  Kestrel", fill=(*WHITE, 255), font=find_font(20 * SS, mono=False, bold=True))
    d.text((1 * SS, 33 * SS), "DEBIAN 12 LTS  ·  HASHIR.ONE", fill=(*MUTED, 255), font=find_font(10 * SS, mono=True))
    d.line((0, 56 * SS, 350 * SS, 56 * SS), fill=(*DIM_HEX, 255), width=1 * SS)
    return img.resize((w, h), resample=Image.Resampling.LANCZOS)


def build_mono_shutdown_hex() -> Image.Image:
    sz = 160 * SS
    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    d = ImageDraw.Draw(img, "RGBA")
    cx = cy = sz * 0.5
    d.polygon(hex_pts(cx, cy, 58 * SS), fill=(242, 243, 245, 255))
    thick_seg(d, (cx - 20 * SS, cy - 19 * SS), (cx + 1 * SS, cy), int(9.2 * SS), (*BG, 255))
    thick_seg(d, (cx + 1 * SS, cy), (cx - 20 * SS, cy + 19 * SS), int(9.2 * SS), (*BG, 255))
    thick_seg(d, (cx + 9 * SS, cy + 19 * SS), (cx + 26 * SS, cy + 19 * SS), int(9.2 * SS), (*BG, 255))
    return img.resize((160, 160), resample=Image.Resampling.LANCZOS)


def build_pill(w: int, h: int, col: Tuple[int, int, int]) -> Image.Image:
    img = Image.new("RGBA", (w * SS, h * SS), (0, 0, 0, 0))
    d = ImageDraw.Draw(img, "RGBA")
    d.rounded_rectangle((0, 0, w * SS - 1, h * SS - 1), radius=h * SS // 2, fill=(*col, 255))
    return img.resize((w, h), resample=Image.Resampling.LANCZOS)


def render_preview(out_path: Path, stage_done: int, mode: str, w: int = 1366, h: int = 768) -> None:
    canvas = Image.new("RGBA", (w, h), (*BG, 255))
    d = ImageDraw.Draw(canvas)
    fm = find_font(12 if w < 860 else 13, mono=True)
    cx = w // 2
    if mode == "shutdown":
        mh = Image.open(OUT_DIR / "mono-hex.png")
        pb = Image.open(OUT_DIR / "mono-bar-bg.png")
        pf = Image.open(OUT_DIR / "mono-bar-fill.png")
        cy = int(h * 0.43)
        canvas.alpha_composite(mh, (cx - mh.width // 2, cy - mh.height // 2))
        bx, by = cx - pb.width // 2, cy + 108
        canvas.alpha_composite(pb, (bx, by))
        fw = max(4, int(pb.width * 0.45))
        canvas.alpha_composite(pf.crop((0, 0, fw, pf.height)), (bx, by))
        lbl = "Shutting down Kestrel safely..."
        lb = d.textbbox((0, 0), lbl, font=fm)
        d.text((cx - (lb[2] - lb[0]) // 2, by + 20), lbl, fill=(*MUTED, 255), font=fm)
    else:
        idx = min(6, stage_done)
        fname = "hex-stage-6.png" if idx == 6 else f"hex-active-{idx}.png"
        hx = Image.open(OUT_DIR / fname)
        cur = Image.open(OUT_DIR / ("cursor-white.png" if idx == 6 else "cursor-cobalt.png"))
        hdr = Image.open(OUT_DIR / "header.png")
        labels = [
            "Kernel & storage",
            "Early config & swap",
            "Network & Wi-Fi",
            "Firewall & shaping",
            "Docker, Nginx & DB",
            "Console & tunnels",
        ]

        if w < 860:
            # Stacked vertical layout mirrors portix-server.script (zero overlap at 640x480!)
            hsz = 116
            hx_s = hx.resize((hsz, hsz), resample=Image.Resampling.LANCZOS)
            cur_s = cur.resize((19, 8), resample=Image.Resampling.LANCZOS)
            hcx, hcy = cx, 80
            canvas.alpha_composite(hx_s, (hcx - hsz // 2, hcy - hsz // 2))
            canvas.alpha_composite(cur_s, (hcx + 1, hcy + 9))
            hw, hh = hdr.width, hdr.height
            canvas.alpha_composite(hdr, (cx - hw // 2, 150))
            rx = cx - 122
            ry = 228
            step_gap = 29
        else:
            hcx, hcy = int(w * 0.36), int(h * 0.47)
            canvas.alpha_composite(hx, (hcx - hx.width // 2, hcy - hx.height // 2))
            canvas.alpha_composite(cur, (hcx + 2, hcy + 15))
            rx, ry_top = int(w * 0.51), hcy - 102
            canvas.alpha_composite(hdr, (rx, ry_top - 52))
            ry = ry_top + 28
            step_gap = 32

        for k, lbl in enumerate(labels):
            if k < stage_done:
                dot = Image.open(OUT_DIR / "dot-done.png")
                nc, tc = MUTED, SOFT
            elif k == stage_done:
                dot = Image.open(OUT_DIR / "dot-active.png")
                nc, tc = COBALT, WHITE
            else:
                dot = Image.open(OUT_DIR / "dot-wait.png")
                nc, tc = (62, 66, 76), WAIT_TXT
            canvas.alpha_composite(dot, (rx, ry + 1))
            d.text((rx + 24, ry), f"0{k+1}", fill=(*nc, 255), font=fm)
            d.text((rx + 56, ry), lbl, fill=(*tc, 255), font=fm)
            ry += step_gap

        pct = int(round((stage_done / 6.0) * 100))
        foot = f"{pct}%   ·   ESC FOR VERBOSE LOG"
        ff = find_font(10, mono=True)
        fb = d.textbbox((0, 0), foot, font=ff)
        d.text((cx - (fb[2] - fb[0]) // 2, h - 34), foot, fill=(*MUTED, 255), font=ff)
    canvas.convert("RGB").save(out_path, format="PNG")


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    for p in OUT_DIR.glob("*.png"):
        p.unlink()

    # Only generate assets actually referenced by portix-server.script (drops unused hex-stage-0..5.png!)
    save_png(build_hex_stage(6, active_side=False), OUT_DIR / "hex-stage-6.png")
    for k in range(6):
        save_png(build_hex_stage(k, active_side=True), OUT_DIR / f"hex-active-{k}.png")

    save_png(build_cursor(COBALT), OUT_DIR / "cursor-cobalt.png")
    save_png(build_cursor(WHITE), OUT_DIR / "cursor-white.png")
    save_png(build_dot("done"), OUT_DIR / "dot-done.png")
    save_png(build_dot("active"), OUT_DIR / "dot-active.png")
    save_png(build_dot("wait"), OUT_DIR / "dot-wait.png")
    save_png(build_header(), OUT_DIR / "header.png")

    save_png(build_mono_shutdown_hex(), OUT_DIR / "mono-hex.png")
    save_png(build_pill(224, 4, PILL_BG), OUT_DIR / "mono-bar-bg.png")
    save_png(build_pill(224, 4, WHITE), OUT_DIR / "mono-bar-fill.png")

    total_bytes = sum(p.stat().st_size for p in OUT_DIR.iterdir() if p.is_file())
    print(f"Generated Concept G+F Kestrel Plymouth assets: {total_bytes / 1024:.1f} KiB ({total_bytes / (1024 * 1024):.3f} MiB)")

    if len(sys.argv) > 1:
        pd = Path(sys.argv[1])
        pd.mkdir(parents=True, exist_ok=True)
        render_preview(pd / "kestrel_boot_640x480.png", 3, "boot", 640, 480)
        render_preview(pd / "kestrel_boot_1366x768.png", 4, "boot", 1366, 768)
        render_preview(pd / "kestrel_shutdown_640x480.png", 3, "shutdown", 640, 480)
        print(f"Rendered Kestrel previews into {pd}")


if __name__ == "__main__":
    main()
