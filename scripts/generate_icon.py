#!/usr/bin/env python3
"""Generate the SkyFiles app icon and platform icon assets.

SkyFiles brand mark: a premium rounded-square in a sky-blue to deep-teal
gradient, a minimal white cloud, and a stack of rounded "layers" beneath it
that doubles as a mountain / layered-files motif. No text, no third-party
logos.

Requires Pillow (`pip install pillow`). By default writes:

  build/appicon.png                        1024x1024 master icon
  build/linux/icons/<N>x<N>.png            Linux hicolor sizes
  build/ios/icon.png                       1024x1024 iOS source icon
  build/darwin/dmg-background.png          540x380 macOS DMG background
  build/android/.../mipmap-*/ic_launcher*.png   Android launcher icons

Usage:
  python3 scripts/generate_icon.py
  python3 scripts/generate_icon.py --output build/appicon.png --no-platform

After regenerating the master icon, refresh the macOS/Windows icon bundles:

  wails3 generate icons -input build/appicon.png \
      -macfilename build/darwin/icons.icns \
      -windowsfilename build/windows/icon.ico
"""

from __future__ import annotations

import argparse
import math
from pathlib import Path

from PIL import Image, ImageDraw, ImageFilter

ROOT = Path(__file__).resolve().parent.parent

# Design canvas is authored in a 1024x1024 coordinate space and rendered at
# SUPERSAMPLE x resolution, then downsampled with Lanczos for clean edges.
CANVAS = 1024
SUPERSAMPLE = 3
S = CANVAS * SUPERSAMPLE

# Brand palette
SKY_LIGHT = (96, 216, 255)
SKY_MID = (22, 170, 233)
TEAL_MID = (12, 148, 168)
TEAL_DEEP = (11, 120, 116)
INK = (4, 42, 62)


def sc(v: float) -> float:
    return v * SUPERSAMPLE


def sc_box(box: tuple[float, float, float, float]) -> tuple[float, float, float, float]:
    return tuple(sc(v) for v in box)  # type: ignore[return-value]


def sample_palette(t: float) -> tuple[int, int, int]:
    """Piecewise gradient along the diagonal."""
    stops = [
        (0.00, SKY_LIGHT),
        (0.38, SKY_MID),
        (0.70, TEAL_MID),
        (1.00, TEAL_DEEP),
    ]
    t = max(0.0, min(1.0, t))
    for i in range(len(stops) - 1):
        t0, c0 = stops[i]
        t1, c1 = stops[i + 1]
        if t <= t1:
            u = (t - t0) / (t1 - t0) if t1 > t0 else 0.0
            u = u * u * (3 - 2 * u)  # smoothstep
            return tuple(int(round(c0[k] + (c1[k] - c0[k]) * u)) for k in range(3))  # type: ignore[return-value]
    return stops[-1][1]


def gradient_background(mask: Image.Image) -> Image.Image:
    """Diagonal sky-to-teal gradient with a soft top-left glow."""
    size = 384  # low-res source, smoothly upscaled
    grad = Image.new("RGB", (size, size))
    px = grad.load()
    for y in range(size):
        for x in range(size):
            u = x / (size - 1)
            v = y / (size - 1)
            t = 0.62 * ((u + v) / 2.0) + 0.38 * v
            r, g, b = sample_palette(t)
            # Soft radial glow near the top-left corner.
            dx = (u - 0.22) * 1.55
            dy = (v - 0.12) * 1.55
            glow = max(0.0, 1.0 - math.hypot(dx, dy))
            glow = (glow**2) * 0.30
            # Gentle darkening toward bottom-right for depth.
            ddx = (u - 0.92) * 1.1
            ddy = (v - 0.96) * 1.1
            shade = max(0.0, 1.0 - math.hypot(ddx, ddy))
            shade = (shade**2) * 0.20
            r = int(max(0, min(255, r + (255 - r) * glow - r * shade)))
            g = int(max(0, min(255, g + (255 - g) * glow - g * shade)))
            b = int(max(0, min(255, b + (255 - b) * glow - b * shade)))
            px[x, y] = (r, g, b)
    grad = grad.resize((S, S), Image.Resampling.BICUBIC)
    out = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    out.paste(grad, (0, 0), mask)
    return out


def draw_cloud_mask() -> Image.Image:
    """Return an L mask with the minimal cloud silhouette."""
    mask = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(mask)
    white = 255
    # Base body
    d.rounded_rectangle(sc_box((236, 420, 784, 566)), radius=sc(73), fill=white)
    # Lobes (left, mid, main, right)
    circles = [
        (328, 448, 80),
        (438, 392, 104),
        (566, 378, 132),
        (688, 446, 86),
    ]
    for cx, cy, r in circles:
        d.ellipse(sc_box((cx - r, cy - r, cx + r, cy + r)), fill=white)
    # Fill the valley between the lobes and the base.
    d.rounded_rectangle(sc_box((300, 390, 700, 530)), radius=sc(70), fill=white)
    return mask


