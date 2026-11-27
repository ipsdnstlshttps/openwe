"""Verify that the installed CLI adopts an already active Openwe tunnel.

This check only attaches to an existing Openwe session. It never sends connect,
disconnect, install, or uninstall requests to the system helper.
"""
import errno
import fcntl
import hashlib
import json
import os
from pathlib import Path
import pty
import select
import signal
import socket
import struct
import termios
import time

CONTROL = "/private/var/run/com.egg.network/control.sock"
APP = Path.home() / "Library/Application Support/egg"
HELPER = Path("/Library/PrivilegedHelperTools/com.egg.network/egg-helper")
PROFILE_FILES = ("profile.json", "profiles.json", "generated-xray.json", "warp-registration.json")


def snapshot():
    request = json.dumps({"version": 2, "operation": "status"}).encode()
    with socket.socket(socket.AF_UNIX) as connection:
        connection.settimeout(3)
        connection.connect(CONTROL)
        connection.sendall(struct.pack(">I", len(request)) + request)
        with connection.makefile("rb") as stream:
            length = struct.unpack(">I", stream.read(4))[0]
            if length == 0 or length > 65536:
                raise RuntimeError("Некорректный размер ответа помощника")
            reply = json.loads(stream.read(length))
    if reply.get("Version") != 2 or reply.get("Error"):
        raise RuntimeError("Помощник не подтвердил состояние")
    return reply["Snapshot"]


def digests():
    return {
        name: hashlib.sha256((APP / name).read_bytes()).hexdigest()
        for name in PROFILE_FILES if (APP / name).is_file()
    }


def run_cli(executable):
    pid, fd = pty.fork()
    if pid == 0:
        os.execv(executable, [str(executable)])
    output = bytearray()
    answered_probe = False
    try:
        fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 24, 80, 0, 0))
        deadline = time.monotonic() + 12
        while time.monotonic() < deadline:
            if not select.select([fd], [], [], 0.15)[0]:
                continue
            try:
                output.extend(os.read(fd, 65536))
            except OSError as error:
                if error.errno != errno.EIO:
                    raise
                break
            if not answered_probe and b"]11;?" in output:
                answered_probe = True
                os.write(fd, b"\x1b]11;rgb:1e1e/1e1e/1e1e\x1b\\\x1b[1;1R")
            if b"openwe" in output and b"connected" in output:
                break
        if b"openwe" not in output or b"connected" not in output or b"disconnected" in output:
            raise RuntimeError("Интерфейс не подтвердил подключение Openwe")
        if b"processing" in output or "Подготовка локального профиля".encode() in output:
            raise RuntimeError("Интерфейс начал подготовку профиля")
    finally:
        try:
            os.write(fd, b"\x03")
            deadline = time.monotonic() + 4
            while time.monotonic() < deadline:
                child, status = os.waitpid(pid, os.WNOHANG)
                if child == pid:
                    if status:
                        raise RuntimeError("Openwe закрылся с ошибкой")
                    break
                time.sleep(0.05)
            else:
                os.kill(pid, signal.SIGTERM)
                os.waitpid(pid, 0)
                raise RuntimeError("Openwe не закрылся штатно после Ctrl+C")
        finally:
            os.close(fd)


def main():
    before = snapshot()
    endpoint = before.get("Endpoint")
    if before.get("State") != "connected" or not endpoint:
        raise SystemExit("Проверка отложена: у Openwe нет активного туннеля.")
    executable = APP / "bin/openwe"
    if executable.read_bytes() != HELPER.read_bytes():
        raise SystemExit("Проверка отложена: версии Openwe и системного помощника различаются.")
    profile = digests()
    run_cli(executable)
    after = snapshot()
    if after.get("State") != "connected" or after.get("Endpoint") != endpoint:
        raise RuntimeError("Туннель изменился после закрытия интерфейса")
    if digests() != profile:
        raise RuntimeError("После повторного запуска изменились файлы профиля или регистрации")
    print("Openwe подхватил активный туннель, сохранил сессию после выхода и не изменил профиль.")


if __name__ == "__main__":
    main()
