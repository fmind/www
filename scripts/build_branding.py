#!/usr/bin/env -S uv run --quiet --script
# /// script
# requires-python = ">=3.14"
# dependencies = ["pillow>=12.0.0"]
# ///
"""Rebuild web branding from the full-resolution public PNG masters."""

import argparse
import os
import tempfile
from collections.abc import Sequence
from io import BytesIO
from pathlib import Path
from typing import Any

from PIL import Image, ImageOps

GENERATED_FILE_MODE = 0o644
STATIC = Path(__file__).resolve().parent.parent / "static"


def _write_atomically(target: Path, data: bytes) -> None:
    tmp_path: Path | None = None
    try:
        with tempfile.NamedTemporaryFile(
            mode="wb", dir=target.parent, prefix=f".{target.name}.", suffix=".tmp", delete=False
        ) as dst:
            tmp_path = Path(dst.name)
            dst.write(data)
            dst.flush()
            os.fchmod(dst.fileno(), GENERATED_FILE_MODE)
            os.fsync(dst.fileno())
        tmp_path.replace(target)
        tmp_path = None
    finally:
        if tmp_path is not None:
            tmp_path.unlink(missing_ok=True)


def _save_image_atomically(image: Image.Image, target: Path, image_format: str, **save_kwargs: Any) -> None:
    target.parent.mkdir(parents=True, exist_ok=True)
    buf = BytesIO()
    image.save(buf, format=image_format, **save_kwargs)
    _write_atomically(target, buf.getvalue())


def build_branding(static_dir: Path = STATIC) -> None:
    """Keep small UI assets separate from the reusable full-size downloads."""
    with Image.open(static_dir / "logo.png") as source:
        logo = source.convert("RGBA")
    with Image.open(static_dir / "banner.png") as source:
        banner = source.convert("RGBA")

    _save_image_atomically(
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
            background = Image.new("RGBA", icon.size, "white")
            icon = Image.alpha_composite(background, icon).convert("RGB")
        _save_image_atomically(icon, static_dir / "img/favicons" / name, "PNG", optimize=True)
    _save_image_atomically(logo, static_dir / "favicon.ico", "ICO", sizes=[(16, 16), (32, 32), (48, 48)])

    preview = Image.new("RGB", (1200, 630), "white")
    fitted = ImageOps.contain(banner, (1200, 630), Image.Resampling.LANCZOS)
    preview.paste(fitted, ((1200 - fitted.width) // 2, (630 - fitted.height) // 2), fitted)
    _save_image_atomically(
        preview, static_dir / "img/og-image.jpg", "JPEG", quality=90, subsampling=0, optimize=True, progressive=True
    )

    with Image.open(static_dir / "img/avatar.webp") as source:
        avatar = ImageOps.exif_transpose(source).convert("RGB")
    avatar.info.clear()
    _save_image_atomically(avatar, static_dir / "img/avatar-vcard.jpg", "JPEG", quality=85, optimize=True)


def main(argv: Sequence[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False, suggest_on_error=True)
    parser.parse_args(argv)
    build_branding()


if __name__ == "__main__":
    main()
