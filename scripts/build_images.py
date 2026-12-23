#!/usr/bin/env -S uv run --quiet --script
# /// script
# requires-python = ">=3.14"
# dependencies = ["pillow>=12.0.0"]
# ///
"""Generate deterministic WebP derivatives for article images."""

import json
import os
import stat
import sys
from argparse import ArgumentParser
from collections.abc import Generator, Iterable, Mapping, Sequence
from contextlib import contextmanager
from dataclasses import dataclass
from hashlib import sha256
from io import BytesIO
from pathlib import Path, PurePosixPath
from tempfile import NamedTemporaryFile
from typing import TextIO

from PIL import ExifTags, Image, features

CARD_COVER_WIDTH = 800
DERIVATIVE_WIDTHS = (800, 1280)
SOURCE_EXTENSIONS = (".webp", ".gif", ".png", ".jpg", ".jpeg")

ARTICLE_IMAGE_ROOT = Path("static/img/articles")
DERIVATIVE_LOCK_PATH = Path("assets/image-derivatives.json")
DERIVATIVE_QUALITY = 75
DERIVATIVE_METHOD = 6
GENERATED_FILE_MODE = 0o644
LOCK_VERSION = 2
_COVER_STEM = "cover"
_ENCODER_ALGORITHM = "pillow-webp-bicubic-no-upscale-v1"
_ARTICLE_MEDIA_EXTENSIONS = (*SOURCE_EXTENSIONS, ".mp4")


class ImageDerivativeError(RuntimeError):
    """An article-image derivative could not be generated safely."""


@dataclass(frozen=True, slots=True)
class LockEntry:
    source_sha256: str
    targets: dict[str, str]


@dataclass(frozen=True, slots=True)
class EncoderRecipe:
    algorithm: str
    method: int
    quality: int


@dataclass(frozen=True, slots=True)
class DerivativeLock:
    recipe: EncoderRecipe | None
    widths: tuple[int, ...]
    sources: dict[str, LockEntry]


def _digest(data: bytes) -> str:
    return sha256(data).hexdigest()


def _is_hex_sha256(value: object) -> bool:
    return isinstance(value, str) and len(value) == 64 and all(c in "0123456789abcdef" for c in value)


def _read_regular_file(path: Path, *, missing_ok: bool = False, what: str = "") -> bytes | None:
    action = f'read {what}"{path}"'
    try:
        metadata = path.lstat()
        if stat.S_ISLNK(metadata.st_mode):
            raise ImageDerivativeError(f"{action}: symbolic links are not allowed")
        if not stat.S_ISREG(metadata.st_mode):
            raise ImageDerivativeError(f"{action}: expected a regular file")
        return path.read_bytes()
    except OSError as error:
        if missing_ok and isinstance(error, FileNotFoundError):
            return None
        raise ImageDerivativeError(f"{action}: {error}") from error


def _write_atomically(target: Path, data: bytes) -> None:
    temporary: Path | None = None
    try:
        with NamedTemporaryFile(
            mode="wb", dir=target.parent, prefix=f".{target.name}.", suffix=".tmp", delete=False
        ) as destination:
            temporary = Path(destination.name)
            destination.write(data)
            destination.flush()
            os.fchmod(destination.fileno(), GENERATED_FILE_MODE)
            os.fsync(destination.fileno())
        temporary.replace(target)
        temporary = None
    except OSError as error:
        raise ImageDerivativeError(f'write "{target}": {error}') from error
    finally:
        if temporary is not None:
            temporary.unlink(missing_ok=True)


def _set_generated_mode(path: Path) -> bool:
    if stat.S_IMODE(path.stat().st_mode) == GENERATED_FILE_MODE:
        return False
    path.chmod(GENERATED_FILE_MODE)
    return True


def _require_mode(path: Path) -> None:
    mode = stat.S_IMODE(path.lstat().st_mode)
    if mode & 0o444 != 0o444 or mode & 0o111:
        raise ImageDerivativeError(
            f'mode for "{path}" must be readable by everyone and not executable (such as 0644), got {mode:04o}'
        )


