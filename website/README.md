# YotaFlash website

GitHub Pages serves [yotaflash.io](https://yotaflash.io/) and its
[user guide](https://yotaflash.io/docs/). Changes to the website or the app
stylesheet on `main` rebuild and publish `website/dist/` through the
Publish YotaFlash website workflow.

From the repository root, build the landing page, the browser demo and the
Sphinx user guide with Go 1.23 or newer, Node.js with npm, and Python 3.12 or newer.

```sh
python3 -m venv website/.build/venv
website/.build/venv/bin/python -m pip install -r website/requirements.txt
website/.build/venv/bin/python website/build.py
python3 -m http.server 8000 --bind 127.0.0.1 --directory website/dist
```

The served site is in `website/dist/`. Open `/demo/` to try the virtual ECU.
The demo uses the desktop HTML, JavaScript, editor and Go HTTP handlers. A
scoped service worker routes API requests to a virtual ECU and filesystem in
each tab. Use HTTPS or localhost so the browser can run the service worker. The build copies the application’s
compiled CSS from `webui/static/style.css` for both the landing page and the
manual. Run the site build again after changing the app theme.

The root `.readthedocs.yaml` builds the same Sphinx manual when the repository
is imported into Read the Docs. The local landing page links to the guide
under `docs/` so a static deployment of `website/dist/` serves both.
