#!/usr/bin/env python3
"""Generate crisp layered Plymouth sprites matching portix-mobile-os bootanim.go.

Ports the exact hexagon `>_` mark, #2E7CFF -> #22D3EE gradient, counter-rotating
dashed orbital rings, inward cyan data streaks, vector PORTIX wordmark, emerald ready
state, and rose/cyan shutdown & reboot loops to compact PNG sprites (< 1.8 MB total).
"""

from __future__ import annotations

import math
import os
import sys
from pathlib import Path
from typing import Callable, List, Sequence, Tuple

from PIL import Image, ImageDraw, ImageFont

# Exact palette from portix-mobile-os/samsung/on5xelte-sm-g570f/portixos-ui/bootanim.go
BG_RGB = (5, 7, 13)          # #05070D
BLUE = (46, 124, 255)        # #2E7CFF
CYAN = (34, 211, 238)        # #22D3EE
EMERALD = (52, 211, 153)     # #34D399
ROSE = (244, 63, 94)         # #F43F5E (ColRose)
WORD = (244, 247, 255)       # #F4F7FF
TAG = (127, 141, 176)        # #7F8DB0
MUTED = (141, 154, 189)      # #8D9ABD
DIM_CHIP = (74, 85, 122)     # #4A557A
VER = (61, 72, 106)          # #3D486A
TRACK = (23, 32, 58)         # #17203A
DOT_OFF = (29, 39, 70)       # #1D2746
WHITE = (255, 255, 255)

ROOT = Path(__file__).resolve().parent
OUT_DIR = ROOT / "portix-server"

BOOT_FRAMES = 36
EXIT_FRAMES = 24
EMBLEM_SZ = 240
SUPERSAMPLE = 2


def lerp(a: Tuple[int, int, int], b: Tuple[int, int, int], t: float) -> Tuple[int, int, int]:
    t = max(0.0, min(1.0, t))
    return (
        int(a[0] + (b[0] - a[0]) * t),
        int(a[1] + (b[1] - a[1]) * t),
        int(a[2] + (b[2] - a[2]) * t),
    )


def find_font(size: int, bold: bool = False) -> ImageFont.FreeTypeFont | ImageFont.ImageFont:
    candidates = [
        "C:/Windows/Fonts/segoeuib.ttf" if bold else "C:/Windows/Fonts/segoeui.ttf",
        "C:/Windows/Fonts/DejaVuSans-Bold.ttf" if bold else "C:/Windows/Fonts/DejaVuSans.ttf",
        "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf" if bold else "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
        "C:/Windows/Fonts/arialbd.ttf" if bold else "C:/Windows/Fonts/arial.ttf",
    ]
    for path in candidates:
        if os.path.exists(path):
            return ImageFont.truetype(path, size=size)
    return ImageFont.load_default()


def save_png(img: Image.Image, path: Path, quant_colors: int = 0) -> None:
    if quant_colors > 0 and img.mode == "RGBA":
        img = img.quantize(colors=quant_colors, method=Image.Quantize.FASTOCTREE, dither=Image.Dither.NONE)
    img.save(path, format="PNG", optimize=True, compress_level=9)


def radial_glow_layer(size: int, color: Tuple[int, int, int], radius: float, strength: float) -> Image.Image:
    cx = cy = size * 0.5
    img = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    px = img.load()
    r = max(1.0, radius)
    for y in range(size):
        dy = y - cy
        dy2 = dy * dy
        for x in range(size):
            dx = x - cx
            d2 = dx * dx + dy2
            if d2 >= r * r:
                continue
            t = 1.0 - math.sqrt(d2) / r
            a = int(min(255, t * t * strength * 255))
            if a > 0:
                px[x, y] = (color[0], color[1], color[2], a)
    return img


def draw_thick_polyline(
    draw: ImageDraw.ImageDraw,
    pts: Sequence[Tuple[float, float]],
    width: float,
    color_fn: Callable[[float], Tuple[int, int, int, int]],
    subdivs: int = 12,
) -> None:
    lens: List[float] = []
    total = 0.0
    for i in range(len(pts) - 1):
        l = math.hypot(pts[i + 1][0] - pts[i][0], pts[i + 1][1] - pts[i][1])
        lens.append(l)
        total += l
    if total <= 0:
        return
    r = width * 0.5
    acc = 0.0
    for i, l in enumerate(lens):
        x0, y0 = pts[i]
        x1, y1 = pts[i + 1]
        steps = max(1, subdivs)
        for s in range(steps):
            u0 = s / steps
            u1 = (s + 1) / steps
            ax = x0 + (x1 - x0) * u0
            ay = y0 + (y1 - y0) * u0
            bx = x0 + (x1 - x0) * u1
            by = y0 + (y1 - y0) * u1
            tm = (acc + l * (u0 + u1) * 0.5) / total
            col = color_fn(tm)
            draw.line((ax, ay, bx, by), fill=col, width=max(1, int(round(width))))
            draw.ellipse((ax - r, ay - r, ax + r, ay + r), fill=col)
            draw.ellipse((bx - r, by - r, bx + r, by + r), fill=col)
        acc += l


