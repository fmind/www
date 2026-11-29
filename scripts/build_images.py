"""Generate deterministic WebP derivatives for article images."""

import os
import sys
from argparse import ArgumentParser
from collections.abc import Generator, Mapping, Sequence
from contextlib import contextmanager
from io import BytesIO
from pathlib import Path, PurePosixPath
from typing import TextIO

import PIL
from PIL import ExifTags, Image, features

from scripts._image_lock import (
    GENERATED_FILE_MODE as GENERATED_FILE_MODE,
)
from scripts._image_lock import (
    DerivativeLock,
    EncoderRecipe,
    LockEntry,
    digest,
    load_lock,
    locked_target_names,
    read_regular_file,
    relative_name,
    remove_obsolete_target,
    require_mode,
    scan_image_tree,
    set_generated_mode,
    write_atomically,
    write_lock,
    write_summary,
)
from scripts._image_lock import (
    ImageDerivativeError as ImageDerivativeError,
)
from scripts._image_lock import (
    reject_shared_stems as _reject_shared_stems,
)
from www.models import CARD_COVER_WIDTH, DERIVATIVE_WIDTHS, SOURCE_EXTENSIONS

ARTICLE_IMAGE_ROOT = Path("static/img/articles")
DERIVATIVE_LOCK_PATH = Path("assets/image-derivatives.json")
DERIVATIVE_QUALITY = 75
DERIVATIVE_METHOD = 6
_COVER_STEM = "cover"
# Bump this identifier whenever resizing, color handling, or encoder semantics change;
# the library versions below bind the native codec implementation as well.
_ENCODER_ALGORITHM = "pillow-webp-bicubic-no-upscale-v1"
# Article Markdown deliberately promotes local MP4 image syntax into video markup.
_ARTICLE_MEDIA_EXTENSIONS = (*SOURCE_EXTENSIONS, ".mp4")
# Re-exported for unit tests that monkeypatch os.fsync via `images.os`.
_OS_MODULE = os


def is_source(path: Path) -> bool:
    """Return whether a path names an authored image rather than a derivative."""
    extension = path.suffix
    if extension.lower() not in SOURCE_EXTENSIONS:
        return False
    stem = path.name[: -len(extension)]
    return not any(stem.endswith(f"-{width}") for width in DERIVATIVE_WIDTHS)


def derivative_name(source: Path, width: int) -> Path:
    """Return the renderer-owned filename for one source and ladder width."""
    return source.with_name(f"{source.stem}-{width}.webp")


def derivative_size(source_size: tuple[int, int], width: int) -> tuple[int, int]:
    """Return a proportional target size without upscaling the source."""
    source_width, source_height = source_size
    if source_width <= width:
        return source_size
    return width, source_height * width // source_width


def _is_cover(source: Path) -> bool:
    return source.stem == _COVER_STEM


def _eligible_widths(source: Path, source_width: int) -> tuple[int, ...]:
    return tuple(
        width
        for width in DERIVATIVE_WIDTHS
        if source_width > width or (width == CARD_COVER_WIDTH and _is_cover(source))
    )


def _require_derivable(source: Path, decoded: Image.Image) -> None:
    """Reject sources whose derivatives would silently differ from what browsers show."""
    # Browsers rotate by EXIF orientation, but resizing and the article's width and
    # height attributes use the stored pixels, so any rotated source renders wrongly.
    orientation = decoded.getexif().get(ExifTags.Base.Orientation)
    if orientation not in (None, 1):
        raise ImageDerivativeError(
            f'source "{source}" has EXIF orientation {orientation}; export it upright without the rotation tag'
        )
    if getattr(decoded, "n_frames", 1) > 1 and _eligible_widths(source, decoded.width):
        smaller = "" if _is_cover(source) else f" or at most {DERIVATIVE_WIDTHS[0]}px wide"
        raise ImageDerivativeError(
            f'source "{source}" is animated, but derivatives keep only its first frame; export a single frame{smaller}'
        )


