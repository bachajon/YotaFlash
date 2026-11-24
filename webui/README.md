# Web UI

Build with Go 1.23 or newer. The Go executable embeds the web UI.

```sh
go run ./cmd/yotaflash -web
```

Open the loopback URL printed by the server. The device menu (top right) starts
on **Virtual ECU**, which exercises identification, the read-only diagnostic
console, and a complete 2 MiB dump without hardware. The virtual ECU models the
read path at the CAN frame boundary and serves a deterministic synthetic image.

Opening the menu lists every USB serial port without opening any, greyed out
until a scan. **Scan** then asks each port for an SLCAN version (`V`), enables
the ports that answer or send SLCAN frames, and hides the rest. Adapters that
ignore commands and only stream the bus, such as the WiCAN, need the car or
bench ECM connected to be found. Scanning opens the ports, which resets
boards that use DTR for auto-reset (such as Arduinos) and sends bytes to any
program that has a port open; it skips ports a YotaFlash read or write holds.
On Windows the menu also lists the J2534 04.04 PassThru drivers registered for the
executable's bitness. USB serial runs SLCAN at 2 Mbaud. **Network address** is
the fallback for WiFi: `tcp://host:3333` for SLCAN or `j2534://host:6809` for
the WiCAN raw-CAN server. Starting with `-transport` preselects that device.

**Read ECU** and **Start write** first read the ECU identity into the identity
card. The card also decodes the vehicle offline, with nothing looked up
online: the model year from VIN position 10 (position 7 picks the 30-year
cycle), the make and country from the manufacturer code, the North American
check digit, and the model from the calibration's model code (`89663-04…` is
the Tacoma). Tacoma is verified; the codes for the other vehicles in the
compatibility table (Highlander `0E`, Sienna `08`, Avalon `07`, Camry `06`,
RX `48`, ES `33`, IS `53`, GS `30`, NX `78`, RC `24`, Corolla and Auris `02`)
are Toyota's part-number model codes and unverified, so a model is shown only
when its make matches the VIN's. Each model generation and facelift has a
picture in `static/vehicles/` (768 px WebP, transparent background); a
vehicle without one shows text only.

Reads detect the flash size from the ECU's mirrored ROM metadata. If
detection reports no unique match, read with the CLI's `-size` flag instead.
Dumps are named like PCMflash's reads, `<calibration ID>_<part number>-<date>-<time>.bin`
(for example `8966304B3100_89663-04B31-20261107-154003.bin`). See the
[reader guide](../reader/README.md) for CLI usage and interface setup.

The server binds to loopback, prints the URL to open, and gates API calls with
a per-launch token. Use `-port` to choose the listening port. The side menu
holds four pages:

- **Read & Write ECU**: identification, read, write and recovery, and a CAN
  logger with the live messages (reassembled, without flow control or
  unrelated bus traffic) of every operation. **Download log** saves every
  message with its full payload and time.
- **Trouble codes**: reads the engine ECM's codes and clears them (see below).
- **CAN Console**: read-only requests to the engine (`0x700`), the
  transmission core (`0x701`) or OBD (functional `0x7DF`, modes 01, 02, 03,
  06, 07, 09 and 0A), with presets and decoded values. Requests are accepted
  only while no read, write, recovery or bus monitor runs. The **bus
  monitor** listens without transmitting, one row per CAN ID, and downloads
  a can-utils log (`(time) can0 ID#DATA`) that SavvyCAN imports. It holds the
  adapter while it runs and stops when no page has polled it for 15 s.
- **Tune**: edits the calibration maps of a BIN (see below).

### Trouble codes

Codes come from UDS `19 02` with status mask `2D` (failed, pending, confirmed,
or failed since the last clear) in the extended session, plus OBD modes `03`,
`07` and `0A` on the functional address. On the bench 04B82 ECM (November 21,
2026):

- `19 02 FF` also lists every monitor whose test has not completed (status
  `50`) and leaves some confirmed codes out, so it is not used.
- OBD codes use the legacy numbering (UDS `P2120-14` is OBD `P2122`), so the
  page lists them separately; identical codes are merged.