def draw_dashed_arc(
    draw: ImageDraw.ImageDraw,
    cx: float,
    cy: float,
    radius: float,
    width: float,
    start_ang: float,
    dash_rad: float,
    gap_rad: float,
    color: Tuple[int, int, int, int],
) -> None:
    step = dash_rad + gap_rad
    ang = start_ang
    end = start_ang + math.tau - 1e-4
    while ang < end:
        a1 = min(ang + dash_rad, end)
        pts = []
        segs = max(6, int((a1 - ang) / 0.08))
        for k in range(segs + 1):
            a = ang + (a1 - ang) * k / segs
            pts.append((cx + math.cos(a) * radius, cy + math.sin(a) * radius))
        draw_thick_polyline(draw, pts, width, lambda _t: color, subdivs=2)
        ang += step


def draw_solid_arc(
    draw: ImageDraw.ImageDraw,
    cx: float,
    cy: float,
    radius: float,
    width: float,
    a0: float,
    a1: float,
    color: Tuple[int, int, int, int],
) -> None:
    if a1 <= a0:
        return
    segs = max(12, int((a1 - a0) / 0.05))
    pts = [(cx + math.cos(a0 + (a1 - a0) * k / segs) * radius, cy + math.sin(a0 + (a1 - a0) * k / segs) * radius) for k in range(segs + 1)]
    draw_thick_polyline(draw, pts, width, lambda _t: color, subdivs=1)


def hex_points(cx: float, cy: float, s: float) -> List[Tuple[float, float]]:
    return [
        (cx + 0 * s, cy - 58 * s),
        (cx + 50 * s, cy - 29 * s),
        (cx + 50 * s, cy + 29 * s),
        (cx + 0 * s, cy + 58 * s),
        (cx - 50 * s, cy + 29 * s),
        (cx - 50 * s, cy - 29 * s),
        (cx + 0 * s, cy - 58 * s),
    ]


