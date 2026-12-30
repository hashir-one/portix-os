#!/usr/bin/env python3
"""Generate lightweight 50 Hz animated Concept G (Boot) + Concept F (Shutdown) Plymouth assets.

PortixOS Server 1.0 "Kestrel" — Swiss Precision Graphite (#0C0D0F), zero neon slop,
real 6-stage hexagon-side progress locked 1:1 with systemd milestones, smoothly eased across
24 sub-frames (4 per side) with traveling cobalt sheen, pulsing active dot halo & soft exit glow.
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
COBALT_TIP = (191, 219, 254)
BAR_BG = (28, 32, 40)      # #1C2028
MUTED = (107, 114, 128)    # #6B7280
SOFT = (168, 174, 184)     # #A8AEB8
WAIT_TXT = (75, 80, 90)    # #4B505A
PILL_BG = (32, 34, 39)     # #202227

ROOT = Path(__file__).resolve().parent
OUT_DIR = ROOT / "portix-server"
SS = 2
HEX_SZ = 200
BOOT_BAR_W = 260
BOOT_BAR_H = 3
SHEEN_W = 48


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


def save_png(img: Image.Image, path: Path, quantize_colors: int = 0) -> None:
    if quantize_colors > 0 and img.mode == "RGBA":
        img = img.quantize(colors=quantize_colors, method=Image.Quantize.FASTOCTREE, dither=Image.Dither.NONE)
    img.save(path, format="PNG", optimize=True, compress_level=9)


def build_hex_progress(substep: int) -> Image.Image:
    """substep in 0..24 (4 sub-frames per side across 6 hexagon edges)."""
    sz = HEX_SZ * SS
    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    d = ImageDraw.Draw(img, "RGBA")
    cx = cy = sz * 0.5
    pts = hex_pts(cx, cy, 76 * SS)
    sw = int(5.4 * SS)

    # Ghost frame for all 6 sides
    for i in range(6):
        thick_seg(d, pts[i], pts[(i + 1) % 6], sw, (*DIM_HEX, 255))

    full_sides = min(6, max(0, substep // 4))
    frac = (substep % 4) / 4.0 if substep < 24 else 0.0

    # Completed sides locked crisp white
    for i in range(full_sides):
        thick_seg(d, pts[i], pts[(i + 1) % 6], int(5.8 * SS), (*WHITE, 255))

    # Active cobalt segment smoothly drawing toward the next vertex
    if substep < 24 and full_sides < 6:
        p0, p1 = pts[full_sides], pts[(full_sides + 1) % 6]
        if frac > 0.0:
            tip = (p0[0] + (p1[0] - p0[0]) * frac, p0[1] + (p1[1] - p0[1]) * frac)
            thick_seg(d, p0, tip, int(5.8 * SS), (*COBALT, 255))
            # Tiny luminous leading glint on the drawing head
            tr = 5.2 * SS
            d.ellipse((tip[0] - tr, tip[1] - tr, tip[0] + tr, tip[1] + tr), fill=(*COBALT, 120))
            tr2 = 2.9 * SS
            d.ellipse((tip[0] - tr2, tip[1] - tr2, tip[0] + tr2, tip[1] + tr2), fill=(*COBALT_TIP, 255))
        else:
            # Anchor vertex pulse dot at milestone boundary
            tr = 5.8 * SS
            d.ellipse((p0[0] - tr, p0[1] - tr, p0[0] + tr, p0[1] + tr), fill=(*COBALT, 145))
            tr2 = 3.1 * SS
            d.ellipse((p0[0] - tr2, p0[1] - tr2, p0[0] + tr2, p0[1] + tr2), fill=(*COBALT, 255))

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


def build_dot_halo() -> Image.Image:
    sz = 32 * SS
    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    px = img.load()
    c = sz * 0.5
    max_r = sz * 0.46
    for y in range(sz):
        for x in range(sz):
            dist = math.hypot(x + 0.5 - c, y + 0.5 - c)
            if dist <= max_r:
                t = dist / max_r
                # Soft cobalt ring + gentle core glow
                ring = math.exp(-((t - 0.62) / 0.16) ** 2) * 0.72
                core = math.exp(-(t / 0.42) ** 2) * 0.35
                a = int(min(1.0, ring + core) * 210)
                px[x, y] = (*COBALT, a)
    return img.resize((32, 32), resample=Image.Resampling.LANCZOS)


def build_mono_halo() -> Image.Image:
    sz = 200
    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    px = img.load()
    c = sz * 0.5
    max_r = sz * 0.48
    for y in range(sz):
        for x in range(sz):
            dist = math.hypot(x + 0.5 - c, y + 0.5 - c)
            if dist <= max_r:
                t = dist / max_r
                # Smooth cosine falloff so zero banding or hard ring edge
                val = ((1.0 - t * t) ** 2.2) * 0.24
                a = int(min(1.0, val) * 255)
                px[x, y] = (*WHITE, a)
    return img


def build_sheen(w: int, h: int) -> Image.Image:
    img = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    px = img.load()
    for x in range(w):
        t = (x + 0.5) / w
        env = math.sin(t * math.pi) ** 1.8
        a = int(env * 215)
        for y in range(h):
            px[x, y] = (232, 240, 255, a)
    return img


def build_header() -> Image.Image:
    w, h = 280, 62
    img = Image.new("RGBA", (w * SS, h * SS), (0, 0, 0, 0))
    d = ImageDraw.Draw(img, "RGBA")
    d.text((0, 4 * SS), "PortixOS  1.0  Kestrel", fill=(*WHITE, 255), font=find_font(20 * SS, mono=False, bold=True))
    d.text((1 * SS, 33 * SS), "DEBIAN 12 LTS  ·  HASHIR.ONE", fill=(*MUTED, 255), font=find_font(10 * SS, mono=True))
    d.line((0, 56 * SS, BOOT_BAR_W * SS, 56 * SS), fill=(*DIM_HEX, 255), width=1 * SS)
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
    d.rounded_rectangle((0, 0, w * SS - 1, h * SS - 1), radius=max(1, h * SS // 2), fill=(*col, 255))
    return img.resize((w, h), resample=Image.Resampling.LANCZOS)


def render_boot_frame(disp_side: float, w: int, h: int, tick: int = 24) -> Image.Image:
    canvas = Image.new("RGBA", (w, h), (*BG, 255))
    d = ImageDraw.Draw(canvas)
    fm = find_font(12 if w < 860 else 13, mono=True)
    cx = w // 2

    idx = max(0, min(24, int(disp_side * 4.0 + 0.01)))
    done_n = max(0, min(6, int(disp_side + 0.001)))
    hx = Image.open(OUT_DIR / f"hex-p-{idx:02d}.png").convert("RGBA")
    cur = Image.open(OUT_DIR / ("cursor-white.png" if idx >= 24 else "cursor-cobalt.png")).convert("RGBA")
    hdr = Image.open(OUT_DIR / "header.png").convert("RGBA")
    dot_halo = Image.open(OUT_DIR / "dot-halo.png").convert("RGBA")
    bar_bg = Image.open(OUT_DIR / "boot-bar-bg.png").convert("RGBA")
    bar_fill = Image.open(OUT_DIR / "boot-bar-fill.png").convert("RGBA")
    sheen = Image.open(OUT_DIR / "boot-bar-sheen.png").convert("RGBA")

    labels = [
        "Kernel & storage",
        "Early config & swap",
        "Network & Wi-Fi",
        "Firewall & shaping",
        "Docker, Nginx & DB",
        "Console & tunnels",
    ]

    if w < 860:
        hsz = 116
        hx_s = hx.resize((hsz, hsz), resample=Image.Resampling.LANCZOS)
        cur_s = cur.resize((19, 8), resample=Image.Resampling.LANCZOS)
        hcx, hcy = cx, 72
        canvas.alpha_composite(hx_s, (hcx - hsz // 2, hcy - hsz // 2))
        cur_a = 1.0 if idx >= 24 else (0.38 + 0.62 * (0.5 + 0.5 * math.cos(tick * 0.14)))
        cur_m = cur_s.copy()
        cur_m.putalpha(cur_m.getchannel("A").point(lambda v: int(v * cur_a)))
        canvas.alpha_composite(cur_m, (hcx + 1, hcy + 9))
        rx = cx - 122
        canvas.alpha_composite(hdr, (rx, 138))
        list_y = 214
        step_gap = 28
        bar_x = rx
        bar_y = 396
        foot_y = 414
    else:
        hcx, hcy = int(w * 0.36), int(h * 0.46)
        canvas.alpha_composite(hx, (hcx - hx.width // 2, hcy - hx.height // 2))
        cur_a = 1.0 if idx >= 24 else (0.38 + 0.62 * (0.5 + 0.5 * math.cos(tick * 0.14)))
        cur_m = cur.copy()
        cur_m.putalpha(cur_m.getchannel("A").point(lambda v: int(v * cur_a)))
        canvas.alpha_composite(cur_m, (hcx + 2, hcy + 15))
        rx = int(w * 0.51)
        canvas.alpha_composite(hdr, (rx, hcy - 148))
        list_y = hcy - 70
        step_gap = 32
        bar_x = rx
        bar_y = hcy + 139
        foot_y = h - 42

    for k, lbl in enumerate(labels):
        ry = list_y + k * step_gap
        if k < done_n:
            dot = Image.open(OUT_DIR / "dot-done.png")
            nc, tc = MUTED, SOFT
        elif k == done_n and done_n < 6:
            dot = Image.open(OUT_DIR / "dot-active.png")
            nc, tc = COBALT, WHITE
            ha = 0.25 + 0.55 * (0.5 + 0.5 * math.cos(tick * 0.16))
            hm = dot_halo.copy()
            hm.putalpha(hm.getchannel("A").point(lambda v: int(v * ha)))
            canvas.alpha_composite(hm, (rx - 9, ry - 8))
        else:
            dot = Image.open(OUT_DIR / "dot-wait.png")
            nc, tc = (62, 66, 76), WAIT_TXT
        canvas.alpha_composite(dot, (rx, ry + 1))
        d.text((rx + 24, ry), f"0{k+1}", fill=(*nc, 255), font=fm)
        d.text((rx + 56, ry), lbl, fill=(*tc, 255), font=fm)

    # Hairline progress bar + traveling cobalt sheen (strictly clipped inside filled span)
    canvas.alpha_composite(bar_bg, (bar_x, bar_y))
    fw = int(round(bar_bg.width * (disp_side / 6.0)))
    if fw >= 2:
        fw = min(bar_bg.width, fw)
        canvas.alpha_composite(bar_fill.crop((0, 0, fw, bar_bg.height)), (bar_x, bar_y))
        if fw > 12 and idx < 24:
            span = fw + SHEEN_W
            sx_rel = ((tick * 5) % span) - SHEEN_W
            src_x0 = max(0, -sx_rel)
            dst_x0 = max(0, sx_rel)
            src_x1 = min(SHEEN_W, fw - sx_rel)
            if src_x1 > src_x0:
                canvas.alpha_composite(sheen.crop((src_x0, 0, src_x1, bar_bg.height)), (bar_x + dst_x0, bar_y))

    pct = min(100, int(round((disp_side / 6.0) * 100)))
    foot = f"{pct}%   ·   ESC FOR VERBOSE LOG"
    ff = find_font(10, mono=True)
    fb = d.textbbox((0, 0), foot, font=ff)
    d.text((cx - (fb[2] - fb[0]) // 2, foot_y), foot, fill=(*MUTED, 255), font=ff)
    return canvas.convert("RGB")


def render_shutdown_frame(w: int = 640, h: int = 480) -> Image.Image:
    canvas = Image.new("RGBA", (w, h), (*BG, 255))
    d = ImageDraw.Draw(canvas)
    fm = find_font(12 if w < 860 else 13, mono=True)
    cx, cy = w // 2, int(h * 0.43)
    halo = Image.open(OUT_DIR / "mono-halo.png").convert("RGBA")
    mh = Image.open(OUT_DIR / "mono-hex.png").convert("RGBA")
    pb = Image.open(OUT_DIR / "mono-bar-bg.png").convert("RGBA")
    pf = Image.open(OUT_DIR / "mono-bar-fill.png").convert("RGBA")
    canvas.alpha_composite(halo, (cx - halo.width // 2, cy - halo.height // 2))
    canvas.alpha_composite(mh, (cx - mh.width // 2, cy - mh.height // 2))
    bx, by = cx - pb.width // 2, cy + 108
    canvas.alpha_composite(pb, (bx, by))
    fw = max(4, int(pb.width * 0.46))
    canvas.alpha_composite(pf.crop((0, 0, fw, pf.height)), (bx, by))
    lbl = "Stopping services & syncing disks..."
    lb = d.textbbox((0, 0), lbl, font=fm)
    d.text((cx - (lb[2] - lb[0]) // 2, by + 20), lbl, fill=(*MUTED, 255), font=fm)
    return canvas.convert("RGB")


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    for p in OUT_DIR.glob("*.png"):
        p.unlink()

    # 25 ultra-crisp hexagon edge progression frames (4 sub-frames per side × 6 sides)
    for p in range(25):
        save_png(build_hex_progress(p), OUT_DIR / f"hex-p-{p:02d}.png", quantize_colors=64)

    save_png(build_cursor(COBALT), OUT_DIR / "cursor-cobalt.png")
    save_png(build_cursor(WHITE), OUT_DIR / "cursor-white.png")
    save_png(build_dot("done"), OUT_DIR / "dot-done.png")
    save_png(build_dot("active"), OUT_DIR / "dot-active.png")
    save_png(build_dot("wait"), OUT_DIR / "dot-wait.png")
    save_png(build_dot_halo(), OUT_DIR / "dot-halo.png")
    save_png(build_header(), OUT_DIR / "header.png", quantize_colors=64)

    save_png(build_pill(BOOT_BAR_W, BOOT_BAR_H, BAR_BG), OUT_DIR / "boot-bar-bg.png")
    save_png(build_pill(BOOT_BAR_W, BOOT_BAR_H, COBALT), OUT_DIR / "boot-bar-fill.png")
    save_png(build_sheen(SHEEN_W, BOOT_BAR_H), OUT_DIR / "boot-bar-sheen.png")

    save_png(build_mono_shutdown_hex(), OUT_DIR / "mono-hex.png", quantize_colors=32)
    save_png(build_mono_halo(), OUT_DIR / "mono-halo.png")
    save_png(build_pill(224, 4, PILL_BG), OUT_DIR / "mono-bar-bg.png")
    save_png(build_pill(224, 4, WHITE), OUT_DIR / "mono-bar-fill.png")

    total_bytes = sum(p.stat().st_size for p in OUT_DIR.iterdir() if p.is_file())
    print(f"Generated 50 Hz Kestrel Plymouth assets: {total_bytes / 1024:.1f} KiB ({total_bytes / (1024 * 1024):.3f} MiB)")

    if len(sys.argv) > 1:
        pd = Path(sys.argv[1])
        pd.mkdir(parents=True, exist_ok=True)
        render_boot_frame(3.55, 640, 480, tick=18).save(pd / "kestrel_boot_640x480.png", format="PNG")
        render_boot_frame(4.45, 1366, 768, tick=26).save(pd / "kestrel_boot_1366x768.png", format="PNG")
        render_shutdown_frame(640, 480).save(pd / "kestrel_shutdown_640x480.png", format="PNG")

        # 2×3 contact sheet across real boot progression
        sheet_steps = [0.0, 1.5, 2.75, 3.55, 5.25, 6.0]
        tw, th = 480, 270
        sheet = Image.new("RGB", (tw * 3, th * 2), BG)
        for i, ds in enumerate(sheet_steps):
            fr = render_boot_frame(ds, 960, 540, tick=12 + i * 7).resize((tw, th), resample=Image.Resampling.LANCZOS)
            sheet.paste(fr, ((i % 3) * tw, (i // 3) * th))
        sheet.save(pd / "kestrel_boot_sheet.png", format="PNG")

        # Animated GIF preview (0 -> 6 sides with smooth sheen & dot halo)
        frames = [render_boot_frame(k / 4.0, 640, 480, tick=k * 3) for k in range(25)]
        frames.extend([frames[-1]] * 6)
        frames[0].save(
            pd / "kestrel_boot_anim.gif",
            save_all=True,
            append_images=frames[1:],
            duration=85,
            loop=0,
            optimize=True,
        )
        print(f"Rendered Kestrel v2 previews + GIF + contact sheet into {pd}")


if __name__ == "__main__":
    main()
