"""Rebuild web branding from the full-resolution public PNG masters."""

import argparse
from collections.abc import Sequence
from pathlib import Path

from PIL import Image, ImageOps

from scripts._image_lock import save_image_atomically

STATIC = Path(__file__).resolve().parent.parent / "static"


def build_branding(static_dir: Path = STATIC) -> None:
    """Keep small UI assets separate from the reusable full-size downloads."""
    with Image.open(static_dir / "logo.png") as source:
        logo = source.convert("RGBA")
    with Image.open(static_dir / "banner.png") as source:
        banner = source.convert("RGBA")

    save_image_atomically(
        logo.resize((80, 80), Image.Resampling.LANCZOS), static_dir / "img/logo.webp", "WEBP", quality=85, method=6
    )
    for name, size in (
        ("favicon-16x16.png", 16),
        ("favicon-32x32.png", 32),
        ("apple-touch-icon.png", 180),
        ("icon-192.png", 192),
    ):
        icon = logo.resize((size, size), Image.Resampling.LANCZOS)
        if size >= 180:
            # Home-screen icons need an opaque background across platforms.
            background = Image.new("RGBA", icon.size, "white")
            icon = Image.alpha_composite(background, icon).convert("RGB")
        save_image_atomically(icon, static_dir / "img/favicons" / name, "PNG", optimize=True)
    save_image_atomically(logo, static_dir / "favicon.ico", "ICO", sizes=[(16, 16), (32, 32), (48, 48)])

    # Fit the complete wide artwork into the established social-preview canvas.
    # A white matte makes the transparent margins independent of viewer themes.
    preview = Image.new("RGB", (1200, 630), "white")
    fitted = ImageOps.contain(banner, (1200, 630), Image.Resampling.LANCZOS)
    preview.paste(fitted, ((1200 - fitted.width) // 2, (630 - fitted.height) // 2), fitted)
    save_image_atomically(
        preview, static_dir / "img/og-image.jpg", "JPEG", quality=90, subsampling=0, optimize=True, progressive=True
    )

    # Pre-build a metadata-free JPEG avatar for the vCard so serving needs no image decoder.
    with Image.open(static_dir / "img/avatar.webp") as source:
        avatar = ImageOps.exif_transpose(source).convert("RGB")
    avatar.info.clear()
    save_image_atomically(avatar, static_dir / "img/avatar-vcard.jpg", "JPEG", quality=85, optimize=True)


def main(argv: Sequence[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False, suggest_on_error=True)
    parser.parse_args(argv)
    build_branding()


if __name__ == "__main__":
    main()