def _relative_name(root: Path, path: Path) -> str:
    return path.relative_to(root).as_posix()


def _reject_symlink_components(path: Path, *, label: str) -> None:
    absolute = path if path.is_absolute() else Path.cwd() / path
    current = Path(absolute.anchor)
    for component in absolute.parts[1:]:
        current /= component
        try:
            metadata = current.lstat()
        except FileNotFoundError:
            return
        if stat.S_ISLNK(metadata.st_mode):
            raise ImageDerivativeError(f'{label} "{path}" crosses symbolic link "{current}"')


def _validated_relative_path(value: object, *, field: str) -> str:
    if not isinstance(value, str):
        raise ValueError(f"{field} must be a string")
    path = PurePosixPath(value)
    if path.is_absolute() or len(path.parts) != 2 or path.as_posix() != value or ".." in path.parts:
        raise ValueError(f'{field} must be a two-level relative POSIX path, got "{value}"')
    return value


def _parse_lock(data: object) -> DerivativeLock:
    if not isinstance(data, dict):
        raise ValueError("lock root must be an object")
    if set(data.keys()) != {"version", "recipe", "widths", "sources"}:
        raise ValueError("lock keys must be version, recipe, widths, sources")
    if data["version"] != LOCK_VERSION or type(data["version"]) is not int:
        raise ValueError(f"lock version must be {LOCK_VERSION}")
    raw_recipe = data["recipe"]
    if not isinstance(raw_recipe, dict) or set(raw_recipe.keys()) != {"algorithm", "method", "quality"}:
        raise ValueError("invalid recipe object")
    alg, method, quality = raw_recipe["algorithm"], raw_recipe["method"], raw_recipe["quality"]
    if not isinstance(alg, str) or not alg or alg.strip() != alg:
        raise ValueError("recipe algorithm must be a non-empty trimmed string")
    if type(method) is not int or not 0 <= method <= 6:
        raise ValueError("recipe method must be an int in 0..6")
    if type(quality) is not int or not 0 <= quality <= 100:
        raise ValueError("recipe quality must be an int in 0..100")
    raw_widths = data["widths"]
    if not isinstance(raw_widths, list) or not raw_widths or any(type(w) is not int or w <= 0 for w in raw_widths):
        raise ValueError("widths must be a non-empty list of positive ints")
    if raw_widths != sorted(set(raw_widths)):
        raise ValueError("widths must be ascending and unique")
    widths = tuple(raw_widths)
    raw_sources = data["sources"]
    if not isinstance(raw_sources, dict):
        raise ValueError("sources must be an object")
    sources: dict[str, LockEntry] = {}
    for source_name, raw_entry in raw_sources.items():
        source_path = PurePosixPath(_validated_relative_path(source_name, field="source path"))
        if not isinstance(raw_entry, dict) or set(raw_entry.keys()) != {"sha256", "targets"}:
            raise ValueError(f'invalid lock entry for "{source_name}"')
        if not _is_hex_sha256(raw_entry["sha256"]) or not isinstance(raw_entry["targets"], dict):
            raise ValueError(f'invalid digest or targets for "{source_name}"')
        valid_targets = {source_path.with_name(f"{source_path.stem}-{w}.webp").as_posix() for w in widths}
        targets: dict[str, str] = {}
        for target_name, target_digest in raw_entry["targets"].items():
            _validated_relative_path(target_name, field="target path")
            if target_name not in valid_targets or not _is_hex_sha256(target_digest):
                raise ValueError(f'target "{target_name}" invalid for source "{source_name}"')
            targets[target_name] = target_digest
        sources[source_name] = LockEntry(source_sha256=raw_entry["sha256"], targets=targets)
    return DerivativeLock(recipe=EncoderRecipe(alg, method, quality), widths=widths, sources=sources)