def shaded_shape(
    color_top: tuple[int, int, int],
    color_bottom: tuple[int, int, int],
    alpha: int = 255,
) -> Image.Image:
    """Create a full-canvas vertical gradient used with shape masks."""
    grad = Image.new("RGBA", (1, S))
    px = grad.load()
    for y in range(S):
        u = y / (S - 1)
        r = int(round(color_top[0] + (color_bottom[0] - color_top[0]) * u))
        g = int(round(color_top[1] + (color_bottom[1] - color_top[1]) * u))
        b = int(round(color_top[2] + (color_bottom[2] - color_top[2]) * u))
        px[0, y] = (r, g, b, alpha)
    return grad.resize((S, S))


def rounded_diamond_mask(
    cx: float, cy: float, half_w: float, half_h: float, radius: float
) -> Image.Image:
    """Rounded rhombus used for the layered files / mountain motif."""
    mask = Image.new("L", (S, S), 0)
    d = ImageDraw.Draw(mask)
    pts = [
        (sc(cx), sc(cy - half_h)),
        (sc(cx + half_w), sc(cy)),
        (sc(cx), sc(cy + half_h)),
        (sc(cx - half_w), sc(cy)),
    ]
    white = 255
    d.polygon(pts, fill=white)
    # Thicken closed outline with rounded joins to round the corners.
    d.line(pts + [pts[0]], fill=white, width=int(sc(radius * 2)), joint="curve")
    for x, y in pts:
        r = sc(radius)
        d.ellipse((x - r, y - r, x + r, y + r), fill=white)
    return mask


