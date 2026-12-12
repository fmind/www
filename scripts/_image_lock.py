"""Lockfile schema, atomic file I/O, and safe directory scanning for article image derivatives."""

import json
import os
import stat
import sys
from collections.abc import Iterable
from dataclasses import dataclass
from hashlib import sha256
from io import BytesIO
from pathlib import Path, PurePosixPath
from tempfile import NamedTemporaryFile
from typing import Annotated, Any, TextIO, overload

from PIL import Image
from pydantic import AfterValidator, BaseModel, ConfigDict, Field, field_validator

GENERATED_FILE_MODE = 0o644
LOCK_VERSION = 2


class ImageDerivativeError(RuntimeError):
    """An article-image derivative could not be generated safely."""


def _trimmed(value: str) -> str:
    if not value or value.strip() != value:
        raise ValueError("expected a non-empty trimmed string")
    return value


type _Trimmed = Annotated[str, AfterValidator(_trimmed)]
type _Digest = Annotated[str, Field(pattern=r"^[0-9a-f]{64}$", min_length=64, max_length=64)]


class _StrictModel(BaseModel):
    model_config = ConfigDict(strict=True, extra="forbid", frozen=True)


class LockEntry(_StrictModel):
    source_sha256: _Digest = Field(alias="sha256")
    targets: dict[str, _Digest]


class EncoderRecipe(_StrictModel):
    algorithm: _Trimmed
    method: Annotated[int, Field(ge=0, le=6)]
    quality: Annotated[int, Field(ge=0, le=100)]


class LockDocument(_StrictModel):
    version: Annotated[int, Field(ge=LOCK_VERSION, le=LOCK_VERSION)]
    recipe: EncoderRecipe
    widths: Annotated[list[Annotated[int, Field(gt=0)]], Field(min_length=1)]
    sources: dict[str, LockEntry]

    @field_validator("widths")
    @classmethod
    def ascending_widths(cls, widths: list[int]) -> list[int]:
        if widths != sorted(set(widths)):
            raise ValueError("widths must be ascending and unique")
        return widths


@dataclass(frozen=True, slots=True)
class DerivativeLock:
    recipe: EncoderRecipe | None
    widths: tuple[int, ...]
    sources: dict[str, LockEntry]


@overload
def read_regular_file(path: Path, *, what: str = "") -> bytes: ...
@overload
def read_regular_file(path: Path, *, missing_ok: bool, what: str = "") -> bytes | None: ...
def read_regular_file(path: Path, *, missing_ok: bool = False, what: str = "") -> bytes | None:
    """Read a real regular file; a missing one is None when `missing_ok`."""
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


def write_atomically(target: Path, data: bytes) -> None:
    temporary: Path | None = None
    primary_error: BaseException | None = None
    try:
        try:
            with NamedTemporaryFile(
                mode="wb",
                dir=target.parent,
                prefix=f".{target.name}.",
                suffix=".tmp",
                delete=False,
            ) as destination:
                temporary = Path(destination.name)
                destination.write(data)
                destination.flush()
                os.fchmod(destination.fileno(), GENERATED_FILE_MODE)
                os.fsync(destination.fileno())
        except OSError as error:
            raise ImageDerivativeError(f'write "{target}": {error}') from error

        if temporary is None:
            raise ImageDerivativeError(f'write "{target}": temporary path unavailable')
        try:
            temporary.replace(target)
        except OSError as error:
            raise ImageDerivativeError(f'replace "{target}": {error}') from error
        temporary = None
    except BaseException as error:
        primary_error = error
        raise
    finally:
        if temporary is not None:
            try:
                temporary.unlink(missing_ok=True)
            except OSError as error:
                if primary_error is not None:
                    primary_error.add_note(f'clean temporary for "{target}": {error}')
                else:
                    raise ImageDerivativeError(f'clean temporary for "{target}": {error}') from error


def save_image_atomically(image: Image.Image, target: Path, image_format: str, **save_kwargs: Any) -> None:
    """Encode an image into memory and write it atomically so failures never truncate targets."""
    target.parent.mkdir(parents=True, exist_ok=True)
    buffer = BytesIO()
    image.save(buffer, format=image_format, **save_kwargs)
    write_atomically(target, buffer.getvalue())


def set_generated_mode(path: Path) -> bool:
    try:
        if stat.S_IMODE(path.stat().st_mode) == GENERATED_FILE_MODE:
            return False
        path.chmod(GENERATED_FILE_MODE)
    except OSError as error:
        raise ImageDerivativeError(f'chmod "{path}": {error}') from error
    return True


def require_mode(path: Path) -> None:
    try:
        mode = stat.S_IMODE(path.lstat().st_mode)
    except OSError as error:
        raise ImageDerivativeError(f'inspect mode for "{path}": {error}') from error
    # Git tracks only the executable bit, and a umask such as 002 adds group write
    # on checkout. Require what serving needs: readable by all and not executable.
    if mode & 0o444 != 0o444 or mode & 0o111:
        raise ImageDerivativeError(
            f'mode for "{path}" must be readable by everyone and not executable (such as 0644), got {mode:04o}'
        )


def digest(data: bytes) -> str:
    return sha256(data).hexdigest()


def relative_name(root: Path, path: Path) -> str:
    try:
        return path.relative_to(root).as_posix()
    except ValueError as error:
        raise ImageDerivativeError(f'path "{path}" is outside image root "{root}"') from error


def reject_symlink_components(path: Path, *, label: str) -> None:
    absolute = path if path.is_absolute() else Path.cwd() / path
    current = Path(absolute.anchor)
    for component in absolute.parts[1:]:
        current /= component
        try:
            metadata = current.lstat()
        except FileNotFoundError:
            return
        except OSError as error:
            raise ImageDerivativeError(f'inspect {label} "{path}": {error}') from error
        if stat.S_ISLNK(metadata.st_mode):
            raise ImageDerivativeError(f'{label} "{path}" crosses symbolic link "{current}"')