@contextmanager
def _open(path: Path, data: bytes) -> Generator[Image.Image]:
    """Open image bytes; a decode failure inside the block names `path`."""
    try:
        with Image.open(BytesIO(data)) as decoded:
            yield decoded
    except (OSError, ValueError) as error:
        raise ImageDerivativeError(f'decode "{path}": {error}') from error


def _inspect_source(source: Path, data: bytes) -> tuple[int, int]:
    with _open(source, data) as decoded:
        _require_derivable(source, decoded)
        return decoded.size


def _decode(source: Path, data: bytes) -> Image.Image:
    with _open(source, data) as decoded:
        # Loading before the byte buffer closes also makes decode failures
        # surface at the boundary carrying the source path.
        decoded.load()
        _require_derivable(source, decoded)
        return decoded.copy()


def _encode(decoded: Image.Image, target: Path, width: int) -> bytes:
    output_image = decoded
    size = derivative_size(decoded.size, width)
    if size != decoded.size:
        # Bicubic (Catmull-Rom) resampling keeps the recorded encoder recipe stable.
        output_image = decoded.resize(size, Image.Resampling.BICUBIC)
    encoded = BytesIO()
    try:
        output_image.save(
            encoded,
            format="WEBP",
            quality=DERIVATIVE_QUALITY,
            method=DERIVATIVE_METHOD,
        )
    except (OSError, ValueError) as error:
        raise ImageDerivativeError(f'encode "{target}": {error}') from error
    finally:
        if output_image is not decoded:
            output_image.close()
    return encoded.getvalue()


def _current_recipe() -> EncoderRecipe:
    webp_version = features.version("webp")
    if webp_version is None:
        raise ImageDerivativeError("Pillow was built without WebP encoder support")
    return EncoderRecipe(
        algorithm=_ENCODER_ALGORITHM,
        method=DERIVATIVE_METHOD,
        pillow_version=PIL.__version__,
        quality=DERIVATIVE_QUALITY,
        webp_version=webp_version,
    )


def _ensure_locked_target(
    source: Path,
    source_data: bytes,
    decoded: Image.Image | None,
    target: Path,
    width: int,
    trusted_digest: str | None,
) -> tuple[str, bool, Image.Image | None]:
    existing = read_regular_file(target, missing_ok=True)
    if existing is not None and trusted_digest is not None and digest(existing) == trusted_digest:
        return trusted_digest, set_generated_mode(target), decoded

    if decoded is None:
        decoded = _decode(source, source_data)
    encoded = _encode(decoded, target, width)
    encoded_digest = digest(encoded)
    if existing == encoded:
        return encoded_digest, set_generated_mode(target), decoded
    write_atomically(target, encoded)
    return encoded_digest, True, decoded


def _discover_sources(root: Path, lock: DerivativeLock) -> list[Path]:
    known_targets = locked_target_names(lock)
    return [
        path for path in scan_image_tree(root) if relative_name(root, path) not in known_targets and is_source(path)
    ]