def build_emblem_boot(frame_idx: int, total_frames: int, ready: bool = False) -> Image.Image:
    sz = EMBLEM_SZ * SUPERSAMPLE
    cx = cy = sz * 0.5
    s = 1.02 * SUPERSAMPLE  # Fits 110*s pulse ring & dots inside 240x240 cleanly
    phase = (frame_idx / total_frames) * math.tau

    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    halo_col = EMERALD if ready else CYAN
    halo_strength = 0.28 if ready else (0.14 + 0.11 * (0.5 + 0.5 * math.sin(phase)))
    img.alpha_composite(radial_glow_layer(sz, halo_col, 108 * s, halo_strength))

    draw = ImageDraw.Draw(img, "RGBA")

    if not ready:
        # 12 inward-streaming cyan data-packet streaks (seamless loop)
        for n in range(12):
            deg = n * 30 + (n % 2) * 11
            ang = math.radians(deg)
            ca, sa = math.cos(ang), math.sin(ang)
            lt = ((frame_idx / total_frames) + ((n * 7) % 12) / 12.0) % 1.0
            dist = (114 - 46 * lt) * s
            tail = dist + 14 * s
            pa = int(math.sin(lt * math.pi) * 0.62 * 255)
            if pa > 6:
                draw.line(
                    (cx + ca * tail, cy + sa * tail, cx + ca * dist, cy + sa * dist),
                    fill=(CYAN[0], CYAN[1], CYAN[2], pa),
                    width=max(2, int(round(1.4 * SUPERSAMPLE))),
                )

        # Expanding subtle pulse ring
        pt = (frame_idx / total_frames)
        pr = (56 + pt * 52) * s
        pa = int((1.0 - pt) * 0.42 * 255)
        if pa > 8:
            draw_solid_arc(draw, cx, cy, pr, 1.5 * SUPERSAMPLE, 0.0, math.tau, (CYAN[0], CYAN[1], CYAN[2], pa))
    else:
        draw_solid_arc(draw, cx, cy, 98 * s, 2.2 * SUPERSAMPLE, 0.0, math.tau, (EMERALD[0], EMERALD[1], EMERALD[2], 115))

    # Two counter-rotating dashed orbital rings (exact r=88 blue CW, r=74 cyan CCW proportions)
    outer_col = EMERALD if ready else BLUE
    inner_col = CYAN
    # Multiply by exact integers for seamless looping (1 CW, 2 CCW)
    draw_dashed_arc(draw, cx, cy, 88 * s, 2.5 * SUPERSAMPLE, phase, 0.72, 0.46, (*outer_col, 178))
    draw_dashed_arc(draw, cx, cy, 74 * s, 2.5 * SUPERSAMPLE, -phase + 0.4, 0.48, 0.36, (*inner_col, 172))

    # Exact hexagon stroke (#2E7CFF -> #22D3EE, or emerald tint when ready)
    c0, c1 = (EMERALD, CYAN) if ready else (BLUE, CYAN)
    draw_thick_polyline(
        draw,
        hex_points(cx, cy, s),
        5.8 * SUPERSAMPLE,
        lambda t: (*lerp(c0, c1, t), 255),
        subdivs=10,
    )

    # Exact terminal prompt `>_` core (white -> emerald when ready)
    core_col = (*EMERALD, 255) if ready else (*WHITE, 255)
    chevron = [(cx - 20 * s, cy - 20 * s), (cx, cy), (cx - 20 * s, cy + 20 * s)]
    cursor = [(cx + 8 * s, cy + 20 * s), (cx + 26 * s, cy + 20 * s)]
    draw_thick_polyline(draw, chevron, 6.0 * SUPERSAMPLE, lambda _t: core_col, subdivs=8)
    draw_thick_polyline(draw, cursor, 6.0 * SUPERSAMPLE, lambda _t: core_col, subdivs=6)

    # Two orbiting dots on outer ring (r=88*s)
    ox1, oy1 = cx + math.cos(phase) * 88 * s, cy + math.sin(phase) * 88 * s
    ox2, oy2 = cx + math.cos(phase + math.pi) * 88 * s, cy + math.sin(phase + math.pi) * 88 * s
    r1 = 5.2 * SUPERSAMPLE
    r2 = 4.2 * SUPERSAMPLE
    draw.ellipse((ox1 - r1, oy1 - r1, ox1 + r1, oy1 + r1), fill=(*(EMERALD if ready else CYAN), 255))
    draw.ellipse((ox2 - r2, oy2 - r2, ox2 + r2, oy2 + r2), fill=(*BLUE, 255))

    return img.resize((EMBLEM_SZ, EMBLEM_SZ), resample=Image.Resampling.LANCZOS)