def _load_lock(path: Path, *, required: bool) -> DerivativeLock:
    _reject_symlink_components(path, label="derivative lock")
    data = _read_regular_file(path, missing_ok=not required, what="derivative lock ")
    if data is None:
        return DerivativeLock(recipe=None, widths=(), sources={})
    try:
        return _parse_lock(json.loads(data))
    except (json.JSONDecodeError, UnicodeDecodeError, ValueError) as error:
        raise ImageDerivativeError(f'read derivative lock "{path}": {error}') from error


def _write_lock(path: Path, lock: DerivativeLock) -> None:
    if lock.recipe is None:
        raise ImageDerivativeError("cannot serialize a derivative lock without an encoder recipe")
    payload = {
        "recipe": {
            "algorithm": lock.recipe.algorithm,
            "method": lock.recipe.method,
            "quality": lock.recipe.quality,
        },
        "version": LOCK_VERSION,
        "widths": list(lock.widths),
        "sources": {
            name: {"sha256": entry.source_sha256, "targets": dict(entry.targets)}
            for name, entry in lock.sources.items()
        },
    }
    data = (json.dumps(payload, indent=2, sort_keys=True) + "\n").encode()
    try:
        existing = path.read_bytes()
    except FileNotFoundError:
        existing = None
    if existing == data:
        _set_generated_mode(path)
        return
    _write_atomically(path, data)


def _scan_image_tree(root: Path) -> list[Path]:
    _reject_symlink_components(root, label="image root")
    root_metadata = root.lstat()
    if stat.S_ISLNK(root_metadata.st_mode) or not stat.S_ISDIR(root_metadata.st_mode):
        raise ImageDerivativeError(f'image root "{root}" must be a real directory')
    files: list[Path] = []
    for directory in sorted(root.iterdir()):
        dmeta = directory.lstat()
        if stat.S_ISLNK(dmeta.st_mode) or not stat.S_ISDIR(dmeta.st_mode):
            raise ImageDerivativeError(f'article image path "{directory}" must be a real directory')
        for path in sorted(directory.iterdir()):
            meta = path.lstat()
            if stat.S_ISLNK(meta.st_mode) or not stat.S_ISREG(meta.st_mode):
                raise ImageDerivativeError(f'read "{path}": expected a real regular file')
            files.append(path)
    return files


def _reject_shared_stems(sources: Iterable[Path]) -> None:
    owners: dict[tuple[Path, str], Path] = {}
    for source in sorted(sources):
        other = owners.setdefault((source.parent, source.stem.casefold()), source)
        if other != source:
            raise ImageDerivativeError(
                f'sources "{other}" and "{source}" share a stem; rename one, '
                "since derivatives are named <stem>-<width>.webp"
            )


def is_source(path: Path) -> bool:
    ext = path.suffix
    if ext.lower() not in SOURCE_EXTENSIONS:
        return False
    stem = path.name[: -len(ext)]
    return not any(stem.endswith(f"-{w}") for w in DERIVATIVE_WIDTHS)


def derivative_name(source: Path, width: int) -> Path:
    return source.with_name(f"{source.stem}-{width}.webp")


