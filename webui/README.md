# Web UI

Build with Go 1.23 or newer. The Go executable embeds the web UI.

```sh
go run ./cmd/yotaflash -web
```

Open the loopback URL printed by the server. Turn on **Virtual ECU** to
exercise identification, the read-only diagnostic console, and a complete
2 MiB dump without hardware. The virtual ECU models the read path at the CAN
frame boundary and serves a deterministic synthetic image.

For a USB WiCAN, use its SLCAN serial interface in the **Interface** field
(`serial:///dev/cu.wchusbserial…` or `serial://COM5`). The default serial speed
is 2 Mbaud. TCP SLCAN uses `tcp://host:3333`.

Select **Auto** to detect a supported flash window using mirrored ROM metadata.
Select a fixed size if detection reports no unique match. Auto detection has
virtual ECU coverage. See the [reader guide](../reader/README.md) for CLI usage
and interface setup.

The server binds to loopback, prints the URL to open, and gates API calls with
a per-launch token. Use `-port` to choose the listening port. The web UI exposes
read, identification, and a limited diagnostic console. Bench programming is
available through the CLI.

### Styling

The page uses Tailwind CSS and daisyUI, compiled into `static/style.css`. The
compiled file is committed, so running the UI never needs Node. After changing
classes in `static/index.html` or `static/app.js`, rebuild it:

```sh
cd webui && npm install && npm run build:css
```

It is compiled locally instead of loaded from a CDN because the server's CSP is
`default-src 'self'` and the laptop is often on the WiCAN hotspot without
internet.

### Bench verification

On November 20, 2026, the Go CLI read all 2,097,152 bytes from the 04B82 bench
ECM over WiCAN USB SLCAN at about 2.1 KiB/s. A direct comparison matched the
Tacoma post-recovery dump byte for byte. The Go HTTP identification endpoint
also returned the bench ECM's calibration ID, `8966304B8200`.

SHA-256: `1c94b7b624a3690a03018d4a64dddcf34edbee1a5cfcff0cbe22955db9845e0a`.
See the [Tacoma bench reference](https://github.com/bachajon/tacoma/blob/54b60ba/evidence/bench-recovery-20261120/RESULT.md).

### Offline firmware tools

The Go CLI can prepare a checksum-corrected BIN and record its offline
verification plan. See the [firmware guide](../firmware/README.md) for CUW
inspection, decode, and rebuild.

```sh
go run ./cmd/yotaflash -image tune.bin -fix-checksum -out corrected.bin
go run ./cmd/yotaflash -image corrected.bin > target-plan.json
go run ./cmd/yotaflash -image corrected.bin -check-plan target-plan.json
```

The plan records the calibration ID, image length, SHA-256, and native
finalizer bytes. These commands work on local files. The live writer creates
its own recovery journal when programming begins.

### Bench write and recovery

The Go CLI supports same-calibration 2 MiB 04B82 and 04B83 BINs on the bench
loader profile with memory-info trailer `04 97 01`. The writer checks the
ROM checksums and compares the installed mirrored metadata and auxiliary
checksum field against the target before arming the loader.

```sh
go run ./cmd/yotaflash -write -transport serial:///dev/cu.wchusbserialDEVICE -image corrected.bin -journal bench-recovery.json
go run ./cmd/yotaflash -recover -transport serial:///dev/cu.wchusbserialDEVICE -image corrected.bin -journal bench-recovery.json
```

Both operations require typed confirmation. If a write stops after erase
begins, preserve the journal and exact target BIN, cold-boot the same isolated
ECM, and run the recovery command. Recovery uses the journal to match the
image and adapter, then starts programming from erase. A blank loader can
report a blank identity, so keep the same physical ECM connected. After
finalization, cold-boot and compare a full readback with the target.

The Go write and recovery paths are exercised against the CAN-frame simulator.
The Tacoma Python tool is the hardware-verified reference.
