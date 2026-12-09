# TunerBro in YotaFlash

The Tune route lazy-loads the ESM editor from the Go executable. The editor mounts once and keeps its session across page changes. The runtime, worker and styles live under `webui/static/tunerbro/`. The host adapter lives in `webui/static/tune-host.js`. Opening Tune and using the synthetic demo work offline. The welcome screen and toolbar use the host’s native buttons and typography. The workspace uses the original YotaFlash system fonts. Table values are right-aligned in 26 px rows with 12 px monospace numerals. The table, floating plot, Constants, Hex and Diffs share one editing session.

The embedded TunerBro source revision is [`040b835`](https://github.com/bachajon/tunerbro/tree/040b835ddffc8fcbdf8f5618cd2430d49b98ba75). For this YotaFlash distribution, the project owner offers the project-owned embedded editor under the YotaFlash Noncommercial License 1.0. This does not change the separate upstream repository’s license or any third-party licenses. [License](static/tunerbro/LICENSE.txt) · [Notices](static/tunerbro/NOTICE.txt)

## Reproduce the embedded files

From a clean checkout of the pinned TunerBro revision, use Node 22.12 or newer and run the following. The YotaFlash patch adds browser fullscreen to the expanded chart toolbar. Substitute the path to the YotaFlash worktree on your device.

```sh
git apply /path/to/YotaFlash/webui/tunerbro-fullscreen.patch
npm ci
npm run build
node scripts/copy-embed.mjs /path/to/YotaFlash/webui/static/tunerbro
```

The upstream copy script restores its upstream license. For this owner-authorized YotaFlash distribution, copy the root `LICENSE` to `webui/static/tunerbro/LICENSE.txt` and set the project-owned `editor.js` SPDX header to `LicenseRef-YotaFlash-Noncommercial-1.0` after copying. Preserve all third-party notices and `*-license.txt` files.

Normal YotaFlash builds use the checked-in files. To update the editor, refresh these assets together, update the source revision above and run `go test ./...` in YotaFlash. Start `go run ./cmd/yotaflash -web`, open **Tune → Open demo**, edit a cell, and check **Diffs** and **Undo**. [Tune page](../docs/screenshots/tunerbro/tune.png) · [Demo workspace](../docs/screenshots/tunerbro/workspace.png)
