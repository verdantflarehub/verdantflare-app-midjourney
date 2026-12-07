"""Real window gate. Does not log into or submit requests to Midjourney.

This checks Camoufox/X11 only; gomoufox sidecar isolation must additionally be
verified before T3.1 can pass S1.
"""
import asyncio
import os
import pathlib
import subprocess
import tempfile
import time

from camoufox.async_api import AsyncCamoufox


def launch(root, account):
    cls = "mj-" + account
    return AsyncCamoufox(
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
        check=False, capture_output=True, text=True, timeout=15,
    )
    if result.returncode != 0:
        wl = subprocess.run(["wmctrl", "-lx"], check=False, capture_output=True, text=True)
        print("DEBUG wmctrl -lx:\n" + wl.stdout + wl.stderr, flush=True)
        for line in wl.stdout.splitlines():
            wid = line.split()[0]
            xp = subprocess.run(["xprop", "-id", wid, "WM_CLASS"], check=False, capture_output=True, text=True)
            print(f"DEBUG xprop {wid}: {xp.stdout.strip()}", flush=True)
        raise AssertionError(f"desktop-focus.sh {account} failed rc={result.returncode} out={result.stdout!r} err={result.stderr!r}")
    assert result.stdout.strip() == f"focused mj-{account} windows={count}"


async def main():
    with tempfile.TemporaryDirectory() as directory:
        root = pathlib.Path(directory)
        async with launch(root, "acct_00000001") as b:
            bpage = b.pages[0] if b.pages else await b.new_page()
            started = time.monotonic()
            for _ in range(3):
                async with launch(root, "default") as a:
                    apage = a.pages[0] if a.pages else await a.new_page()
                    assert await apage.evaluate("1+1") == 2
                    focus("default")
                    focus("acct_00000001")
                    assert await bpage.evaluate("1+1") == 2
            while time.monotonic() - started < 60:
                assert await bpage.evaluate("1+1") == 2
                await asyncio.sleep(1)
            missing = subprocess.run(["/opt/midjourney/runtime/desktop-focus.sh", "default"], check=False)
            assert missing.returncode == 3
    print("Camoufox dual-window checks passed; gomoufox isolation is a separate gate")


if __name__ == "__main__":
    asyncio.run(main())
