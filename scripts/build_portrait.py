#!/usr/bin/env -S uv run --quiet --script
# /// script
# requires-python = ">=3.14"
# dependencies = ["pillow>=12.0.0"]
# ///
"""Export the public portrait from a private JPEG master without personal metadata."""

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
MAX_SIDE = 2048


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


def export_portrait(source: Path, destination: Path) -> None:
    """Retain orientation and the color profile, dropping camera and contact records."""
    if source.resolve().is_relative_to(STATIC.resolve()):
        raise ValueError("keep the original portrait outside static/ and pass that private master")
    try:
        with Image.open(source) as original:
            if original.format not in {"JPEG", "MPO"}:
                raise ValueError("portrait master must be a JPEG image")
            profile = original.info.get("icc_profile")
            portrait = ImageOps.exif_transpose(original).convert("RGB")
            portrait.thumbnail((MAX_SIDE, MAX_SIDE), Image.Resampling.LANCZOS)
            portrait.info.clear()
            _save_image_atomically(
                portrait, destination, "JPEG", quality=90, optimize=True, progressive=True, icc_profile=profile
            )
    except OSError as error:
        raise RuntimeError("cannot export portrait: check the JPEG master and destination permissions") from error


def main(argv: Sequence[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False, suggest_on_error=True)
    parser.add_argument("source", type=Path, help="JPEG master outside the public static tree")
    arguments = parser.parse_args(argv)
    export_portrait(arguments.source, STATIC / "portrait.jpg")


if __name__ == "__main__":
    main()
