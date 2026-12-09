"""Build the landing page, WebAssembly demo and Sphinx manual into website/dist."""

from pathlib import Path
import gzip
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
for name in ("index.html", "site.css", "screens.js", "workflows.js"):
    shutil.copy2(site / name, output / name)

demo = output / "demo"
shutil.copytree(site / "demo", demo, dirs_exist_ok=True)
static = site.parent / "webui/static"
shutil.copytree(static, demo / "static", dirs_exist_ok=True)
# Use the desktop document and its actual scripts. Start those scripts in
# order once the in-tab HTTP backend is ready and its token is available.
page = (static / "index.html").read_text().replace('"/static/', '"static/')
page = page.replace('<script src=', '<script type="application/x-yotaflash" data-app-src=')
(demo / "index.html").write_text(page.replace("</body>", '<script src="start.js"></script>\n</body>'))
(demo / "static/index.html").unlink()

runtime_dir = site / "browser-runtime"
subprocess.run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], cwd=runtime_dir, check=True)
library = runtime_dir / "node_modules/@wasmer/wasmfs"
shutil.copy2(library / "lib/index.iife.js", demo / "wasmfs.js")
notice = [(static / "legal.txt").read_text(), "Go runtime license: ../go-license.txt"]
for name in ("@wasmer/wasmfs", "memfs"):
    notice.extend([name, (runtime_dir / "node_modules" / name / "LICENSE").read_text()])
(demo / "static/legal.txt").write_text("\n\n".join(notice))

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

wasm = demo / "yotaflash.wasm"
(demo / "yotaflash.wasm.gz").write_bytes(gzip.compress(wasm.read_bytes(), compresslevel=6, mtime=0))

subprocess.run(
    [
        sys.executable, "-m", "sphinx", "-W", "--keep-going",
        "-b", "html", "-d", str(site / ".build/doctrees"), str(site / "manual"),
        str(output / "docs"),
    ],
    check=True,
)
