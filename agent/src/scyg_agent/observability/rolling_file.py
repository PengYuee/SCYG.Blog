"""Local hourly log volumes for the Blog Agent."""

from __future__ import annotations

import errno
import os
import re
import stat
import sys
import time
from collections import deque
from contextlib import suppress
from dataclasses import dataclass
from datetime import date
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from pathlib import Path

_HOUR_FORMAT = "%Y-%m-%d-%H"
_LOG_NAME = re.compile(r"([0-9]{4}-[0-9]{2}-[0-9]{2})-([01][0-9]|2[0-3])(?:\.([0-9]{3,}))?\.log")
_SECOND_NS = 1_000_000_000
_DAY_NS = 86_400 * _SECOND_NS


@dataclass(frozen=True, slots=True)
class _Volume:
    path: Path
    hour: str
    part: int
    info: os.stat_result


@dataclass(slots=True)
class _ActiveVolume:
    fd: int
    hour: str
    directory: os.stat_result
    size: int
    total: int
    history: deque[_Volume]


class RollingFile:
    """Append complete log lines under the logging handler's lock."""

    def __init__(
        self,
        root: Path,
        *,
        max_bytes: int,
        max_total_bytes: int,
        max_age_days: int,
        auto_clean: bool,
    ) -> None:
        """Keep the validated settings; defer disk access until the first write."""
        self._directory: Path = root / "blog-agent"
        self._max_bytes: int = max_bytes
        self._max_total_bytes: int = max_total_bytes
        self._max_age_ns: int = max_age_days * _DAY_NS
        self._auto_clean: bool = auto_clean
        self._active: _ActiveVolume | None = None
        self._closed: bool = False

    def write(self, line: bytes) -> None:
        """Append a terminated UTF-8 line and report file failures to the handler.

        Raises:
            OSError: The log volume could not be opened, written, or cleaned.
        """
        if self._closed or not line:
            return
        now = time.time_ns()
        hour = time.strftime(_HOUR_FORMAT, time.localtime(now // _SECOND_NS))
        active = self._active
        try:
            if active is None or active.hour != hour or active.size >= self._max_bytes:
                self._release()
                active = self._open(hour)
                self._active = active
            _write_line(active.fd, line)
        except OSError:
            with suppress(OSError):
                self._release()
            raise

        active.size += len(line)
        active.total += len(line)
        if self._auto_clean:
            self._clean(active, now)

    def close(self) -> None:
        """Close the file and ignore subsequent writes."""
        self._closed = True
        self._release()

    def _release(self) -> None:
        active, self._active = self._active, None
        if active is not None:
            os.close(active.fd)

    def _open(self, hour: str) -> _ActiveVolume:
        root = self._directory.parent
        root.mkdir(mode=0o700, parents=True, exist_ok=True)
        _ = _directory_info(root)
        with suppress(FileExistsError):
            self._directory.mkdir(mode=0o700)
        directory = _directory_info(self._directory)

        volumes = self._scan()
        latest = max(
            (volume for volume in volumes if volume.hour == hour),
            key=lambda volume: volume.part,
            default=None,
        )
        current = latest if latest is not None and latest.info.st_size < self._max_bytes else None
        part = latest.part + 1 if latest is not None else 0
        path = current.path if current is not None else self._directory / _volume_name(hour, part)
        history: deque[_Volume] = deque()
        if self._auto_clean:
            history.extend(
                sorted(
                    (volume for volume in volumes if volume is not current),
                    key=lambda volume: (volume.info.st_mtime_ns, volume.hour, volume.part),
                ),
            )
        fd, size = self._open_volume(path, current, directory)
        total = size + sum(volume.info.st_size for volume in history)
        return _ActiveVolume(fd, hour, directory, size, total, history)

    def _open_volume(
        self,
        path: Path,
        current: _Volume | None,
        directory: os.stat_result,
    ) -> tuple[int, int]:
        flags = os.O_WRONLY | os.O_APPEND
        if current is None:
            flags |= os.O_CREAT | os.O_EXCL
        if sys.platform == "win32":
            flags |= os.O_BINARY
        else:
            flags |= os.O_NOFOLLOW | os.O_NONBLOCK
        self._require_same_directory(directory)
        fd = os.open(path, flags, 0o600)
        try:
            self._require_same_directory(directory)
            size = _verified_size(fd, path, current)
        except OSError:
            with suppress(OSError):
                os.close(fd)
            raise
        return fd, size

    def _scan(self) -> list[_Volume]:
        volumes: list[_Volume] = []
        for path in self._directory.iterdir():
            name = _parse_log_name(path.name)
            if name is None:
                continue
            info = path.lstat()
            if _is_owned_file(info):
                volumes.append(_Volume(path, *name, info))
        return volumes

    def _require_same_directory(self, before: os.stat_result) -> None:
        _ = _directory_info(self._directory.parent)
        if not os.path.samestat(before, _directory_info(self._directory)):
            raise OSError(errno.EBUSY, os.strerror(errno.EBUSY), self._directory)

    def _clean(self, active: _ActiveVolume, now: int) -> None:
        while active.history:
            old = active.history[0]
            if (
                now - old.info.st_mtime_ns < self._max_age_ns
                and active.total < self._max_total_bytes
            ):
                return
            self._require_same_directory(active.directory)
            with suppress(FileNotFoundError):
                info = old.path.lstat()
                if _is_owned_file(info) and os.path.samestat(old.info, info):
                    old.path.unlink()
            active.total -= old.info.st_size
            _ = active.history.popleft()


def _volume_name(hour: str, part: int) -> str:
    return f"{hour}.{part:03d}.log" if part else f"{hour}.log"


def _parse_log_name(name: str) -> tuple[str, int] | None:
    match = _LOG_NAME.fullmatch(name)
    if match is None:
        return None
    day, hour, sequence = match.groups()
    try:
        _ = date.fromisoformat(day)
    except ValueError:
        return None
    stamp = f"{day}-{hour}"
    part = int(sequence) if sequence is not None else 0
    return (stamp, part) if name == _volume_name(stamp, part) else None


def _is_reparse_point(info: os.stat_result) -> bool:
    return sys.platform == "win32" and bool(
        info.st_file_attributes & stat.FILE_ATTRIBUTE_REPARSE_POINT,
    )


def _directory_info(path: Path) -> os.stat_result:
    info = path.lstat()
    if not stat.S_ISDIR(info.st_mode) or _is_reparse_point(info):
        raise NotADirectoryError(errno.ENOTDIR, os.strerror(errno.ENOTDIR), path)
    return info


def _is_owned_file(info: os.stat_result) -> bool:
    return stat.S_ISREG(info.st_mode) and info.st_nlink == 1 and not _is_reparse_point(info)


def _verified_size(fd: int, path: Path, current: _Volume | None) -> int:
    actual = os.fstat(fd)
    # An append target must still be the same file that appeared in the scan.
    named = path.lstat()
    if (
        not _is_owned_file(named)
        or not os.path.samestat(named, actual)
        or (current is not None and not os.path.samestat(current.info, actual))
    ):
        raise OSError(errno.EBUSY, os.strerror(errno.EBUSY), path)
    return actual.st_size


def _write_line(fd: int, line: bytes) -> None:
    if os.write(fd, line) != len(line):
        raise OSError(errno.EIO, os.strerror(errno.EIO))
