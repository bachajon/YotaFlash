# TunerBro in YotaFlash

The Tune route lazy-loads the ESM editor from the Go executable. The editor mounts once and keeps its session across page changes. The runtime, worker and styles live under `webui/static/tunerbro/`. The host adapter lives in `webui/static/tune-host.js`. Opening Tune and using the synthetic demo work offline. The welcome screen and toolbar use the host’s native buttons and typography. The workspace uses the original YotaFlash system fonts. Table values are right-aligned in 26 px rows with 12 px monospace numerals. The table, floating plot, Constants, Hex and Diffs share one editing session.

The embedded TunerBro source revision is [`040b835`](https://github.com/bachajon/tunerbro/tree/040b835ddffc8fcbdf8f5618cd2430d49b98ba75). The runtime carries AGPL-3.0-or-later and the included third-party notices. [License](static/tunerbro/LICENSE.txt) · [Notices](static/tunerbro/NOTICE.txt)

## Reproduce the embedded files

From a checkout of the pinned TunerBro revision, use Node 22.12 or newer and run the following. Substitute the path to the YotaFlash worktree on your device.

```sh
npm ci
npm run build
node scripts/copy-embed.mjs /path/to/YotaFlash/webui/static/tunerbro
```

Normal YotaFlash builds use the checked-in files. To update the editor, refresh these assets together, update the source revision above and run `go test ./...` in YotaFlash. Start `go run ./cmd/yotaflash -web`, open **Tune → Open demo**, edit a cell, and check **Diffs** and **Undo**. [Tune page](../docs/screenshots/tunerbro/tune.png) · [Demo workspace](../docs/screenshots/tunerbro/workspace.png)