def build_emblem_exit(frame_idx: int, total_frames: int, accent: Tuple[int, int, int]) -> Image.Image:
    sz = EMBLEM_SZ * SUPERSAMPLE
    cx = cy = sz * 0.5
    s = 1.02 * SUPERSAMPLE
    phase = (frame_idx / total_frames) * math.tau

    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    breathe = 0.16 + 0.14 * (0.5 + 0.5 * math.sin(phase))
    img.alpha_composite(radial_glow_layer(sz, accent, 108 * s, breathe))
    draw = ImageDraw.Draw(img, "RGBA")

    draw_dashed_arc(draw, cx, cy, 88 * s, 3.0 * SUPERSAMPLE, phase, 0.72, 0.52, (*accent, 180))

    dim_acc = (accent[0] // 2, accent[1] // 2, accent[2] // 2)
    draw_thick_polyline(
        draw,
        hex_points(cx, cy, s),
        5.8 * SUPERSAMPLE,
        lambda t: (*lerp(dim_acc, accent, t), 235),
        subdivs=10,
    )
    core_col = (241, 245, 249, 255)
    chevron = [(cx - 20 * s, cy - 20 * s), (cx, cy), (cx - 20 * s, cy + 20 * s)]
    cursor = [(cx + 8 * s, cy + 20 * s), (cx + 26 * s, cy + 20 * s)]
    draw_thick_polyline(draw, chevron, 6.0 * SUPERSAMPLE, lambda _t: core_col, subdivs=8)
    draw_thick_polyline(draw, cursor, 6.0 * SUPERSAMPLE, lambda _t: core_col, subdivs=6)
    return img.resize((EMBLEM_SZ, EMBLEM_SZ), resample=Image.Resampling.LANCZOS)


def build_bg_glow() -> Image.Image:
    # Compact 480x270 image scaled cleanly by Plymouth across any resolution (zero banding!)
    w, h = 480, 270
    img = Image.new("RGB", (w, h), BG_RGB)
    px = img.load()
    cx = w * 0.5
    cy = h * 0.34
    inv_max_r = 1.0 / (w * 0.72)
    for y in range(h):
        dy = y - cy
        dy2 = dy * dy
        for x in range(w):
            dx = x - cx
            d = math.sqrt(dx * dx + dy2) * inv_max_r
            g = max(0.0, 1.0 - d)
            g = g * g * 0.22
            px[x, y] = (
                min(255, BG_RGB[0] + int(g * 46)),
                min(255, BG_RGB[1] + int(g * 124)),
                min(255, BG_RGB[2] + int(g * 255)),
            )
    return img


def build_wordmark_paths(x0: float, y0: float, scale: float) -> List[List[Tuple[float, float]]]:
    def arc_pts(cx: float, cy: float, r: float, a0: float, a1: float, steps: int) -> List[Tuple[float, float]]:
        return [
            (x0 + (cx + r * math.cos(a0 + (a1 - a0) * i / steps)) * scale,
             y0 + (cy + r * math.sin(a0 + (a1 - a0) * i / steps)) * scale)
            for i in range(steps + 1)
        ]

    def p(x: float, y: float) -> Tuple[float, float]:
        return (x0 + x * scale, y0 + y * scale)

    path_p = [p(0, 56), p(0, 0), p(24, 0)] + arc_pts(24, 16, 16, -math.pi / 2, math.pi / 2, 14) + [p(0, 32)]
    path_o = arc_pts(82, 20, 20, -math.pi / 2, 0, 8) + arc_pts(82, 36, 20, 0, math.pi, 16) + arc_pts(82, 20, 20, math.pi, 1.5 * math.pi, 8)
    path_r1 = [p(124, 56), p(124, 0), p(148, 0)] + arc_pts(148, 16, 16, -math.pi / 2, math.pi / 2, 14) + [p(124, 32)]
    path_r2 = [p(146, 32), p(164, 56)]
    path_t1 = [p(186, 0), p(226, 0)]
    path_t2 = [p(206, 0), p(206, 56)]
    path_i = [p(248, 0), p(248, 56)]
    path_x1 = [p(270, 0), p(310, 56)]
    path_x2 = [p(310, 0), p(270, 56)]
    return [path_p, path_o, path_r1, path_r2, path_t1, path_t2, path_i, path_x1, path_x2]


def build_wordmark() -> Image.Image:
    w, h = 420, 96
    img = Image.new("RGBA", (w * SUPERSAMPLE, h * SUPERSAMPLE), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img, "RGBA")
    wm_scale = 0.90 * SUPERSAMPLE
    wm_x = (w * SUPERSAMPLE - 310 * wm_scale) * 0.5
    wm_y = 8 * SUPERSAMPLE
    for pts in build_wordmark_paths(wm_x, wm_y, wm_scale):
        draw_thick_polyline(draw, pts, 4.4 * SUPERSAMPLE, lambda _t: (*WORD, 255), subdivs=6)

    tag = "S  E  R  V  E  R     O  S"
    font = find_font(12 * SUPERSAMPLE, bold=False)
    bb = draw.textbbox((0, 0), tag, font=font)
    tw = bb[2] - bb[0]
    draw.text(((w * SUPERSAMPLE - tw) * 0.5, 70 * SUPERSAMPLE), tag, fill=(*TAG, 255), font=font)
    return img.resize((w, h), resample=Image.Resampling.LANCZOS)


def build_footer() -> Image.Image:
    w, h = 460, 48
    img = Image.new("RGBA", (w * SUPERSAMPLE, h * SUPERSAMPLE), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img, "RGBA")
    l1 = "PORTIX OS 1.0  •  by Muhammed Hashir M"
    l2 = "hashir.one  •  github.com/hashir-one/portix-os"
    f1 = find_font(12 * SUPERSAMPLE, bold=False)
    f2 = find_font(11 * SUPERSAMPLE, bold=False)
    b1 = draw.textbbox((0, 0), l1, font=f1)
    b2 = draw.textbbox((0, 0), l2, font=f2)
    draw.text(((w * SUPERSAMPLE - (b1[2] - b1[0])) * 0.5, 4 * SUPERSAMPLE), l1, fill=(*VER, 255), font=f1)
    draw.text(((w * SUPERSAMPLE - (b2[2] - b2[0])) * 0.5, 24 * SUPERSAMPLE), l2, fill=(*TAG, 255), font=f2)
    return img.resize((w, h), resample=Image.Resampling.LANCZOS)


def build_bar_sprite(w: int, h: int, c0: Tuple[int, int, int], c1: Tuple[int, int, int] | None = None) -> Image.Image:
    img = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    px = img.load()
    for x in range(w):
        col = c0 if c1 is None else lerp(c0, c1, x / max(1, w - 1))
        for y in range(h):
            px[x, y] = (*col, 255)
    # Round corners softly via alpha mask
    mask = Image.new("L", (w * 2, h * 2), 0)
    md = ImageDraw.Draw(mask)
    md.rounded_rectangle((0, 0, w * 2 - 1, h * 2 - 1), radius=h, fill=255)
    img.putalpha(mask.resize((w, h), resample=Image.Resampling.LANCZOS))
    return img


def build_chip_dot(color: Tuple[int, int, int], glow: bool = False) -> Image.Image:
    sz = 26 * SUPERSAMPLE
    img = Image.new("RGBA", (sz, sz), (0, 0, 0, 0))
    if glow:
        img.alpha_composite(radial_glow_layer(sz, color, 12 * SUPERSAMPLE, 0.52))
    draw = ImageDraw.Draw(img, "RGBA")
    r = 4.6 * SUPERSAMPLE
    cx = cy = sz * 0.5
    draw.ellipse((cx - r, cy - r, cx + r, cy + r), fill=(*color, 255))
    return img.resize((26, 26), resample=Image.Resampling.LANCZOS)


def render_preview(out_path: Path, mode: str) -> None:
    w, h = 1280, 720
    canvas = build_bg_glow().resize((w, h), resample=Image.Resampling.BICUBIC).convert("RGBA")
    if mode == "boot_mid":
        em = Image.open(OUT_DIR / "emblem-boot-10.png")
        bar_img = Image.open(OUT_DIR / "bar-fill-grad.png")
        pct = 0.62
        status = "Starting Docker & Nginx..."
        chips = ["Network", "Firewall", "Docker", "Web", "Tunnel", "Console"]
        done_at = [0.16, 0.32, 0.50, 0.68, 0.84, 0.96]
        done_dot = Image.open(OUT_DIR / "chip-done.png")
        active_dot = Image.open(OUT_DIR / "chip-cyan.png")
        st_col = MUTED
    elif mode == "boot_ready":
        em = Image.open(OUT_DIR / "emblem-ready.png")
        bar_img = Image.open(OUT_DIR / "bar-fill-ready.png")
        pct = 1.0
        status = "System ready"
        chips = ["Network", "Firewall", "Docker", "Web", "Tunnel", "Console"]
        done_at = [0.16, 0.32, 0.50, 0.68, 0.84, 0.96]
        done_dot = Image.open(OUT_DIR / "chip-done.png")
        active_dot = Image.open(OUT_DIR / "chip-cyan.png")
        st_col = EMERALD
    else:
        em = Image.open(OUT_DIR / "emblem-shutdown-06.png")
        bar_img = Image.open(OUT_DIR / "bar-fill-rose.png")
        pct = 0.72
        status = "Shutting down PortixOS Server safely..."
        chips = ["Tunnels", "Console", "Docker", "DB", "Web", "Sync"]
        done_at = [0.18, 0.34, 0.50, 0.68, 0.84, 0.96]
        done_dot = Image.open(OUT_DIR / "chip-rose.png")
        active_dot = Image.open(OUT_DIR / "chip-rose.png")
        st_col = MUTED

    cx = w // 2
    em_y = int(h * 0.33)
    wm = Image.open(OUT_DIR / "wordmark.png")
    ft = Image.open(OUT_DIR / "footer.png")
    trk = Image.open(OUT_DIR / "bar-track.png")
    off_dot = Image.open(OUT_DIR / "chip-off.png")

    em = em.convert("RGBA")
    canvas.alpha_composite(em, (cx - em.width // 2, em_y - em.height // 2))
    canvas.alpha_composite(wm, (cx - wm.width // 2, em_y + 132))
    canvas.alpha_composite(ft, (cx - ft.width // 2, h - 58))

    bar_x = cx - trk.width // 2
    bar_y = int(h * 0.73)
    canvas.alpha_composite(trk, (bar_x, bar_y))
    fw = max(4, int(bar_img.width * pct))
    canvas.alpha_composite(bar_img.crop((0, 0, fw, bar_img.height)), (bar_x, bar_y))

    draw = ImageDraw.Draw(canvas)
    f_st = find_font(14, bold=False)
    f_pct = find_font(14, bold=True)
    f_chip = find_font(12, bold=False)
    draw.text((bar_x, bar_y + 16), status, fill=(*st_col, 255), font=f_st)
    ps = f"{int(pct * 100)}%"
    pb = draw.textbbox((0, 0), ps, font=f_pct)
    draw.text((bar_x + trk.width - (pb[2] - pb[0]), bar_y + 16), ps, fill=(*WHITE, 255), font=f_pct)

    step_w = trk.width // len(chips)
    chip_y = bar_y + 60
    active_marked = False
    for k, lbl in enumerate(chips):
        ccx = bar_x + step_w * k + step_w // 2
        if pct >= done_at[k]:
            dot = done_dot
            tc = MUTED
        elif not active_marked:
            active_marked = True
            dot = active_dot
            tc = (207, 224, 255)
        else:
            dot = off_dot
            tc = DIM_CHIP
        canvas.alpha_composite(dot, (ccx - dot.width // 2, chip_y - dot.height // 2))
        lb = draw.textbbox((0, 0), lbl, font=f_chip)
        draw.text((ccx - (lb[2] - lb[0]) // 2, chip_y + 16), lbl, fill=(*tc, 255), font=f_chip)

    canvas.convert("RGB").save(out_path, format="PNG")


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    # Remove obsolete assets cleanly
    for old in list(OUT_DIR.glob("throbber-*.png")) + list(OUT_DIR.glob("logo*.png")) + list(OUT_DIR.glob("bar-bg.png")) + list(OUT_DIR.glob("bar-fill.png")) + list(OUT_DIR.glob("emblem-*.png")):
        old.unlink()

    save_png(build_bg_glow(), OUT_DIR / "bg-glow.png")
    for i in range(BOOT_FRAMES):
        save_png(build_emblem_boot(i, BOOT_FRAMES, ready=False), OUT_DIR / f"emblem-boot-{i:02d}.png")
    save_png(build_emblem_boot(0, BOOT_FRAMES, ready=True), OUT_DIR / "emblem-ready.png")

    for i in range(EXIT_FRAMES):
        save_png(build_emblem_exit(i, EXIT_FRAMES, ROSE), OUT_DIR / f"emblem-shutdown-{i:02d}.png")
        save_png(build_emblem_exit(i, EXIT_FRAMES, CYAN), OUT_DIR / f"emblem-reboot-{i:02d}.png")

    save_png(build_wordmark(), OUT_DIR / "wordmark.png")
    save_png(build_footer(), OUT_DIR / "footer.png")
    save_png(build_bar_sprite(500, 5, TRACK), OUT_DIR / "bar-track.png")
    save_png(build_bar_sprite(500, 5, BLUE, CYAN), OUT_DIR / "bar-fill-grad.png")
    save_png(build_bar_sprite(500, 5, EMERALD), OUT_DIR / "bar-fill-ready.png")
    save_png(build_bar_sprite(500, 5, ROSE), OUT_DIR / "bar-fill-rose.png")
    save_png(build_bar_sprite(500, 5, CYAN), OUT_DIR / "bar-fill-cyan.png")

    save_png(build_chip_dot(DOT_OFF, glow=False), OUT_DIR / "chip-off.png")
    save_png(build_chip_dot(CYAN, glow=True), OUT_DIR / "chip-cyan.png")
    save_png(build_chip_dot(EMERALD, glow=True), OUT_DIR / "chip-done.png")
    save_png(build_chip_dot(ROSE, glow=True), OUT_DIR / "chip-rose.png")

    total_bytes = sum(p.stat().st_size for p in OUT_DIR.iterdir() if p.is_file())
    print(f"Generated Plymouth assets in {OUT_DIR}: {total_bytes / 1024:.1f} KiB ({total_bytes / (1024 * 1024):.2f} MiB)")

    if len(sys.argv) > 1:
        prev_dir = Path(sys.argv[1])
        prev_dir.mkdir(parents=True, exist_ok=True)
        render_preview(prev_dir / "plymouth_v5_boot_mid.png", "boot_mid")
        render_preview(prev_dir / "plymouth_v5_boot_ready.png", "boot_ready")
        render_preview(prev_dir / "plymouth_v5_shutdown.png", "shutdown")
        print(f"Rendered preview PNGs into {prev_dir}")


if __name__ == "__main__":
    main()
