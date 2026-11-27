"""Send real macOS event-stream wheel and continuous events to QA Terminal windows."""
import os
from pathlib import Path
import re
import shlex
import subprocess
import tempfile
import time

from terminal_native import ROOT, OPEN, CLOSE, apple

OUTPUT = Path(os.environ.get("OPENWE_QA_OUTPUT", ROOT / "artifacts/qa/wheel"))
RUN = OPEN.replace("return id of w", "set b to bounds of w\n        return {id of w} & b")


def snapshot(window, path):
    subprocess.run(["/usr/sbin/screencapture", "-xo", "-l", window, path], check=True, timeout=7)


def main():
    OUTPUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="openwe-wheel-qa-") as tmp:
        binary, driver = Path(tmp) / "visual", Path(tmp) / "send-wheel"
        go = ROOT / ".tools/go/bin/go"
        subprocess.run([str(go) if go.exists() else "go", "test", "-c", "-o", binary, "./internal/ui"], cwd=ROOT, check=True)
        subprocess.run(["/usr/bin/swiftc", ROOT / "scripts/qa/terminal_wheel.swift", "-o", driver], check=True)
        for screen in ("logs", "rules", "puff"):
            for unit in ("line", "pixel"):
                key = f"{screen}-{unit}"
                marker = Path(tmp) / key
                command = shlex.join([
                    "/usr/bin/env", "-u", "NO_COLOR", f"HOME={tmp}", "OPENWE_QA_TUI_STATE=connected",
                    f"OPENWE_QA_TUI_SCREEN={screen}", f"OPENWE_QA_WHEEL={marker}",
                    str(binary), "-test.run=^TestVisualFixture$",
                ])
                result = apple(RUN, f"clear; {command}", "72", "dark", "24")
                window, left, top, right, bottom = re.findall(r"-?\d+", result)
                start = time.monotonic()
                try:
                    time.sleep(.7)
                    snapshot(window, OUTPUT / f"{key}-before.png")
                    x = int(left) + (24 if screen == "rules" and unit == "line" else (int(right)-int(left)) // 2)
                    y = int(top) + round(.64 * (int(bottom)-int(top)))
                    subprocess.run([driver, unit, str(x), str(y)], check=True)
                    snapshot(window, OUTPUT / f"{key}-after.png")
                finally:
                    time.sleep(max(0, 4.8 - (time.monotonic() - start)))
                    apple(CLOSE, window)
                outcome = marker.read_text().strip()
                (OUTPUT / f"{key}.txt").write_text(outcome + "\n")
                print(f"{key}: {outcome}", flush=True)


if __name__ == "__main__":
    main()
