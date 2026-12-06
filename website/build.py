"""Build the landing page, WebAssembly demo and Sphinx manual into website/dist."""

from pathlib import Path
import os
import shutil
import subprocess
import sys

site = Path(__file__).resolve().parent
output = site / "dist"
output.mkdir(exist_ok=True)
shutil.copy2(site.parent / "LICENSE", output / "license.txt")
shutil.copytree(site / "assets", output / "assets", dirs_exist_ok=True)
shutil.copy2(site.parent / "webui/static/style.css", output / "assets/webui.css")
for name in ("index.html", "site.css", "screens.js"):
    shutil.copy2(site / name, output / name)

demo = output / "demo"
shutil.copytree(site / "demo", demo, dirs_exist_ok=True)
shutil.copy2(site.parent / "webui/static/legal.txt", demo / "license.txt")
go_root = Path(subprocess.check_output(["go", "env", "GOROOT"], cwd=site.parent, text=True).strip())
# Go 1.24 moved the JS runtime from misc/wasm to lib/wasm.
runtime = go_root / "lib/wasm/wasm_exec.js"
if not runtime.is_file():
    runtime = go_root / "misc/wasm/wasm_exec.js"
shutil.copy2(runtime, demo / "wasm_exec.js")
go_license = go_root / "LICENSE"
if not go_license.is_file():  # Homebrew puts the license next to libexec.
    go_license = go_root.parent / "LICENSE"
shutil.copy2(go_license, demo / "go-license.txt")
subprocess.run(
    ["go", "build", "-trimpath", "-ldflags=-s -w", "-o", str(demo / "yotaflash.wasm"),
     "./cmd/yotaflash-demo"],
    cwd=site.parent, env={**os.environ, "GOOS": "js", "GOARCH": "wasm", "CGO_ENABLED": "0"},
    check=True,
)

subprocess.run(
    [
        sys.executable, "-m", "sphinx", "-W", "--keep-going",
        "-b", "html", "-d", str(site / ".build/doctrees"), str(site / "manual"),
        str(output / "docs"),
    ],
    check=True,
)