- The ECM refuses UDS `14` (NRC `11`) in either session, so individual codes
  cannot be cleared. **Clear all** falls back to OBD mode `04` on `0x7DF`;
  the engine and transmission both acknowledge it. The ECM answers OBD only
  on the functional address, not on `0x7E0`. Permanent codes stay.

The virtual ECU replays this capture, so the page behaves the same without
hardware.

### Tune

Open a BIN or choose **Open in Tune** after a read. The model profile names
recognized maps. Use **Definitions** to download the working XDF, load an XDF
alongside found maps, or reset to the model base. **Edit definition** changes
an item’s layout and display without editing the BIN.

Switch to **Hex** to inspect bytes. Enter a hex offset in **Go to** and select
a range with the mouse or Shift and the arrow keys. **Map selection** opens the
side panel with a live outline. Save a table, value, or flag, then download the
XDF to keep its definition. **Save BIN** downloads the checksum-corrected image.


The Tune page edits a BIN in the browser and fills the space beside the menu.
**Open BIN** (or drop a file, or **Open in Tune** on a finished read) lists the
image's maps; pick one to edit it as a table with a 3D surface or curves plot
beside it. Select cells by click, drag, Shift-click or the arrow keys, then
type a value and press Enter, press `+` / `-` to step, or use the percent and
Revert buttons. Click a row or column header to select it, or the top-left
corner to select the whole grid. Hold Command (macOS) or Ctrl to add a
cell, row, or column to the current selection. **Smooth** averages each selected cell with
its selected neighbors in one pass. Undo and redo cover every edit. **Save BIN** downloads the
image with its ROM checksums corrected; **Send to Read & Write** loads that
corrected image as the write image. Nothing is written to an ECU from this
page.

Maps are found, not looked up by address. The images describe their own maps:
a header is a zero-terminated list of dimension sizes, followed at once by
signed 16-bit little-endian data.

| Header | Layout |
| --- | --- |
| `[nx][ny][0]` | X axis, then `ny` rows of `[row key][nx values]` |
| `[nx][ny][nz][0]` | X, Y and Z axes, then `nz` planes of `ny` rows of `nx` values |

This was read from the bench 04B82 image, where each map ends exactly where
the next header begins, and it finds about 300 maps in each of the nine 2 MiB
Tacoma calibrations checked (04A61 to 04C21). What a map controls is a
separate question: unnamed maps show their raw numbers.

One definition is named so far, matched by its axes instead of an address:

- **Cold idle-up** (three maps per image, at `0x022E26`, `0x022E8A` and
  `0x022EEE` in 04B82). The X axis reads -30 to 80 °C at 0.625 °C per count
  and the values read 1800, 1200, 880, 560, 400, 340 … 0 rpm at 0.78125 rpm
  per count, so it looks like idle speed added while the engine is cold. It is
  a **candidate**: the meaning is inferred from the axis and values and has
  not been confirmed on a vehicle. The base warm-idle target has not been
  located.

The editor and plots run in the browser; the Go backend finds the maps
(`POST /api/tune/open`) and corrects the checksums (`POST /api/tune/finalize`),
using the same offline checks as the writer. The plots are drawn on a canvas
with no library, since the page loads only its own files. The virtual ECU's
image carries three synthetic demo maps (a cold idle-up map with made-up
values, a 16×12 surface and a two-plane map), so the whole loop can be tried
without a file: Read ECU, Open in Tune, edit, Send to Read & Write, write.

`TestScanRealImages` checks the scanner and the definition against real
calibrations when `YOTAFLASH_TUNE_IMAGES` points at a directory of BINs.

### Write and recovery

Writes from the **Read & Write ECU** card use the same Go code and gates as
the CLI writer. Any checksum-correct 1.5 or 2 MiB engine BIN can be written,
including a calibration change or a downgrade:

1. Choosing a file runs the writer's offline checks (size, mirrored metadata,
   ROM checksums) and shows the result.
2. **Start write** reads the identity, opens a setup checklist and walks you
   through a power cycle (key off, a 10 s wait, key on). It then reads the
   running ECU's metadata and compares its loader layout with the target:
   everything in the 36-byte block except the password and calibration
   field. The same calibration must match exactly, including the `0x3082`
   field. Only if it matches does the page show installed → target and ask
   you to press and hold a button for 5 seconds; a lower revision in the same
   series (04B82 → 04B81) is flagged as a downgrade. The server still checks
   the CLI's confirmation phrase and refuses a confirmation that arrives before
   the hold could finish.
