"""Check the common bundle installer in a temporary home without elevation."""
import errno
import os
from pathlib import Path
import pty
import select
import signal
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
RUNNER = ROOT / "packaging/macos/install-bundle.sh"


def setup(bundle, stamp):
    bundle.mkdir()
    cli = bundle / "openwe"
    cli.write_text(f"""#!/bin/sh
case "$1" in
  --install-helper) test "${{QA_DENY:-no}}" = no ;;
  --configure-install) exit 0 ;;
  --version) printf '%s\\n' '{stamp}' ;;
  '') test ! -e "$HOME/Library/Application Support/egg/bin/.install-lock" || exit 3
      test -t 0 && printf '%s\\n' 'interactive Openwe' ;;
  *) exit 2 ;;
esac
""")
    cli.chmod(0o700)
    (bundle / "xray").write_text("xray-"+stamp)


def run_in_terminal(bundle, env, option=""):
    pid, fd = pty.fork()
    if pid == 0:
        os.execve("/bin/sh", ["/bin/sh", str(RUNNER), str(bundle), option], env)
    output = bytearray()
    deadline = time.monotonic() + 15
    try:
        while True:
            remaining = deadline - time.monotonic()
            if remaining <= 0 or not select.select([fd], [], [], remaining)[0]:
                os.kill(pid, signal.SIGKILL)
                raise TimeoutError("interactive installer did not finish")
            try:
                chunk = os.read(fd, 8192)
            except OSError as err:
                if err.errno != errno.EIO:
                    raise
                break
            if not chunk:
                break
            output.extend(chunk)
    finally:
        os.close(fd)
        _, status = os.waitpid(pid, 0)
    assert os.waitstatus_to_exitcode(status) == 0, output
    return bytes(output)


with tempfile.TemporaryDirectory(prefix="openwe-bundle-qa-") as temporary:
    path = Path(temporary)
    home = path / "home"
    home.mkdir()
    previous, updated = path/"previous", path/"updated"
    setup(previous, "previous")
    setup(updated, "updated")
    commands = home/".local/bin"
    data = home/"Library/Application Support/egg"
    executable = commands/"openwe"
    xray = data/"bin/xray"
    env = {**os.environ, "HOME": str(home), "PATH": f"{commands}:/usr/bin:/bin"}

    def run(bundle, deny=False, pass_ok=True):
        result = subprocess.run(["/bin/sh",RUNNER,bundle,"--update"],
                                env={**env,"QA_DENY":"yes" if deny else "no"}, capture_output=True)
        assert (result.returncode == 0) == pass_ok, result.stdout + result.stderr

    run(previous, deny=True, pass_ok=False)
    assert not executable.exists() and not xray.exists()
    run(previous)
    (data/"profiles.json").write_text("synthetic profiles")
    (data/"settings.json").write_text("synthetic settings")
    run(updated, deny=True, pass_ok=False)
    assert subprocess.check_output([executable,"--version"]).strip() == b"previous"
    assert xray.read_text() == "xray-previous"
    run(updated)
    auto_start = {**env, "OPENWE_INSTALL_AUTO_START": "1"}
    assert b"interactive Openwe" in run_in_terminal(updated, auto_start)
    assert b"interactive Openwe" not in run_in_terminal(updated, auto_start, "--update")
    assert b"interactive Openwe" not in run_in_terminal(updated, {**auto_start, "OPENWE_INSTALL_NO_START": "1"})
    assert subprocess.check_output([executable,"--version"]).strip() == b"updated"
    assert xray.read_text() == "xray-updated"
    assert (data/"profiles.json").read_text() == "synthetic profiles"
    assert (data/"settings.json").read_text() == "synthetic settings"
    run(updated)
    short = commands/"ow"
    short.unlink()
    short.write_text("foreign command")
    short.chmod(0o755)
    run(updated)
    assert short.read_text() == "foreign command"
    executable.unlink()
    executable.write_text("foreign openwe")
    executable.chmod(0o755)
    run(updated,pass_ok=False)
    assert executable.read_text() == "foreign openwe"

print("Install bundle: first install, denied authorization, rolled-back upgrade, repeated install, retained profile and command conflicts")