def _generate_locked(
    root: Path,
    sources: list[Path],
    old_lock: DerivativeLock,
    recipe: EncoderRecipe,
) -> tuple[DerivativeLock, int]:
    new_entries: dict[str, LockEntry] = {}
    changed_sources: set[str] = set()
    current_targets: set[str] = set()

    for source in sources:
        source_name = relative_name(root, source)
        source_data = read_regular_file(source)
        source_digest = digest(source_data)
        old_entry = old_lock.sources.get(source_name)
        trusted_source = (
            old_lock.recipe == recipe and old_entry is not None and old_entry.source_sha256 == source_digest
        )
        decoded: Image.Image | None = None
        target_digests: dict[str, str] = {}
        try:
            if trusted_source:
                source_width, _ = _inspect_source(source, source_data)
            else:
                decoded = _decode(source, source_data)
                source_width = decoded.width
            for width in _eligible_widths(source, source_width):
                target = derivative_name(source, width)
                target_name = relative_name(root, target)
                current_targets.add(target_name)
                trusted_digest = (
                    old_entry.targets.get(target_name) if trusted_source and old_entry is not None else None
                )
                target_digest, changed, decoded = _ensure_locked_target(
                    source,
                    source_data,
                    decoded,
                    target,
                    width,
                    trusted_digest,
                )
                target_digests[target_name] = target_digest
                if changed:
                    changed_sources.add(source_name)
        finally:
            if decoded is not None:
                decoded.close()
        new_entries[source_name] = LockEntry(sha256=source_digest, targets=target_digests)

    obsolete_targets = locked_target_names(old_lock) - current_targets
    current_source_names = set(new_entries)
    for target_name in sorted(obsolete_targets):
        if remove_obsolete_target(root / PurePosixPath(target_name)):
            old_owner = next(
                (source_name for source_name, entry in old_lock.sources.items() if target_name in entry.targets),
                None,
            )
            if old_owner in current_source_names:
                changed_sources.add(old_owner)

    return (
        DerivativeLock(recipe=recipe, widths=tuple(DERIVATIVE_WIDTHS), sources=new_entries),
        len(changed_sources),
    )


def _collect_expected_targets(
    root: Path,
    lock: DerivativeLock,
    source_paths: Mapping[str, Path],
) -> dict[str, tuple[Path, tuple[int, int], str]]:
    expected_targets: dict[str, tuple[Path, tuple[int, int], str]] = {}
    for source_name in sorted(lock.sources):
        source = source_paths[source_name]
        require_mode(source)
        source_data = read_regular_file(source)
        entry = lock.sources[source_name]
        if digest(source_data) != entry.source_sha256:
            raise ImageDerivativeError(
                f'source digest differs from the lock for "{source}"; run `mise run build:images`'
            )
        source_size = _inspect_source(source, source_data)
        eligible_widths = _eligible_widths(source, source_size[0])
        expected_names = {relative_name(root, derivative_name(source, width)): width for width in eligible_widths}
        if missing_entries := sorted(set(expected_names) - set(entry.targets)):
            raise ImageDerivativeError(f'derivative target is absent from the lock: "{root / missing_entries[0]}"')
        if obsolete_entries := sorted(set(entry.targets) - set(expected_names)):
            raise ImageDerivativeError(
                f'obsolete derivative target remains in the lock: "{root / obsolete_entries[0]}"'
            )
        for target_name, width in expected_names.items():
            target = root / PurePosixPath(target_name)
            expected_targets[target_name] = (target, derivative_size(source_size, width), entry.targets[target_name])
    return expected_targets


def _verify_target_files(expected_targets: Mapping[str, tuple[Path, tuple[int, int], str]]) -> None:
    for target_name in sorted(expected_targets):
        target, expected_size, expected_digest = expected_targets[target_name]
        require_mode(target)
        target_data = read_regular_file(target)
        if digest(target_data) != expected_digest:
            raise ImageDerivativeError(
                f'target digest differs from the lock for "{target}"; run `mise run build:images`'
            )
        with _open(target, target_data) as decoded:
            target_format, target_size = decoded.format, decoded.size
        if target_format != "WEBP":
            raise ImageDerivativeError(f'derivative target "{target}" must use WebP, got {target_format or "unknown"}')
        if target_size != expected_size:
            raise ImageDerivativeError(
                f'derivative target "{target}" must be {expected_size[0]}x{expected_size[1]}, '
                f"got {target_size[0]}x{target_size[1]}"
            )


