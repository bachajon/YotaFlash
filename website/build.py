"""Build the static landing page and searchable Sphinx manual into website/dist."""

from pathlib import Path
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

subprocess.run(
    [
        sys.executable, "-m", "sphinx", "-W", "--keep-going",
        "-b", "html", "-d", str(site / ".build/doctrees"), str(site / "manual"),
        str(output / "docs"),
    ],
    check=True,
)
