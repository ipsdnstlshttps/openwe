"""Exercise packaged Openwe releases in temporary homes without launchd changes."""
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile


def run(installer, home, helper, succeeded=True, extra_path=None):
    env = {**os.environ, "HOME": str(home), "QA_HELPER": str(helper)}
    env["PATH"] = os.pathsep.join(filter(None, [
        str(extra_path) if extra_path else "", str(home / ".local/bin"), "/usr/bin", "/bin",
    ]))
    result = subprocess.run(
        ["/bin/sh", installer, *(["--no-login-startup"] if b"--configure-install" in Path(installer).read_bytes() else [])], env=env, check=False, text=True, capture_output=True,
    )
    if (result.returncode == 0) != succeeded:
        raise RuntimeError(result.stdout + result.stderr)
    return result.stdout + result.stderr


def isolated_copy(source, target, binary):
    data = source.read_bytes()
    invocation = f'"$stage/{binary}" --install-helper --core "$stage/xray"'.encode()
    replacement = f'"$QA_HELPER" "$stage/{binary}" "$stage/xray"'.encode()
    if data.count(invocation) == 1:
        target.write_bytes(data.replace(invocation, replacement))
        return
    marker = b"\n__OPENWE_PAYLOAD__\n"
    header, payload = data.split(marker, 1)
    output = io.BytesIO()
    with tarfile.open(fileobj=io.BytesIO(base64.b64decode(payload)), mode="r:gz") as bundle:
        bundle.getmember("install-bundle.sh")
        with tarfile.open(fileobj=output, mode="w:gz") as modified:
            for entry in bundle:
                member = bundle.extractfile(entry).read()
                if entry.name == "install-bundle.sh":
                    if member.count(invocation) != 1:
                        raise ValueError(f"missing helper invocation in {source}")
                    member = member.replace(invocation, replacement)
                    entry.size = len(member)
                modified.addfile(entry, io.BytesIO(member))
    checksum = hashlib.sha256(output.getvalue()).hexdigest().encode()
    header = re.sub(rb"(?m)^payload_sha256=[0-9a-f]+$", b"payload_sha256=" + checksum, header)
    target.write_bytes(header + marker + base64.encodebytes(output.getvalue()))


def assert_cli(home, name):
    executable = home / ".local/bin" / name
    env = {**os.environ, "HOME": str(home)}
    version = subprocess.check_output([executable, "--version"], env=env, text=True)
    assert version.startswith("Openwe "), version
    result = subprocess.run([executable, "--demo"], input="/help\n/exit\n",
                            env=env, capture_output=True, text=True, check=True)
    assert "О приложении" in result.stdout and "Xray" in result.stdout, result.stdout


def main():
    candidate, previous = map(Path, sys.argv[1:])
    with tempfile.TemporaryDirectory(prefix="openwe-installer-qa-") as staging:
        temp = Path(staging)
        helper = temp / "helper"
        helper.write_text('#!/bin/sh\nset -eu\n"$1" --version\n"$2" version\n')
        helper.chmod(0o700)
        refused = temp / "refused"
        refused.write_text("#!/bin/sh\nexit 64\n")
        refused.chmod(0o700)
        current_copy, old_copy = temp / "current.sh", temp / "previous.sh"
        isolated_copy(candidate, current_copy, "openwe")
        isolated_copy(previous, old_copy, "egg")

        clean = temp / "clean"
        clean.mkdir()
        run(current_copy, clean, helper)
        assert_cli(clean, "ow")
        assert_cli(clean, "openwe")
        prefs = clean / "Library/Application Support/egg/settings.json"
        assert json.loads(prefs.read_text())["autorun"] is True
        assert not (clean / "Library/LaunchAgents/com.openwe.login.plist").exists()
        run(current_copy, clean, helper)
        assert_cli(clean, "ow")

        home = temp / "upgrade"
        home.mkdir()
        app = home / "Library/Application Support/egg"
        local = home / ".local/bin"
        old_link = local / "egg"
        run(old_copy, home, helper)
        original = hashlib.sha256(old_link.read_bytes()).hexdigest()
        fixtures = {
            "profile.json": b'{"fixture":"existing profile"}',
            "warp-registration.json": b'{"fixture":"existing registration"}',
            "settings.json": b'{"autorun":false}',
            "routes.txt": b"domain:example.org\n",
        }
        for name, data in fixtures.items():
            (app / name).write_bytes(data)
        run(current_copy, home, refused, succeeded=False)
        assert hashlib.sha256(old_link.read_bytes()).hexdigest() == original
        run(current_copy, home, helper)
        assert not old_link.is_symlink()
        assert_cli(home, "openwe")
        assert_cli(home, "ow")
        assert all((app / name).read_bytes() == data for name, data in fixtures.items())

        # Both a command on PATH and an existing local regular file are foreign.
        foreign = temp / "foreign"
        foreign.mkdir()
        (foreign / "ow").write_bytes(b"#!/bin/sh\necho foreign\n")
        (foreign / "ow").chmod(0o700)
        (local / "ow").unlink()
        message = run(current_copy, home, helper, extra_path=foreign)
        assert "Имя ow уже занято" in message and not (local / "ow").exists()
        foreign_local = local / "ow"
        foreign_local.write_bytes(b"local user file")
        message = run(current_copy, home, helper)
        assert "Имя ow уже занято" in message and foreign_local.read_bytes() == b"local user file"
        assert_cli(home, "openwe")

        (foreign / "openwe").write_bytes(b"#!/bin/sh\nexit 0\n")
        (foreign / "openwe").chmod(0o700)
        assert "Имя openwe уже занято" in run(current_copy, home, helper, False, foreign)
        assert_cli(home, "openwe")
        run(old_copy, home, helper)
        assert hashlib.sha256(old_link.read_bytes()).hexdigest() == original
        assert all((app / name).read_bytes() == data for name, data in fixtures.items())
    print("Installer: clean install, both commands, upgrade, refusal, conflicts, profile integrity and rollback passed")


if __name__ == "__main__":
    main()
