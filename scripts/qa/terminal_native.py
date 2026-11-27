"""Capture only temporary Openwe windows in macOS Terminal."""
import os
from pathlib import Path
import shlex
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
OUTPUT = Path(os.environ.get("OPENWE_QA_OUTPUT", ROOT / "artifacts/qa/terminal"))
OPEN = """
on run argv
    tell application "Terminal"
        set t to do script ""
        set w to front window
        set current settings of t to settings set "Pro"
        set custom title of t to "Openwe QA"
        set number of columns of t to (item 2 of argv as integer)
        set number of rows of t to (item 4 of argv as integer)
        set font size of t to 12
        if item 3 of argv is "light" then
            set background color of t to {65000, 65000, 65000}
            set normal text color of t to {10100, 10900, 13000}
            set bold text color of t to {10100, 10900, 13000}
        end if
        do script (item 1 of argv) in t
        activate
        return id of w
    end tell
end run
"""
CLOSE = """
on run argv
    tell application "Terminal"
        if exists window id (item 1 of argv as integer) then close window id (item 1 of argv as integer)
    end tell
end run
"""


def apple(source, *args):
    return subprocess.check_output(
        ["/usr/bin/osascript", "-e", source, *args], text=True, timeout=9,
    ).strip()


def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="openwe-native-qa-") as temporary:
        binary = Path(temporary) / "visual"
        go = ROOT / ".tools/go/bin/go"
        env = {**os.environ}
        if go.exists():
            env.setdefault("GOCACHE", str(Path.home() / "Library/Caches/egg/go-build"))
            env.setdefault("GOMODCACHE", str(Path.home() / "Library/Caches/egg/go-mod"))
        subprocess.run([str(go) if go.exists() else "go", "test", "-c", "-o", binary, "./internal/ui"], cwd=ROOT, env=env, check=True)
        cases = [(state, state, "main") for state in
                 ("connected", "disconnected", "preparing", "connecting", "disconnecting", "error")]
        cases += [(screen, "connected", screen) for screen in ("menu", "menu-next", "logs", "logs-selection", "rules", "rule-error", "puff")]
        cases += [("failed-menu", "error", "menu"), ("waiting-vpn", "waiting-vpn", "main")]
        cases += [(screen, "connected", screen) for screen in
                  ("profiles", "profile-import", "profile-multi", "profile-error",
                   "profile-preflight", "profile-connecting", "profile-connected", "profile-rollback", "profile-failed",
                   "update", "update-notice", "update-manual", "update-background-error")]
        cases += [("update-confirm", "disconnected", "update-confirm")]
        grid = os.environ.get("OPENWE_QA_GRID", "")
        dimensions = [tuple(map(int, size.split("x"))) for size in grid.split(",")] if grid else [(72, 20), (40, 20)]
        only = set(filter(None, os.environ.get("OPENWE_QA_CASES", "").split(",")))
        for theme in ("dark", "light"):
            for width, height in dimensions:
                for name, state, screen in cases:
                    if only and name not in only:
                        continue
                    command = shlex.join([
                        "/usr/bin/env", "-u", "NO_COLOR", f"HOME={temporary}",
                        f"OPENWE_QA_TUI_STATE={state}", f"OPENWE_QA_THEME={theme}",
                        f"OPENWE_QA_TUI_SCREEN={screen}", str(binary), "-test.run=^TestVisualFixture$",
                    ])
                    window = apple(OPEN, f"clear; {command}", str(width), theme, str(height))
                    opened = time.monotonic()
                    try:
                        time.sleep(1.1)
                        size = f"{width}x{height}" if grid else width
                        image = OUTPUT / f"macos-{theme}-{size}-{name}.png"
                        subprocess.run(["/usr/sbin/screencapture", "-xo", "-l", window, image], check=True, timeout=7)
                        print(image, flush=True)
                    finally:
                        time.sleep(max(0, 2.45 - (time.monotonic() - opened)))
                        apple(CLOSE, window)


if __name__ == "__main__":
    main()
