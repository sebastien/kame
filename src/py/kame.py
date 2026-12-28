"""Asynchronous embedding client for the Kame command line."""

from __future__ import annotations

import asyncio
import json
import os
import shutil
import signal
import tempfile
from pathlib import Path
from typing import Any, AsyncIterator, Iterable, Mapping


class KameError(RuntimeError):
    def __init__(self, message: str, *, returncode: int | None = None, stderr: str = "") -> None:
        super().__init__(message)
        self.returncode = returncode
        self.stderr = stderr


class _ProcessOwner:
    def __init__(self) -> None:
        self._processes: set[asyncio.subprocess.Process] = set()
        self._requests: set[asyncio.Task[Any]] = set()
        self._close_task: asyncio.Task[Any] | None = None

    async def _await_cleanup(self, cleanup: asyncio.Task[Any]) -> None:
        # Repeated cancellation must not abandon a child before it is reaped.
        while not cleanup.done():
            try:
                await asyncio.shield(cleanup)
            except asyncio.CancelledError:
                pass
        cleanup.result()

    async def _start(self, argv: list[str], *, cwd: str, env: Mapping[str, str] | None) -> asyncio.subprocess.Process:
        task = asyncio.current_task()
        registered = task is not None and task not in self._requests
        if registered:
            self._requests.add(task)
        spawn = asyncio.create_task(asyncio.create_subprocess_exec(
            *argv,
            cwd=cwd,
            env=dict(env) if env is not None else None,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            start_new_session=(os.name == "posix"),
        ))
        try:
            try:
                process = await asyncio.shield(spawn)
            except asyncio.CancelledError:
                # Creation may already have launched the child: publish and reap
                # it before letting cancellation leave the owning request.
                async def reap() -> None:
                    process = await spawn
                    self._processes.add(process)
                    await self._stop(process)

                await self._await_cleanup(asyncio.create_task(reap()))
                raise
            except OSError as error:
                raise KameError(f"cannot start Kame: {error}", stderr=str(error)) from error
            self._processes.add(process)
            if self._closed:
                await self._await_cleanup(asyncio.create_task(self._stop(process)))
                raise asyncio.CancelledError
            return process
        finally:
            if registered:
                self._requests.discard(task)

    async def _communicate(self, argv: list[str], *, cwd: str, env: Mapping[str, str] | None) -> tuple[asyncio.subprocess.Process, bytes, bytes]:
        task = asyncio.current_task()
        if task is not None:
            self._requests.add(task)
        process = None
        try:
            process = await self._start(argv, cwd=cwd, env=env)
            stdout, stderr = await process.communicate()
            return process, stdout, stderr
        except BaseException:
            if process is not None:
                await self._await_cleanup(asyncio.create_task(self._stop(process)))
            raise
        finally:
            if task is not None:
                self._requests.discard(task)
            if process is not None:
                self._forget(process)

    def _forget(self, process: asyncio.subprocess.Process) -> None:
        self._processes.discard(process)

    async def _stop(self, process: asyncio.subprocess.Process, *, drain: bool = True) -> None:
        draining = asyncio.create_task(process.communicate()) if drain else None
        if process.returncode is None:
            try:
                if os.name == "posix":
                    os.killpg(process.pid, signal.SIGTERM)
                else:
                    process.terminate()
            except ProcessLookupError:
                pass
            try:
                await asyncio.wait_for(process.wait(), timeout=0.5)
            except asyncio.TimeoutError:
                try:
                    if os.name == "posix":
                        os.killpg(process.pid, signal.SIGKILL)
                    else:
                        process.kill()
                except ProcessLookupError:
                    pass
                await process.wait()
        if draining is not None:
            await draining
        self._forget(process)

    async def _close_processes(self, current: asyncio.Task[Any] | None = None) -> None:
        requests = tuple(task for task in self._requests if task is not current)
        for task in requests:
            task.cancel()
        if requests:
            await asyncio.gather(*requests, return_exceptions=True)
        await asyncio.gather(*(self._stop(process) for process in tuple(self._processes)), return_exceptions=True)


def _grant_args(grants: Mapping[str, Iterable[str] | bool] | None) -> list[str]:
    result: list[str] = []
    for capability, value in (grants or {}).items():
        if capability not in {"read", "write", "run", "env"}:
            raise ValueError(f"unknown capability: {capability}")
        option = f"--allow-{capability}"
        if value is True:
            result.append(option)
        elif value is False or value is None:
            continue
        elif isinstance(value, str):
            result.append(f"{option}={value}")
        else:
            result.extend(f"{option}={name}" for name in value)
    return result




def _target_name(target: Any) -> Any:
    # Events name a file target `./out` however it was requested.
    return os.path.normpath(target) if isinstance(target, str) and target else target


