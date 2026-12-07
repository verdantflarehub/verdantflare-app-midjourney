"""Real window gate. Does not log into or submit requests to Midjourney.

This checks Camoufox/X11 only; gomoufox sidecar isolation must additionally be
verified before T3.1 can pass S1.
"""
import os
import pathlib
import subprocess
import tempfile
import time

from camoufox.sync_api import Camoufox


def launch(root, account):
    cls = "mj-" + account
    return Camoufox(
        headless=False,
        persistent_context=True,
        user_data_dir=str(root / account),
        args=["--class", cls, "--name", cls],
        executable_path=str(pathlib.Path(os.environ["GOMOUFOX_CAMOUFOX_PATH"]) / "camoufox-bin"),
        window=(1600, 900),
    )


def focus(account, count=1):
    result = subprocess.run(
        ["/opt/midjourney/runtime/desktop-focus.sh", account],
        check=True, capture_output=True, text=True, timeout=15,
    )
    assert result.stdout.strip() == f"focused mj-{account} windows={count}"


with tempfile.TemporaryDirectory() as directory:
    root = pathlib.Path(directory)
    with launch(root, "acct_00000001") as b:
        bpage = b.new_page()
        started = time.monotonic()
        for _ in range(3):
            with launch(root, "default") as a:
                apage = a.new_page()
                assert apage.evaluate("1+1") == 2
                focus("default")
                focus("acct_00000001")
                assert bpage.evaluate("1+1") == 2
        while time.monotonic() - started < 60:
            assert bpage.evaluate("1+1") == 2
            time.sleep(1)
        missing = subprocess.run(["/opt/midjourney/runtime/desktop-focus.sh", "default"], check=False)
        assert missing.returncode == 3
print("Camoufox dual-window checks passed; gomoufox isolation is a separate gate")
