"""Read the Docs configuration shared by the hosted and local manual."""

from pathlib import Path
import os
import shutil

project = "YotaFlash"
release = "0.0.5"
html_title = "YotaFlash documentation"
html_theme = "sphinx_rtd_theme"
html_theme_options = {"navigation_depth": 2, "titles_only": False}
html_static_path = ["_static"]
html_css_files = ["webui.css", "guide.css"]
html_copy_source = False
html_show_sourcelink = False
html_show_copyright = False
html_use_index = False
html_show_sphinx = False
html_context = {"display_github": False}
exclude_patterns = []
project_url = "https://github.com/bachajon/YotaFlash" if os.getenv("READTHEDOCS") == "True" else "../index.html"
rst_epilog = f"\n.. _Project home: {project_url}\n"


def copy_webui_css(app, exception):
    """Load the actual app theme without publishing the rest of its assets."""
    if exception is None and app.builder.format == "html":
        source = Path(__file__).resolve().parents[2] / "webui/static/style.css"
        shutil.copy2(source, Path(app.outdir) / "_static/webui.css")


def setup(app):
    app.connect("build-finished", copy_webui_css)