class Kame(_ProcessOwner):
    """Owns Kame requests and programs; use with ``async with``."""

    def __init__(self, executable: str | os.PathLike[str] = "kame", *, cwd: str | os.PathLike[str] = ".", env: Mapping[str, str] | None = None, grants: Mapping[str, Iterable[str] | bool] | None = None) -> None:
        super().__init__()
        self.executable = os.fspath(executable)
        self.cwd = os.path.abspath(os.fspath(cwd))
        self.env = dict(env) if env is not None else None
        self.grants = dict(grants or {})
        self._programs: set[KameProgram] = set()
        self._closed = False

    async def __aenter__(self) -> Kame:
        self._check_open()
        return self

    async def __aexit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        await self.close()

    def _check_open(self) -> None:
        if self._closed:
            raise KameError("Kame client is closed")

    async def compile(self, source: str, *, name: str = "embedded.km", language: str | None = None) -> KameProgram:
        self._check_open()
        source_filename = os.path.basename(name) or "embedded.km"
        suffix = Path(source_filename).suffix
        run_lang = language or {
            "": "km", ".km": "km", ".kame": "km",
            ".kash": "kash", ".ksh": "kash", ".kmt": "template",
        }.get(suffix)
        if run_lang is None:
            raise ValueError(f"cannot infer Kame language from {name!r}")
        if run_lang not in {"km", "kash", "expr", "template"}:
            raise ValueError(f"unsupported Kame language {run_lang!r}")
        tempdir = tempfile.mkdtemp(prefix="kame-embed-")
        source_path = os.path.join(tempdir, source_filename)
        program = KameProgram(self, source_path, tempdir, run_lang, name)
        try:
            Path(source_path).write_text(source, encoding="utf-8")
            parse = await self._run(["do", "parse", "--json", "--lang", run_lang, source_path], grants={})
            program.ast = json.loads(parse)
        except BaseException:
            shutil.rmtree(tempdir, ignore_errors=True)
            raise
        self._programs.add(program)
        return program

    async def evaluate(self, expression: str, *, grants: Mapping[str, Iterable[str] | bool] | None = None) -> str:
        self._check_open()
        argv = ["do", "run", "--lang", "expr", "-c", expression]
        return await self._run(argv, grants=grants)

    async def _run(self, args: list[str], *, grants: Mapping[str, Iterable[str] | bool] | None = None) -> str:
        argv = [self.executable, *args[:2], *_grant_args(self.grants if grants is None else grants), *args[2:]] if args[:2] == ["do", "run"] else [self.executable, *args]
        process, stdout, stderr = await self._communicate(argv, cwd=self.cwd, env=self.env)
        if process.returncode:
            message = stderr.decode("utf-8", "replace").strip()
            if not message and args[:2] == ["do", "parse"] and "--json" in args and stdout:
                try:
                    document = json.loads(stdout)
                    records = document if isinstance(document, list) else [document]
                    message = "\n".join(f"{record['diagnostic']['code']}: {record['diagnostic']['message']}" for record in records)
                except (ValueError, KeyError, TypeError):
                    pass
            message = message or f"Kame exited with status {process.returncode}"
            raise KameError(message, returncode=process.returncode, stderr=stderr.decode("utf-8", "replace"))
        return stdout.decode("utf-8", "replace").rstrip("\n")

    async def close(self) -> None:
        if self._close_task is None:
            self._closed = True
            self._close_task = asyncio.create_task(self._close(asyncio.current_task()))
        await asyncio.shield(self._close_task)

    async def _close(self, current: asyncio.Task[Any] | None) -> None:
        await asyncio.gather(*(program.close() for program in tuple(self._programs)), return_exceptions=True)
        await self._close_processes(current)