def check_derivatives(root: Path, *, lock_path: Path, output: TextIO | None = None) -> None:
    """Validate the complete derivative archive without changing filesystem state."""
    lock = load_lock(lock_path, required=True)
    require_mode(lock_path)
    if lock.recipe != _current_recipe():
        raise ImageDerivativeError("encoder recipe differs from the derivative lock; run `mise run build:images`")
    if lock.widths != tuple(DERIVATIVE_WIDTHS):
        raise ImageDerivativeError(
            f"derivative widths differ from the lock: expected {list(DERIVATIVE_WIDTHS)}, got {list(lock.widths)}; "
            "run `mise run build:images`"
        )

    files = scan_image_tree(root)
    if unexpected_media := next(
        (path for path in files if path.suffix.lower() not in _ARTICLE_MEDIA_EXTENSIONS),
        None,
    ):
        raise ImageDerivativeError(f'unexpected article media file "{unexpected_media}"')
    image_paths = {relative_name(root, path): path for path in files if path.suffix.lower() in SOURCE_EXTENSIONS}
    source_paths = {name: path for name, path in image_paths.items() if is_source(path)}
    expected_source_names = set(lock.sources)
    actual_source_names = set(source_paths)
    if missing_sources := sorted(expected_source_names - actual_source_names):
        raise ImageDerivativeError(f'missing source image "{root / PurePosixPath(missing_sources[0])}"')
    if unexpected_sources := sorted(actual_source_names - expected_source_names):
        raise ImageDerivativeError(f'unexpected source image "{source_paths[unexpected_sources[0]]}"')
    _reject_shared_stems(source_paths.values())

    expected_targets = _collect_expected_targets(root, lock, source_paths)
    actual_target_names = set(image_paths) - actual_source_names
    expected_target_names = set(expected_targets)
    if missing_targets := sorted(expected_target_names - actual_target_names):
        raise ImageDerivativeError(f'missing derivative target "{root / PurePosixPath(missing_targets[0])}"')
    if unexpected_targets := sorted(actual_target_names - expected_target_names):
        raise ImageDerivativeError(f'unexpected derivative target "{image_paths[unexpected_targets[0]]}"')
    _verify_target_files(expected_targets)

    widths = " ".join(str(width) for width in DERIVATIVE_WIDTHS)
    write_summary(
        output,
        f"image derivatives: {len(source_paths)} sources and {len(expected_targets)} targets verified "
        f"([{widths}] px, q{DERIVATIVE_QUALITY})\n",
    )


def generate_derivatives(
    root: Path,
    *,
    lock_path: Path,
    output: TextIO | None = None,
    require_lock: bool = False,
) -> None:
    """Generate article derivatives in stable source-path order and record them in the lock.

    A missing lock starts an empty one unless `require_lock` is set, as it is for the repository.
    """
    old_lock = load_lock(lock_path, required=require_lock)
    sources = _discover_sources(root, old_lock)
    if not sources:
        raise ImageDerivativeError(f'list article images: no source images under "{root}"')
    _reject_shared_stems(sources)

    new_lock, generated = _generate_locked(root, sources, old_lock, _current_recipe())
    write_lock(lock_path, new_lock)
    skipped = len(sources) - generated
    widths = " ".join(str(width) for width in DERIVATIVE_WIDTHS)
    summary = f"image derivatives: {generated} generated, {skipped} skipped ([{widths}] px, q{DERIVATIVE_QUALITY})\n"
    write_summary(output, summary)


def main(argv: Sequence[str] = ()) -> None:
    """Verify every repository derivative against its current source bytes."""
    parser = ArgumentParser(description=__doc__, allow_abbrev=False, suggest_on_error=True)
    parser.add_argument("--check", action="store_true", help="validate the derivative archive without writing")
    options = parser.parse_args(argv)
    try:
        if options.check:
            check_derivatives(ARTICLE_IMAGE_ROOT, lock_path=DERIVATIVE_LOCK_PATH)
        else:
            generate_derivatives(
                ARTICLE_IMAGE_ROOT,
                lock_path=DERIVATIVE_LOCK_PATH,
                require_lock=True,
            )
    except ImageDerivativeError as error:
        action = "check" if options.check else "generate"
        sys.stderr.write(f"{action} image derivatives: {error}\n")
        raise SystemExit(1) from None


if __name__ == "__main__":
    main(sys.argv[1:])