def _validated_relative_path(value: object, *, field: str) -> str:
    if not isinstance(value, str):
        raise ValueError(f"{field} must be a string")
    path = PurePosixPath(value)
    if path.is_absolute() or len(path.parts) != 2 or path.as_posix() != value or ".." in path.parts:
        raise ValueError(f'{field} must be a two-level relative POSIX path, got "{value}"')
    return value


def parse_lock(data: object) -> DerivativeLock:
    document = LockDocument.model_validate(data)
    widths = tuple(document.widths)
    # Shape validation cannot establish filename ownership; retain this explicit
    # check before any supplied path can affect the derivative archive.
    for source_name, entry in document.sources.items():
        source_path = PurePosixPath(_validated_relative_path(source_name, field="source path"))
        valid_targets = {source_path.with_name(f"{source_path.stem}-{width}.webp").as_posix() for width in widths}
        for target_name in entry.targets:
            _validated_relative_path(target_name, field="target path")
            if target_name not in valid_targets:
                raise ValueError(f'target "{target_name}" does not belong to source "{source_name}"')
    return DerivativeLock(recipe=document.recipe, widths=widths, sources=document.sources)


def load_lock(path: Path, *, required: bool) -> DerivativeLock:
    reject_symlink_components(path, label="derivative lock")
    data = read_regular_file(path, missing_ok=not required, what="derivative lock ")
    if data is None:
        return DerivativeLock(recipe=None, widths=(), sources={})
    try:
        return parse_lock(json.loads(data))
    except (json.JSONDecodeError, UnicodeDecodeError, ValueError) as error:
        raise ImageDerivativeError(f'read derivative lock "{path}": {error}') from error


def lock_bytes(lock: DerivativeLock) -> bytes:
    if lock.recipe is None:
        raise ImageDerivativeError("cannot serialize a derivative lock without an encoder recipe")
    payload = {
        "recipe": lock.recipe.model_dump(),
        "version": LOCK_VERSION,
        "widths": list(lock.widths),
        "sources": {name: entry.model_dump(by_alias=True) for name, entry in lock.sources.items()},
    }
    return (json.dumps(payload, indent=2, sort_keys=True) + "\n").encode()


def write_lock(path: Path, lock: DerivativeLock) -> None:
    data = lock_bytes(lock)
    try:
        existing = path.read_bytes()
    except FileNotFoundError:
        existing = None
    except OSError as error:
        raise ImageDerivativeError(f'read "{path}": {error}') from error
    if existing == data:
        set_generated_mode(path)
        return
    write_atomically(path, data)


def remove_obsolete_target(target: Path) -> bool:
    try:
        target.unlink()
    except FileNotFoundError:
        return False
    except OSError as error:
        raise ImageDerivativeError(f'remove obsolete derivative "{target}": {error}') from error
    return True


def locked_target_names(lock: DerivativeLock) -> set[str]:
    return {target for entry in lock.sources.values() for target in entry.targets}


def _scan_article_directory(directory: Path) -> list[Path]:
    try:
        directory_metadata = directory.lstat()
    except OSError as error:
        raise ImageDerivativeError(f'inspect article image directory "{directory}": {error}') from error
    if stat.S_ISLNK(directory_metadata.st_mode):
        raise ImageDerivativeError(f'article image path "{directory}" must be a real directory')
    if stat.S_ISREG(directory_metadata.st_mode):
        raise ImageDerivativeError(f'unexpected article image root entry "{directory}"')
    if not stat.S_ISDIR(directory_metadata.st_mode):
        raise ImageDerivativeError(f'article image path "{directory}" must be a real directory')
    try:
        entries = sorted(directory.iterdir())
    except OSError as error:
        raise ImageDerivativeError(f'list article image directory "{directory}": {error}') from error
    files: list[Path] = []
    for path in entries:
        try:
            metadata = path.lstat()
        except OSError as error:
            raise ImageDerivativeError(f'inspect article image path "{path}": {error}') from error
        if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
            raise ImageDerivativeError(f'read "{path}": expected a real regular file')
        files.append(path)
    return files


def scan_image_tree(root: Path) -> list[Path]:
    reject_symlink_components(root, label="image root")
    try:
        root_metadata = root.lstat()
    except OSError as error:
        raise ImageDerivativeError(f'inspect image root "{root}": {error}') from error
    if stat.S_ISLNK(root_metadata.st_mode) or not stat.S_ISDIR(root_metadata.st_mode):
        raise ImageDerivativeError(f'image root "{root}" must be a real directory')
    try:
        directories = sorted(root.iterdir())
    except OSError as error:
        raise ImageDerivativeError(f"list article image directories: {error}") from error
    files: list[Path] = []
    for directory in directories:
        files.extend(_scan_article_directory(directory))
    return files


def reject_shared_stems(sources: Iterable[Path]) -> None:
    # Derivatives are named <stem>-<width>.webp, so sources sharing a stem would
    # overwrite each other's files. Compare case-insensitively for macOS checkouts.
    owners: dict[tuple[Path, str], Path] = {}
    for source in sorted(sources):
        other = owners.setdefault((source.parent, source.stem.casefold()), source)
        if other != source:
            raise ImageDerivativeError(
                f'sources "{other}" and "{source}" share a stem; rename one, '
                "since derivatives are named <stem>-<width>.webp"
            )


def write_summary(output: TextIO | None, summary: str) -> None:
    destination = sys.stdout if output is None else output
    try:
        destination.write(summary)
    except (OSError, ValueError) as error:
        raise ImageDerivativeError(f"write summary: {error}") from error
