"""Run the actual TUI on a PTY, exercising profiles with no network or mouse."""
import fcntl
import json
import os
from pathlib import Path
import pty
import select
import struct
import tempfile
import termios
import time

ROOT = Path(__file__).resolve().parents[2]
XRAY = Path(os.environ.get("OPENWE_XRAY", Path.home() / "Library/Application Support/egg/bin/xray"))
BINARY = str(ROOT / "bin/openwe")

with tempfile.TemporaryDirectory(prefix="openwe-profiles-qa-") as home:
    pid, fd = pty.fork()
    if not pid:
        env = {**os.environ, "HOME": home, "TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal", "COLORTERM": "truecolor"}
        env.pop("NO_COLOR", None)
        os.execve(BINARY, [BINARY, "--mode", "proxy", "--profile", "", "--core", str(XRAY)], env)
    pending = b""

    def expect(text):
        global pending
        search = text.encode()
        end = time.monotonic() + 6
        while search not in pending and time.monotonic() < end:
            if not select.select([fd], [], [], 0.15)[0]:
                continue
            data = os.read(fd, 1 << 16)
            if b"\x1b]11;?" in data:
                os.write(fd, b"\x1b]11;rgb:1e1e/1e1e/1e1e\x1b\\\x1b[1;1R")
            pending += data
        index = pending.find(search)
        if index < 0:
            raise AssertionError((text, pending[-1800:]))
        seen, pending = pending[:index + len(search)], pending[index + len(search):]
        return seen

    def input_bytes(value):
        os.write(fd, value)
        time.sleep(0.13)

    def command(value):
        input_bytes(value.encode())
        input_bytes(b"\r")

    def paste(value):
        input_bytes(b"\x1b[200~" + value.encode() + b"\x1b[201~")

    def window(height, width):
        fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", height, width, 0, 0))

    try:
        window(23, 84)
        expect("Введите /")
        command("/profiles")
        expect("Встроенный")
        input_bytes(b"\x1b[B")
        input_bytes(b"\r")
        expect("Вставьте ссылку VLESS или JSON")
        fixture = "vless://00000000-0000-4000-8000-000000000001@synthetic.example:443?type=tcp&security=tls#Keyboard%20Fixture"
        paste(fixture)
        expect("synthetic.example")
        input_bytes(b"\r")
        seen = expect("Добавлено профилей: 1")
        assert b"synthetic.example" not in seen and b"00000000-0000" not in seen
        input_bytes(b"\x7f")
        expect("Профиль удалён")
        input_bytes(b"a")
        expect("Вставьте ссылку VLESS")
        paste(fixture)
        input_bytes(b"\r")
        expect("Добавлено профилей: 1")
        input_bytes(b"r")
        expect("Переименование")
        input_bytes(b"\x15")
        paste("Переименованный профиль")
        input_bytes(b"\r")
        expect("Название сохранено")
        input_bytes(b"\r")
        # The profile screen displays latency instead of textual selection.
        catalog_path = Path(home) / "Library/Application Support/egg/profiles.json"
        catalog = json.loads(catalog_path.read_text())
        assert catalog["profiles"][catalog["selected"]]["name"] == "Переименованный профиль"
        window(8, 24)
        expect("Профили")
        input_bytes(b"\x1b")
        expect("Введите /")
        window(23, 84)
        command("/update")
        expect("Текущая версия:")
        expect("Канал обновлений недоступен")
        input_bytes(b"\x1b")
        command("/exit")
        deadline = time.monotonic() + 6
        while time.monotonic() < deadline:
            done, status = os.waitpid(pid, os.WNOHANG)
            if done:
                assert status == 0
                break
            try:
                if select.select([fd], [], [], 0.15)[0]:
                    pending += os.read(fd, 1 << 16)
            except OSError:
                time.sleep(0.05)
        else:
            os.kill(pid, 15)
            raise AssertionError(("process did not exit", pending[-2500:]))
        print("PTY: actual Openwe, bracketed paste, visible import, immediate deletion, rename, selection, resize, /update, /exit")
    finally:
        os.close(fd)