def derivative_size(source_size: tuple[int, int], width: int) -> tuple[int, int]:
    sw, sh = source_size
    return source_size if sw <= width else (width, sh * width // sw)


def _is_cover(source: Path) -> bool:
    return source.stem == _COVER_STEM


def _eligible_widths(source: Path, source_width: int) -> tuple[int, ...]:
    return tuple(w for w in DERIVATIVE_WIDTHS if source_width > w or (w == CARD_COVER_WIDTH and _is_cover(source)))


def _require_derivable(source: Path, decoded: Image.Image) -> None:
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
        decoded.load()
        _require_derivable(source, decoded)
        return decoded.copy()


def _encode(decoded: Image.Image, target: Path, width: int) -> bytes:
    output_image = decoded
    size = derivative_size(decoded.size, width)
    if size != decoded.size:
        output_image = decoded.resize(size, Image.Resampling.BICUBIC)
    encoded = BytesIO()
    try:
        output_image.save(encoded, format="WEBP", quality=DERIVATIVE_QUALITY, method=DERIVATIVE_METHOD)
    except (OSError, ValueError) as error:
        raise ImageDerivativeError(f'encode "{target}": {error}') from error
    finally:
        if output_image is not decoded:
            output_image.close()
    return encoded.getvalue()


def _current_recipe() -> EncoderRecipe:
    if features.version("webp") is None:
        raise ImageDerivativeError("Pillow was built without WebP encoder support")
    return EncoderRecipe(algorithm=_ENCODER_ALGORITHM, method=DERIVATIVE_METHOD, quality=DERIVATIVE_QUALITY)


def generate_derivatives(
    root: Path, *, lock_path: Path, output: TextIO | None = None, require_lock: bool = False
) -> None:
    old_lock = _load_lock(lock_path, required=require_lock)
    known_targets = {t for e in old_lock.sources.values() for t in e.targets}
    sources = [p for p in _scan_image_tree(root) if _relative_name(root, p) not in known_targets and is_source(p)]
    if not sources:
        raise ImageDerivativeError(f'list article images: no source images under "{root}"')
    _reject_shared_stems(sources)

    recipe = _current_recipe()
    new_entries: dict[str, LockEntry] = {}
    changed_sources: set[str] = set()
    current_targets: set[str] = set()

    for source in sources:
        source_name = _relative_name(root, source)
        source_data = _read_regular_file(source)
        assert source_data is not None
        source_digest = _digest(source_data)
        old_entry = old_lock.sources.get(source_name)
        trusted = old_lock.recipe == recipe and old_entry is not None and old_entry.source_sha256 == source_digest
        decoded: Image.Image | None = None
        target_digests: dict[str, str] = {}
        try:
            sw = _inspect_source(source, source_data)[0] if trusted else (decoded := _decode(source, source_data)).width
            for width in _eligible_widths(source, sw):
                target = derivative_name(source, width)
                target_name = _relative_name(root, target)
                current_targets.add(target_name)
                trusted_digest = old_entry.targets.get(target_name) if trusted and old_entry is not None else None
                existing = _read_regular_file(target, missing_ok=True)
                if existing is not None and trusted_digest is not None and _digest(existing) == trusted_digest:
                    changed = _set_generated_mode(target)
                    td = trusted_digest
                else:
                    if decoded is None:
                        decoded = _decode(source, source_data)
                    encoded = _encode(decoded, target, width)
                    td = _digest(encoded)
                    if existing == encoded:
                        changed = _set_generated_mode(target)
                    else:
                        _write_atomically(target, encoded)
                        changed = True
                target_digests[target_name] = td
                if changed:
                    changed_sources.add(source_name)
        finally:
            if decoded is not None:
                decoded.close()
        new_entries[source_name] = LockEntry(sha256=source_digest, targets=target_digests)

    for target_name in sorted(known_targets - current_targets):
        try:
            (root / PurePosixPath(target_name)).unlink()
        except FileNotFoundError:
            pass
    _write_lock(lock_path, DerivativeLock(recipe=recipe, widths=tuple(DERIVATIVE_WIDTHS), sources=new_entries))
    widths = " ".join(str(w) for w in DERIVATIVE_WIDTHS)
    (sys.stdout if output is None else output).write(
        f"image derivatives: {len(changed_sources)} generated, {len(sources) - len(changed_sources)} skipped "
        f"([{widths}] px, q{DERIVATIVE_QUALITY})\n"
    )


def main(argv: Sequence[str] = ()) -> None:
    parser = ArgumentParser(description=__doc__, allow_abbrev=False, suggest_on_error=True)
    parser.parse_args(argv)
    try:
        generate_derivatives(ARTICLE_IMAGE_ROOT, lock_path=DERIVATIVE_LOCK_PATH, require_lock=True)
    except ImageDerivativeError as error:
        sys.stderr.write(f"generate image derivatives: {error}\n")
        raise SystemExit(1) from None


if __name__ == "__main__":
    main(sys.argv[1:])