def add_mask_shadow(
    canvas: Image.Image,
    mask: Image.Image,
    offset_y: float,
    blur: float,
    alpha: int,
) -> None:
    """Composite a soft dark shadow from mask onto canvas (clipped to alpha)."""
    shadow_mask = mask.filter(ImageFilter.GaussianBlur(sc(blur)))
    shifted = Image.new("L", (S, S), 0)
    shifted.paste(shadow_mask, (0, int(sc(offset_y))))
    px = shifted.load()
    shadow = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    spx = shadow.load()
    for y in range(S):
        for x in range(S):
            a = px[x, y]
            if a:
                spx[x, y] = (INK[0], INK[1], INK[2], (a * alpha) // 255)
    canvas.alpha_composite(shadow)


def composite_mask(
    canvas: Image.Image, mask: Image.Image, fill: Image.Image
) -> None:
    layer = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    layer.paste(fill, (0, 0), mask)
    canvas.alpha_composite(layer)


def render_icon() -> Image.Image:
    canvas = Image.new("RGBA", (S, S), (0, 0, 0, 0))

    # Rounded square geometry with safety margin for a soft outer shadow.
    margin = 46
    box = sc_box((margin, margin, CANVAS - margin, CANVAS - margin))
    radius = sc(224)

    def squircle_mask() -> Image.Image:
        m = Image.new("L", (S, S), 0)
        ImageDraw.Draw(m).rounded_rectangle(box, radius=radius, fill=255)
        return m

    icon_mask = squircle_mask()

    # Soft outer shadow (kept subtle; OS shells often add their own).
    outer_shadow_mask = Image.new("L", (S, S), 0)
    ImageDraw.Draw(outer_shadow_mask).rounded_rectangle(
        (box[0], box[1] + sc(14), box[2], box[3] + sc(14)),
        radius=radius,
        fill=255,
    )
    outer_shadow_mask = outer_shadow_mask.filter(ImageFilter.GaussianBlur(sc(18)))
    shadow = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    spx = shadow.load()
    shpx = outer_shadow_mask.load()
    for y in range(S):
        for x in range(S):
            a = shpx[x, y]
            if a:
                spx[x, y] = (3, 34, 52, (a * 72) // 255)
    canvas.alpha_composite(shadow)

    # Gradient background clipped to the rounded square.
    bg = gradient_background(icon_mask)
    canvas.alpha_composite(bg)

    # Glassy top sheen: large soft ellipse highlight in upper-left.
    sheen = Image.new("L", (S, S), 0)
    ImageDraw.Draw(sheen).ellipse(
        sc_box((-40, -240, 760, 380)),
        fill=255,
    )
    sheen = sheen.filter(ImageFilter.GaussianBlur(sc(80)))
    sheen = Image.composite(sheen, Image.new("L", (S, S), 0), icon_mask)
    sheen_layer = Image.new("RGBA", (S, S), (255, 255, 255, 0))
    slpx = sheen_layer.load()
    sheen_px = sheen.load()
    for y in range(S):
        for x in range(S):
            a = sheen_px[x, y]
            if a:
                slpx[x, y] = (255, 255, 255, (a * 42) // 255)
    canvas.alpha_composite(sheen_layer)

    # Crisp inner rim highlight for a premium glass edge.
    rim = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    rd = ImageDraw.Draw(rim)
    inset = sc(7)
    rd.rounded_rectangle(
        (box[0] + inset, box[1] + inset, box[2] - inset, box[3] - inset),
        radius=radius - inset,
        outline=(255, 255, 255, 58),
        width=sc(5),
    )
    # Bottom inner shadow line.
    rd.rounded_rectangle(
        (box[0] + inset, box[1] + inset, box[2] - inset, box[3] - inset),
        radius=radius - inset,
        outline=(2, 54, 74, 24),
        width=sc(2),
    )
    canvas.alpha_composite(rim)

    # Layer stack (back -> front). Reads as layered files / mountain ridges.
    layers = [
        # (cx, cy, half_w, half_h, radius, fill_top, fill_bottom, alpha, shadow_alpha)
        (512, 666, 286, 122, 30, (255, 255, 255), (235, 250, 255), 74, 26),
        (512, 742, 286, 122, 30, (255, 255, 255), (235, 250, 255), 136, 32),
        (512, 818, 286, 122, 30, (255, 255, 255), (228, 248, 255), 255, 46),
    ]
    # Keep the layer motif inside the rounded square.
    for cx, cy, hw, hh, rad, ctop, cbot, a, sa in layers:
        mask = rounded_diamond_mask(cx, cy, hw, hh, rad)
        mask = Image.composite(mask, Image.new("L", (S, S), 0), icon_mask)
        add_mask_shadow(canvas, mask, offset_y=14, blur=16, alpha=sa)
        fill = shaded_shape(ctop, cbot, alpha=255)
        layer = Image.new("RGBA", (S, S), (0, 0, 0, 0))
        layer.paste(fill, (0, 0), mask)
        if a < 255:
            la = layer.getchannel("A").point(lambda v: (v * a) // 255)
            layer.putalpha(la)
        canvas.alpha_composite(layer)

    # Front layer inner accent: subtle sky-blue edge + small "folded file"
    # notch on the front sheet for the layered-files reading.
    front_mask = rounded_diamond_mask(512, 818, 286, 122, 30)
    front_mask = Image.composite(front_mask, Image.new("L", (S, S), 0), icon_mask)
    accent = Image.new("RGBA", (S, S), (0, 0, 0, 0))
    ad = ImageDraw.Draw(accent)
    pts = [
        (sc(512), sc(818 - 122 + 22)),
        (sc(512 + 286 - 26), sc(818 - 8)),
        (sc(512), sc(818 + 122 - 22)),
        (sc(512 - 286 + 26), sc(818 - 8)),
    ]
    ad.line(pts + [pts[0]], fill=(14, 165, 210, 70), width=sc(4), joint="curve")
    canvas.alpha_composite(accent)

    # Cloud: soft shadow first, then crisp white gradient body.
    cloud_mask = draw_cloud_mask()
    add_mask_shadow(canvas, cloud_mask, offset_y=20, blur=22, alpha=96)
    cloud_fill = shaded_shape((255, 255, 255), (227, 247, 255), alpha=255)
    composite_mask(canvas, cloud_mask, cloud_fill)

    # Small rounded "folded corner" cut-out is unnecessary; instead add a
    # subtle inner highlight along the cloud's upper-left for dimension.
    highlight = Image.new("RGBA", (S, S), (255, 255, 255, 0))
    hd = ImageDraw.Draw(highlight)
    hd.ellipse(sc_box((416, 300, 548, 372)), fill=(255, 255, 255, 110))
    highlight = highlight.filter(ImageFilter.GaussianBlur(sc(22)))
    highlight.putalpha(
        Image.composite(
            highlight.getchannel("A"), Image.new("L", (S, S), 0), cloud_mask
        )
    )
    canvas.alpha_composite(highlight)

    return canvas.resize((CANVAS, CANVAS), Image.Resampling.LANCZOS)


def save_all(master: Image.Image, output: Path, platform: bool) -> None:
    output.parent.mkdir(parents=True, exist_ok=True)
    master.save(output, "PNG", optimize=True)
    print(f"wrote {output.relative_to(ROOT)} ({master.width}x{master.height})")

    if not platform:
        return

    # Linux hicolor icon set
    linux_dir = ROOT / "build" / "linux" / "icons"
    linux_dir.mkdir(parents=True, exist_ok=True)
    for size in (16, 24, 32, 48, 64, 128, 256, 512):
        img = master.resize((size, size), Image.Resampling.LANCZOS)
        p = linux_dir / f"{size}x{size}.png"
        img.save(p, "PNG", optimize=True)
    # Also keep a 128px copy expected by some packaging metadata.
    master.resize((128, 128), Image.Resampling.LANCZOS).save(
        linux_dir / "skyfiles.png", "PNG", optimize=True
    )
    print(f"wrote {len((16, 24, 32, 48, 64, 128, 256, 512)) + 1} Linux icons")

    # iOS source icon (1024x1024)
    ios_icon = ROOT / "build" / "ios" / "icon.png"
    if ios_icon.parent.exists():
        master.convert("RGB").save(ios_icon, "PNG", optimize=True)
        print(f"wrote {ios_icon.relative_to(ROOT)}")

    # Android launcher icons (legacy + round)
    mipmaps = {
        "mdpi": 48,
        "hdpi": 72,
        "xhdpi": 96,
        "xxhdpi": 144,
        "xxxhdpi": 192,
    }
    res_dir = ROOT / "build" / "android" / "app" / "src" / "main" / "res"
    if res_dir.exists():
        for density, size in mipmaps.items():
            d = res_dir / f"mipmap-{density}"
            d.mkdir(parents=True, exist_ok=True)
            square = master.resize((size, size), Image.Resampling.LANCZOS)
            square.save(d / "ic_launcher.png", "PNG", optimize=True)
            # Round variant cropped to a circle.
            big = master.resize((size * 4, size * 4), Image.Resampling.LANCZOS)
            circle_mask = Image.new("L", big.size, 0)
            ImageDraw.Draw(circle_mask).ellipse(
                (0, 0, big.width - 1, big.height - 1), fill=255
            )
            # Crop the central squircle bounds so the circle shows the full mark.
            margin = int(big.width * (46 / CANVAS))
            crop = big.crop(
                (margin, margin, big.width - margin, big.height - margin)
            ).resize((size * 4, size * 4), Image.Resampling.LANCZOS)
            rounded = Image.new("RGBA", crop.size, (0, 0, 0, 0))
            rounded.paste(crop, (0, 0), circle_mask.resize(crop.size))
            rounded.resize((size, size), Image.Resampling.LANCZOS).save(
                d / "ic_launcher_round.png", "PNG", optimize=True
            )
        print("wrote Android launcher icons")


def write_dmg_background(platform: bool) -> None:
    """Write a subtle branded DMG background (no logos or text)."""
    if not platform:
        return
    w, h = 540, 380
    img = Image.new("RGB", (w, h))
    px = img.load()
    for y in range(h):
        for x in range(w):
            u = x / (w - 1)
            v = y / (h - 1)
            t = 0.55 * v + 0.45 * (u * 0.35 + v * 0.65)
            # Warm-white to pale sky tint with a soft teal corner wash.
            r = int(250 - 22 * t - 10 * u)
            g = int(252 - 8 * t - 2 * u)
            b = int(255 - 2 * t)
            dx = (u - 0.86) * 1.4
            dy = (v - 0.9) * 1.4
            teal = max(0.0, 1.0 - math.hypot(dx, dy)) ** 2
            r = int(max(0, min(255, r - 46 * teal)))
            g = int(max(0, min(255, g - 14 * teal)))
            b = int(max(0, min(255, b - 18 * teal)))
            px[x, y] = (r, g, b)
    # Soft layered-diamond watermark, very low contrast, bottom-right.
    overlay = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    d = ImageDraw.Draw(overlay)
    for i, a in enumerate((14, 18, 24)):
        cy = 292 + i * 26
        d.polygon([(436, cy - 44), (518, cy), (436, cy + 44), (354, cy)], fill=(14, 165, 210, a))
    overlay = overlay.filter(ImageFilter.GaussianBlur(1.2))
    img = Image.alpha_composite(img.convert("RGBA"), overlay)
    out = ROOT / "build" / "darwin" / "dmg-background.png"
    if out.parent.exists():
        img.convert("RGB").save(out, "PNG", optimize=True)
        print(f"wrote {out.relative_to(ROOT)}")


def main() -> None:
    parser = argparse.ArgumentParser(description="Generate the SkyFiles app icon")
    parser.add_argument(
        "--output",
        type=Path,
        default=ROOT / "build" / "appicon.png",
        help="Master 1024x1024 PNG output path",
    )
    parser.add_argument(
        "--no-platform",
        action="store_true",
        help="Only write the master icon (skip platform icon sets)",
    )
    args = parser.parse_args()

    master = render_icon()
    save_all(master, args.output, platform=not args.no_platform)
    write_dmg_background(platform=not args.no_platform)


if __name__ == "__main__":
    main()