class KameProgram(_ProcessOwner):
    def __init__(self, owner: Kame, source_path: str, tempdir: str, language: str, name: str) -> None:
        super().__init__()
        self._owner = owner
        self._source_path = source_path
        self._tempdir = tempdir
        self.language = language
        self.name = name
        self.ast: dict[str, Any] = {}
        self._closed = False
        self._watches: set[KameWatch] = set()

    def _check_open(self) -> None:
        self._owner._check_open()
        if self._closed:
            raise KameError("Kame program is closed")

    async def _run(self, args: list[str], *, grants: Mapping[str, Iterable[str] | bool] | None = None) -> str:
        self._check_open()
        argv = [self._owner.executable, *args[:2], *_grant_args(self._owner.grants if grants is None else grants), *args[2:]]
        process, stdout, stderr = await self._communicate(argv, cwd=self._owner.cwd, env=self._owner.env)
        if process.returncode:
            message = stderr.decode("utf-8", "replace").strip() or f"Kame exited with status {process.returncode}"
            raise KameError(message, returncode=process.returncode, stderr=stderr.decode("utf-8", "replace"))
        return stdout.decode("utf-8", "replace").rstrip("\n")

    async def evaluate(self, expression: str, *, grants: Mapping[str, Iterable[str] | bool] | None = None) -> str:
        self._check_open()
        if self.language != "km":
            raise KameError("expression evaluation requires a Kame program")
        return await self._run(
            ["do", "run", "--lang", "km", "-f", self._source_path, "--lang", "expr", "-c", expression],
            grants=grants,
        )

    async def build(self, targets: str | Iterable[str], *, grants: Mapping[str, Iterable[str] | bool] | None = None, jobs: int | None = None) -> dict[str, Any]:
        self._check_open()
        selected = [targets] if isinstance(targets, str) else list(targets)
        args = ["do", "run"]
        if jobs is not None:
            args.extend(["--jobs", str(jobs)])
        args.extend(["--json", "--lang", self.language, "-f", self._source_path])
        if self.language == "km":
            args.extend(f"--entry={target}" for target in selected)
        else:
            args.extend(selected)
        output = await self._run(args, grants=grants)
        events = [json.loads(line) for line in output.splitlines() if line.strip()]
        results = [{"target": target, "value": next((event.get("value") for event in reversed(events) if _target_name(event.get("target")) == _target_name(target) and "value" in event), None)} for target in selected]
        return {"results": results, "events": events}

    async def watch(self, targets: str | Iterable[str], *, grants: Mapping[str, Iterable[str] | bool] | None = None, jobs: int | None = None, debounce_ms: int | None = None, cancel_on_change: bool = False) -> KameWatch:
        self._check_open()
        if self.language != "km":
            raise KameError("watch requires a Kame program")
        selected = [targets] if isinstance(targets, str) else list(targets)
        args = ["--jobs", str(jobs)] if jobs is not None else []
        args.append(f"--watch={debounce_ms}" if debounce_ms is not None else "--watch")
        if cancel_on_change:
            args.append("--cancel")
        args.extend(["--json", "-f", self._source_path, *selected])
        argv = [self._owner.executable, *_grant_args(self._owner.grants if grants is None else grants), *args]
        process = await self._start(argv, cwd=self._owner.cwd, env=self._owner.env)
        watch = KameWatch(self, process)
        self._watches.add(watch)
        return watch

    async def close(self) -> None:
        if self._close_task is None:
            self._closed = True
            self._close_task = asyncio.create_task(self._close(asyncio.current_task()))
        await asyncio.shield(self._close_task)

    async def _close(self, current: asyncio.Task[Any] | None) -> None:
        await asyncio.gather(*(watch.close() for watch in tuple(self._watches)), return_exceptions=True)
        await self._close_processes(current)
        shutil.rmtree(self._tempdir, ignore_errors=True)
        self._owner._programs.discard(self)


class KameWatch(AsyncIterator[dict[str, Any]]):
    def __init__(self, program: KameProgram, process: asyncio.subprocess.Process) -> None:
        self._program = program
        self._process = process
        self._closed = False
        self._reader_task: asyncio.Task[Any] | None = None
        self._close_task: asyncio.Task[Any] | None = None
        self._stderr = bytearray()
        self._stderr_task = asyncio.create_task(self._drain_stderr())

    async def _drain_stderr(self) -> None:
        if self._process.stderr is not None:
            while chunk := await self._process.stderr.read(65536):
                self._stderr.extend(chunk)
                del self._stderr[:-65536]

    def __aiter__(self) -> KameWatch:
        return self

    async def __anext__(self) -> dict[str, Any]:
        if self._closed or self._process.stdout is None:
            raise StopAsyncIteration
        self._reader_task = asyncio.current_task()
        try:
            line = await self._process.stdout.readline()
            if not line:
                await asyncio.shield(self._stderr_task)
                stderr = bytes(self._stderr)
                status = await self._process.wait()
                await self.close()
                if status:
                    raise KameError(stderr.decode("utf-8", "replace").strip() or f"Kame watch exited with status {status}", returncode=status)
                raise StopAsyncIteration
            return json.loads(line)
        except asyncio.CancelledError:
            if not self._closed:
                await self.close()
            raise
        finally:
            self._reader_task = None

    async def close(self) -> None:
        if self._close_task is None:
            self._closed = True
            reader = self._reader_task
            if reader is asyncio.current_task():
                reader = None
            self._close_task = asyncio.create_task(self._close(reader))
        await asyncio.shield(self._close_task)

    async def _close(self, reader: asyncio.Task[Any] | None) -> None:
        if reader is not None:
            reader.cancel()
            await asyncio.gather(reader, return_exceptions=True)
        # The stderr reader remains active while termination drains stdout.
        await asyncio.gather(self._program._stop(self._process, drain=False), self._process.stdout.read() if self._process.stdout else asyncio.sleep(0), self._stderr_task)
        self._program._watches.discard(self)


__all__ = ["Kame", "KameProgram", "KameWatch", "KameError"]