3. The run holds the adapter until it finishes. Closing or reloading the page
   does not stop it; reopening the page reattaches.

The exact target BIN, the adapter it was sent through, and the writer's journal
are kept in `pending/` under the user configuration directory
(`~/Library/Application Support/YotaFlash` on macOS, `~/.config/YotaFlash` on
Linux, `%AppData%\YotaFlash` on Windows; override with `YOTAFLASH_STATE_DIR`).
If a write stops after erase begins, the page shows a recovery banner on every
launch until **Recover** finishes. Recovery reuses the recorded adapter and
image and asks for the same 5-second hold. Keep the same ECM connected and
cold-boot it when prompted.

### CUW updates

The write picker also takes a Toyota calibration update (`.cuw`). YotaFlash
applies its engine attachment the way Toyota's CUW tool did on the bench ECM
(04B81 to 04B82, November 19, 2026); the gearbox attachment is skipped.

- The installed calibration must be one the CUW lists as a source, read from
  the ECM's mirrored metadata before anything is erased.
- The login uses the installed calibration's password. The CUW's own records
  are sent unchanged, then the loader verifies the whole stream a second time
  (`17`), and `80` on `0x720` ends reprogramming. There is no header record
  and no `55` finalizer.
- The running ECU's loader layout must match the destination, and its
  calibration must be a listed source unless the update is a downgrade.
- The decoded destination is staged like a BIN, so an interrupted update is
  recovered with the BIN writer.

Against the November 19 J2534 log, everything this writer sends from the login
to `80` (3,124 messages, status polls excluded) matches Toyota's byte for
byte; see `TestCUWReplayMatchesToyotaCapture`. It has not yet run on hardware.

With **Virtual ECU** selected, reads, writes and recovery run against a
simulated bench ECM that keeps what you write, so a readback shows it. Its
read and write are deliberately slowed (about 10 s each) so progress is visible.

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

The Go CLI writes checksum-correct 1.5 and 2 MiB engine BINs, following the
Tacoma reference writer's size-dependent protocol: it reads the installed mirrored metadata live, requires
the target to share its loader layout (or, for the same calibration, identical
metadata and `0x3082` field), and logs in with the installed calibration's
password. The header record carries the destination's password, so the
journal keeps the installed metadata and recovery tries both passwords.
The loader must report a zero-based memory range matching the target size.
BIN transfer encoding follows its memory-info flag; version-3 journals save
that complete profile and reject changes during recovery. Old version-1/2
journals remain limited to the original 2 MiB `04 97 01` profile.

The last 4 KiB page index is `0x017F` for 1.5 MiB and `0x01FF` for 2 MiB.
It determines both erase commands and CUW verification ranges. CUW manifests
must pair CPU 87 with 1.5 MiB or CPU 86 with 2 MiB; OEM records require the
loader's transformed mode. Decoded BINs support plaintext mode as well.
These Go paths are virtually tested; physical 1.5 MiB write/recovery is unverified.

```sh
go run ./cmd/yotaflash -write -transport serial:///dev/cu.wchusbserialDEVICE -image corrected.bin -journal bench-recovery.json
go run ./cmd/yotaflash -recover -transport serial:///dev/cu.wchusbserialDEVICE -image corrected.bin -journal bench-recovery.json
```

`-write` also takes a CUW (`-image update.cuw`) and applies it as described in
[CUW updates](#cuw-updates); `-recover` with the same CUW recovers an
interrupted update by writing its decoded destination.

Both operations require typed confirmation. If a write stops after erase
begins, preserve the journal and exact target BIN, cold-boot the same isolated
ECM, and run the recovery command. Recovery uses the journal to match the
image and adapter, then starts programming from erase. A blank loader can
report a blank identity, so keep the same physical ECM connected. After
finalization, cold-boot and compare a full readback with the target.

The Go write and recovery paths are exercised against the CAN-frame simulator.
The Tacoma writer is the hardware-verified reference.
