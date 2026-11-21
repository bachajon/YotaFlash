# YotaFlash web UI

A local control panel for the reader — a tiny **standard-library** HTTP server on `127.0.0.1`
that serves a browser page and drives [`../reader/read_ecu.py`](../reader/read_ecu.py). No
`pip install`; Python 3.8+ only.

```bash
python3 webui/server.py            # opens http://127.0.0.1:8765 in your browser
python3 webui/server.py --port 9000 --no-open
```

## How it works
- **Loopback only.** Binds `127.0.0.1`; the API is gated by a per-launch token injected into the
  page, so a random local web page can't drive your ECU.
- **The browser is just the view.** All CAN/serial I/O happens in the Python server (the reader) —
  no WebSerial limitations, works with any transport the reader supports.
- **Read-only.** Read, identify and the console only ever send read services; the write path is
  intentionally *not* exposed (it isn't hardware-verified), and the console can't reach it either
  (see below).

## Try it with no hardware — the virtual ECU
Tick **🧪 Use the virtual ECU** and everything on the page works against an in-process simulator
(`sim://`): **Read ECU** streams a reproducible 2 MB dump, **Read identification** returns a fake
VIN/part/cal set, and the **CAN console** answers real UDS. No adapter, no car. (The separate
**Self-test** button is a one-click byte-exact assertion against that same simulator.)

## Read a real ECU
Set the interface (`tcp://host:3333` for SLCAN/WiFi, `serial:///dev/…` for USB), pick the flash
size, and **Read ECU**. Progress streams live over SSE; on completion you get a **Download .bin**
link and the SHA-256. Key ON, engine OFF, battery maintainer on — the read is non-destructive.

## Read identification
**Read identification** queries the standard UDS DIDs (`22 F1 90` VIN, `F1 87` part number, serial,
software/hardware/cal) in an extended session and shows whatever the ECU answers. Non-destructive.

## CAN console
Type a raw UDS request in hex (`22 F1 90`, `3E 00`, `19 02 FF`, …) and see the reply. It is gated by
the reader's **read-only allowlist** (`isotp.check_read_only`): write/erase (`2E`/`34`–`37`/`3D`),
routines (`31`), security (`27`), reset (`11`) and the programming session (`10 02`) are refused
*before anything goes on the wire*, so the console cannot modify the ECU. Default arb-ID `0x700`
(reply `0x708`); the server adds ISO-TP framing. Identify and the console are disabled while a read
is in progress.

## Status
Read · identify · CAN console · self-test · virtual ECU, all download- and progress-enabled. Next:
surface `--expect-sha256` verification, remember the last interface, and (eventually, once the write
path is hardware-verified) a guarded write flow.

## Go backend

Build with Go 1.23 or newer. The executable embeds the existing web UI.

```sh
go build -o /tmp/yotaflash ./cmd/yotaflash
/tmp/yotaflash -web
```

Open the loopback URL printed by the server. Select **Use the virtual ECU** to
exercise identification, the read-only diagnostic console, and a complete
2 MiB dump without hardware. The virtual ECU models the read path at the CAN
frame boundary and serves a deterministic synthetic image.

For a USB WiCAN, use its SLCAN serial interface in the **Interface** field
(`serial:///dev/cu.wchusbserial…` or `serial://COM5`). The default serial speed
is 2 Mbaud. TCP SLCAN uses `tcp://host:3333`.

To run the same reader from the terminal:

```sh
/tmp/yotaflash -transport serial:///dev/cu.wchusbserialDEVICE -out bench.bin
go test -race ./...
```

This first Go port covers USB/TCP SLCAN and the virtual ECU. Windows J2534
PassThru is available through the Python backend. The Go console targets
the reference ECM and accepts a limited set of read-only UDS requests.

### Bench verification

On November 20, 2026, the Go CLI read all 2,097,152 bytes from the 04B82 bench
ECM over WiCAN USB SLCAN at about 2.1 KiB/s. A direct comparison matched the
Tacoma post-recovery dump byte for byte. The Go HTTP identification endpoint
also returned the bench ECM's calibration ID, `8966304B8200`.

SHA-256: `1c94b7b624a3690a03018d4a64dddcf34edbee1a5cfcff0cbe22955db9845e0a`.
See the [Tacoma bench reference](https://github.com/bachajon/tacoma/blob/54b60ba/evidence/bench-recovery-20261120/RESULT.md).

### Offline firmware tools

The Go CLI can check a raw BIN against a known checksum profile, save a
corrected copy, and record the exact target for a later recovery attempt.

```sh
/tmp/yotaflash -image tune.bin -fix-checksum -out corrected.bin
/tmp/yotaflash -image corrected.bin > target-plan.json
/tmp/yotaflash -image corrected.bin -check-plan target-plan.json
```

The plan records the calibration ID, image length, SHA-256, and native
finalizer bytes. All three commands work on local files.

### Bench write and recovery

The Go CLI supports same-calibration 2 MiB 04B82 and 04B83 BINs on the bench
loader profile with memory-info trailer `04 97 01`. The writer checks the
ROM checksums and compares the installed mirrored metadata and auxiliary
checksum field against the target before arming the loader.

```sh
/tmp/yotaflash -write -transport serial:///dev/cu.wchusbserialDEVICE -image corrected.bin -journal bench-recovery.json
/tmp/yotaflash -recover -transport serial:///dev/cu.wchusbserialDEVICE -image corrected.bin -journal bench-recovery.json
```

Both operations require typed confirmation. If a write stops after erase
begins, preserve the journal and exact target BIN, cold-boot the same isolated
ECM, and run the recovery command. Recovery uses the journal to match the
image and adapter, then starts programming from erase. A blank loader can
report a blank identity, so keep the same physical ECM connected. After
finalization, cold-boot and compare a full readback with the target.

The Go write and recovery paths are exercised against the CAN-frame simulator.
The Tacoma Python tool is the hardware-verified reference. The web UI continues
to provide identification, read and read-only diagnostics.
