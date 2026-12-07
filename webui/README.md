# Web UI

Build with Go 1.23 or newer. The Go executable embeds the web UI.

```sh
go run ./cmd/yotaflash -web
```

Open the loopback URL printed by the server. The device menu (top right) starts
on **Virtual ECU**, which exercises identification, the read-only diagnostic
console, and a complete 2 MiB dump without hardware. The virtual ECU models the
read path at the CAN frame boundary and presents the active
[vehicle profile](#virtual-ecu), by default a deterministic synthetic image.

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

**Reloading the page** keeps the picked device, unless the server was since
started with another `-transport`. A read or write that runs shows again, with
its device, progress and log, and one that ended while no page was open shows
its result once. With the WiCAN Pro picked, a read the WiCAN runs that this
server does not follow (the server restarted, or the CLI started it) is taken
over, downloaded and served as the page's read. A WiCAN write the server lost
track of is followed again on its own.

**Read ECU** reads the module chosen in the card's header: **Engine ECM**
(`0x700`, 1.5 or 2 MiB) or **TCM** (`0x701`, 1.25 MiB). Both use `23 15 01` in the extended
session; a TCM dump is named from the TCM's own `F181` and `0x100C`, for
example `896650407000_89665-04070-A-….bin`.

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

Select **Read IDs** in **ECU identity**, then select the **Edit VIN** pencil beside the
reported VIN (or **Not programmed** on a blank ECM). Enter the vehicle’s
17-character VIN and confirm **Write VIN and clear codes**. The Tacoma procedure clears
emissions trouble codes and freeze-frame data and resets readiness monitors on responding
OBD modules. YotaFlash rechecks the current VIN before writing and reads all 17 characters
back before reporting success. If the connection drops during a write, read the VIN again
before retrying. You can rehearse this on the Virtual ECU.

Reads detect the flash size from the ECU's mirrored ROM metadata. If
detection reports no unique match, read with the CLI's `-size` flag instead.
Dumps are named like PCMflash's reads, `<calibration ID>_<part number>-<date>-<time>.bin`
(for example `8966304B3100_89663-04B31-20261107-154003.bin`). See the
[reader guide](../reader/README.md) for CLI usage and interface setup.

The server binds to loopback, prints the URL to open, and gates API calls with
a per-launch token. Use `-port` to choose the listening port. The side menu
includes these pages.

- **Read & Write ECU**: identification, read, write and recovery, and a CAN
  logger with the live messages (reassembled, without flow control or
  unrelated bus traffic) of every operation. **Download log** saves every
  message with its full payload and time.
- **Diagnostics**: reads the engine ECM's trouble codes and clears them, and
  resets learned values (see below).
- **CAN Console**: read-only requests to the engine (`0x700`), the
  transmission core (`0x701`) or OBD (functional `0x7DF`, modes 01, 02, 03,
  06, 07, 09 and 0A), with presets and decoded values. Requests are accepted
  only while no read, write, recovery or bus monitor runs. The **bus
  monitor** listens without transmitting, one row per CAN ID, and downloads
  a can-utils log (`(time) can0 ID#DATA`) that SavvyCAN imports. It holds the
  adapter while it runs and stops when no page has polled it for 15 s.
- **Tune**: edits the calibration maps of a BIN (see below).
- **Virtual ECU**: the vehicle profile `sim://` presents, and a listener that
  serves it to other tools (see below).
- **Registry** lists saved BINs and known CUW and calibration fingerprints.

### Registry

Completed ECU reads are saved automatically. In Tune, **Save BIN → Save to Registry**
stores the checksum-corrected image. **Export BIN** starts a browser download
and verifies the SHA-256 against the saved bytes. Enable your browser’s
“Ask where to save” preference to choose a destination for each export.

Desktop files live under `~/git/yotaflash/registry/bins/`. Set
`YOTAFLASH_REGISTRY_DIR` to choose another registry directory. When
`YOTAFLASH_STATE_DIR` is set, its `registry/` subdirectory is the default.
The public demo keeps its files in the current tab until reload or close.

The searchable fingerprints include the project’s CUW package hashes, known
calibration BIN hashes, and CUWs in the configured package folders. To
identify other files locally, put an array in `registry/references.json`.
Each entry takes `name`, `sha256` (64 lowercase hex characters), `format`
(`CUW` or `BIN`) and a descriptive `label`. Matching uses the entire file’s
SHA-256. Local fingerprints are private labels. They do not authorize a tune
for flashing or add it to the writer’s stock calibration data.

### Virtual ECU

The **Virtual ECU** page chooses the vehicle `sim://` presents and serves it
to other tools over the network.

#### Profiles

A profile is a vehicle: a name, the VIN (DID `F190` and OBD `09 02`; blank
reports an unprogrammed spare), the hardware ID (DID `0105`, framed like the
truck's `04L01`), notes, the modules besides the engine ECM (the transmission
core on `0x701`, the central gateway on `0x750`), its trouble codes, whether
the write path plays along, and a calibration per module:

- **Synthetic**: for the engine, the deterministic 2 MiB image stamped
  `89663-04B82-` with demo maps and valid ROM checksums; for the transmission
  core, the bench capture's ID `896650410100` with no flash to read.
- **Stored image**: a calibration image from the image store, named by its
  SHA-256 or by calibration ID. The store holds what you uploaded (a CUW's
  decoded attachments, a BIN) or sent from a read (**Send to Virtual ECU** on
  a read's result), filed under the state directory — the repository ships no
  Toyota files.
- **BIN file**: a 1.5 or 2 MiB engine BIN, or a 1.25 MiB transmission BIN,
  such as a dump of your own ECM.
- **Toyota CUW package** and its engine or transmission attachment, decoded
  offline by `internal/firmware`.

What a tool reads comes from the images: the calibration IDs (`F181`, OBD
`09 04`), the CVN (OBD `09 06`, the little-endian word at `0x3084`), the
flash size and the reads themselves. Trouble codes are the bench 04B82 ECM's
capture, none, or a list of UDS codes (`P0171-00`), reported confirmed with
the MIL on and as stored and pending OBD codes.

| Built-in profile | Engine | Transmission | Gateway |
| --- | --- | --- | --- |
| Synthetic demo (the default) | synthetic `89663-04B82-` | synthetic | no |
| 2019 Tacoma AT after T-SB-0092-20 | stored `89663-04B33-` | stored `89665-04072-` | yes |
| 2020 Tacoma AT | stored `89663-04B82-` | stored `89665-04101-` | yes |
| Your own BIN | a BIN you choose | synthetic | no |

The synthetic demo is `sim://` as it always was: VIN `3TMCZ5AN6LM000001`,
hardware `SIM01` and the bench trouble codes. The stock profiles take their
images from the store by calibration ID: upload the package the
[calibration registry](../internal/registry/calibrations.json) names for it
(with its SHA-256), or a matching read, once. Until then they list the package
and hash they need. A profile can also point at a file: a relative path is
looked up in the working directory, then in the package folders. Package lookup
starts at `~/yotaflash/cuw/` and also checks `cuw/` in the working directory
and beside the executable. Set `YOTAFLASH_CUW_DIR` to use a single package folder.
Read ECU on the 2020 profile returns SHA-256
`1c94b7b624a3690a03018d4a64dddcf34edbee1a5cfcff0cbe22955db9845e0a`, the same
as the bench 04B82 ECM's readback (see [Bench verification](#bench-verification)).

Built-in profiles stay as shipped; edit one and save it under a new name.
Saved profiles and the active profile's name are kept in
`virtual-ecu/profiles.json` in the state directory (see
[Write and recovery](#write-and-recovery)). **Use for sim://** makes a profile
the one `sim://` presents everywhere: Read IDs, Read ECU, Diagnostics, the
CAN Console, the bus monitor, a virtual write and Open in Tune. Switching
starts the vehicle again from the profile's images and codes, so earlier
virtual writes and clears are dropped. It is refused while a read, write or
bus monitor runs, or while the listener serves.

A profile with a gateway makes the virtual write unlock it first (`27 51` to
`0x750`, address byte `5F`), as the writer does on the truck. A profile whose
write path does not play along refuses the arm (`7F 31 22`), so a virtual
write stops before anything is erased.

#### Listener

The listener serves the active profile the way a WiCAN does, so Techstream,
PCMflash, Toyota's CUW tool or YotaFlash itself can be pointed at it: the
WiCAN J2534 server (default port 6809) or SLCAN over TCP (3333). It binds
`0.0.0.0` by default so a Windows PC on the network can reach it; the card
lists every address it answers on. Engine, transmission core, OBD and
gateway answer; the programming session, SecurityAccess, the gateway unlock,
the arm with the bench ECM's abort latch, and the native loader play along,
and a completed write becomes `sim://`'s flash. **Power cycle** cold-boots
the virtual vehicle and clears the latch.

For a tester with its own OBD adapter, select **SLCAN bench adapter** and
enter the reply adapter address, such as `serial://COM5` or
`serial:///dev/ttyUSB0`. Connect both adapters to the same isolated bus
with the real ECM disconnected. If the WiCAN also exposes that bus over
TCP, its address can serve as an optional receive mirror. Only the primary
adapter sends CAN frames. The mirror can supply a complete observed engine
transfer window when USB misses frames. To run the same mode from a shell:

```sh
yotaflash -blackbox -mode adapter -transport serial:///dev/ttyUSB0
```

Use `-capture-bins DIRECTORY` to save each completed virtual write as a
timestamped BIN. Interrupted transfers produce no BIN.
Add `-mirror tcp://HOST:3333` for the second receive path. The capture writer
buffers disk I/O separately from CAN replies. The log flags engine flow-control
replies that take over 40 ms from receipt by the host to return from the send call.
This measures host timing, not the time the tester receives the reply.

The live capture shows every CAN frame and each reassembled request and reply
with its service, NRC text or native loader reading, and the state changes.
Each session writes a capture to `~/yotaflash/logs/`. **Download capture**
saves a browser copy. Earlier captures remain in the previous state directory. The same listener runs without the
web UI as `yotaflash -blackbox`. The protocol, the modeled sequence and the
capture format are in [Running other tools against the Virtual
ECU](../docs/blackbox-re.md).

The page's requests carry the per-launch token like the rest of the API:

| Request | Purpose |
| --- | --- |
| `GET /api/vecu/profiles` | every profile, what a tool reads from it or why it is unusable, the active one |
| `GET /api/vecu/profile?name=` | one profile |
| `POST /api/vecu/profile/save` | `{profile, replace}`: save, renaming a saved profile when `replace` names it |
| `POST /api/vecu/profile/delete` | `{name}` |
| `POST /api/vecu/profile/activate` | `{name}`: the profile `sim://` presents |
| `POST /api/vecu/listener/start` | `{mode, bind, port}` for network listeners or `{mode: "adapter", transport, mirror}` on a bench (mirror optional) |
| `POST /api/vecu/listener/stop` and `/powercycle` | |
| `GET /api/vecu/listener/status`, `/log?since=`, `/download` | state, capture lines after a sequence number, the session file |

### Diagnostics

#### Trouble codes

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

#### Learned values

Below the codes, **Reset engine** and **Reset TCM** clear what the ECM has learned,
replaying Techstream's own requests captured on the 2017 bench ECM. Neither needs
SecurityAccess.

- **Engine** (Techstream: Engine, Utility): in the default session, routine
  `31 01 11 83 5A`, the functional OBD clear (`04`), then the result
  `31 03 11 83` → `71 03 11 83 02`.
- **TCM** (Techstream: Transmission, Utility, Reset Memory, the learned shift and
  lock-up values): in the extended session, routine `31 01 11 87`, then
  `31 03 11 87` every 250 ms while it answers `01`, until `00` (about 5 s), then
  back to the default session.

The CLI does the same with `-reset-learning engine`, `transmission` or `both`.

### Tune

The Tune page embeds TunerBro inside YotaFlash. Open or drop an engine or TCM BIN, choose **Open in Tune** after a completed read, or try **Open demo** with synthetic data. The editor loads from the executable on first use and keeps the session when you switch pages. [Editor source and update instructions](tunerbro.md)

Use **Maps** to edit a table or expand its floating plot, **Constants** for scalar values, **Hex** to inspect or define a byte range, and **Diffs** to review edits. **Definitions** accepts local XDF, A2L and native JSON files. **Toggles** lists the existing CUW-backed calibration changes.

**Save BIN** reviews a checksum-corrected image and offers **Save to Registry** on supported Toyota images. Open **Registry → Export BIN** to download it. **More tune actions → Export raw BIN** returns the edited bytes directly. **Send to Read & Write** uses the same finalizer, then loads the candidate into the writer’s offline checks. Starting a write requires the separate Read & Write controls. The finalizer reports its reason when it cannot correct or validate an image.

#### Built-in definitions

YotaFlash bundles the 14 calibration-map XDFs of the Tacoma research
repository ([list](../internal/tune/xdfs/README.md)), one per software build:
shift, lock-up, pedal, torque and idle for the automatic engines, pedal,
torque, launch and idle for the manual ones, and line pressure, shift
execution, torque-down and flex lock-up for the TCMs. Every engine definition also includes two AFR planes for best-torque spark, four knock-limit surfaces and 39 knock-control settings. Detector values and sample windows use 32-bit floats. They cover 13 engine and
5 TCM calibration IDs. Opening an image looks up its ID at `0x100C`, then
checks the image before anything is applied: it must be the size of the
file's region, every item must lie inside it, and every table whose X axis is
stored in 16 bits must have its dims header just before X, with a curve's
count at X-4 (`[n][sh]`) and a table's X and Y counts in the slots of
`[nx][ny]`, `[nx][ny][sh]` or `[nx][ny][nz][sh]`. With another build's image
the tables sit elsewhere, and the Virtual ECU's synthetic image carries the
real ID `89663-04B82-`.

When the host confirms a match, the editor imports the original XDF. Structural maps outside its coverage remain available. On a mismatch, the editor can still show scanned maps and accept a local definition. **Reset to structural scan**, **Restore host definition**, and **Download original definition** are under **Definitions**.

Maps are found, not looked up by address. The images describe their own maps:
a header of signed 16-bit little-endian words gives the sizes and an output
shift, and the axes and values follow at once.

| Header | Layout |
| --- | --- |
| `[nx][ny][sh]` | X axis, then `ny` rows of `[row key][nx values]` |
| `[nx][ny][nz][sh]` | X, Y and Z axes, then `nz` planes of `ny` rows of `nx` values |

This is how the lookup routines decompiled from 04B31 read them: the result is
shifted right by `sh`, and a 3D map has up to 25 planes. Every map the code
loads in the Tacoma calibrations has `sh` = 0; a map with a shift says
`output = cell >> sh` in its name and shows its cells divided by 2^`sh`, as
its XDF equation `(X/2^sh)` does in TunerPro. Checked against the engine
census in the Tacoma research repository, the scan finds every 2D and 3D map
in the 13 engine images (279 to 363 each) except the 14 per 2 MiB image whose
axes are constant and the census's 2 to 5 shifted entries per image,
small-integer records that no code or pointer refers to, and no other; it
finds none in the TCM images. What a map controls is a separate question:
unnamed maps show their raw numbers.

The model base names one definition so far, matched by its axes instead of an
address:

- **After-start enrichment** (three maps in each of the eleven 2 MiB
  calibrations, at `0x022E26`, `0x022E8A` and `0x022EEE` in 04B82). The X axis
  reads -30 to 80 °C (90 °C in the third) at 0.625 °C per count; the values are
  fuel added after a start, 512 counts = +100 % (rows 0 and 1 fall from +450 %
  at -30 °C to 0, row 2 from +520 % to +6 %). Traced in the 04B31 code, which
  posts it to the fuel-enrichment requests. The Tacoma XDFs leave it out as
  emissions-relevant. The idle target is the warm base byte table and the
  coolant curves, which the built-in XDFs define.

The browser worker scans and parses local files. YotaFlash checks and returns its own XDF through the authenticated `POST /api/tune/definition` endpoint. Corrected downloads and writer handoffs use `POST /api/tune/finalize?reference=opened`.

#### Families

The built-in engine definitions group related items into families, and the
map list shows each family as one entry with a dropdown per dimension instead
of its members one by one. A member is an ordinary item: edits, undo, Save BIN
and **Download XDF** treat it as before, and the members need not sit a fixed
number of bytes apart. **List every item** under the search box (**Every
item** beside the picker on a narrow screen) lists the members on their own.
Searching shows a family when its name or a member matches, and the entry then
opens a matching member. The families, found by item titles:

| Family | Dropdowns | Items |
| --- | --- | --- |
| Shift banks | bank (0 to 9 and the dormant override set) × shift line | 110 |
| Lock-up full (schedule 2) | set × gear × ON/OFF; the gear-hold set has no 6th | 48 |
| Lock-up flex (schedule 1) | set × gear × ON/OFF; the S-limit set has no 6th | 34 |
| Torque maps | gear × map A (lock-up engaged) or B (converter open); one map per gear on the manuals | 10, or 5 |
| Pedal response | table B (normal) or A (ECT PWR) × gear R, N-P, 1st to 6th; pedal curve per gear on the manuals | 16, or 6 |
| Cruise upshift hold | gear 1st to 5th (04B81/04B82/04B83 and 04C21 only) | 5 |
| Spark MBT | AFR 12.0 or 14.6 plane | 2 |
| Knock-limit spark | pair × map | 4 |
| Knock-event spark change | set 0 to 2 | 3 |

A dropdown option that does not go with the others says which value it would
change, as `6th (not in Gear-hold)`. Items that fit no family stay in the
list; the TCM definitions have no families. For a family of curves (shift
lines, lock-up lines, pedal curves, cruise hold), **Overlay** beside 3D surface
and Curves plots the shown member with the lines that share its other values:
a shift bank's ten lines, an upshift and the downshift between the same gears
in one color with the downshift dashed, or a lock-up set's ON and OFF lines.
Clicking a point of another line opens that line and selects the cell.
`TestFamiliesResolveInEveryEngineXDF` checks every bundled engine XDF: each
family resolves with no item in two, and only the two lock-up gaps above are
missing.

#### Calibration toggles

**Calibration patches** lists named calibration changes with their state for the open
image: stock, applied, partly applied, incompatible or unavailable, with the
reason. **Apply** writes the new values and **Revert** puts back the opened
file's own bytes in the toggle's tables. Each is one entry on the undo stack,
the changed cells are marked as for any edit, and **Download with YotaFlash checksums** corrects the
checksums. A toggle names its tables by title in the build's built-in XDF and
checks every one before it writes: a table must hold its stock values or the
toggle's. Another build, a layout that fails the built-in XDF's check, or a
table that holds neither (an edited cell, a custom tune) is refused, and the
state names the tables.

| Toggle | Builds | Tables | New values | Stock values |
| --- | --- | --- | --- | --- |
| Toyota T-SB-0092-20 drivability values | 04B31 | 6 normal-mode pedal response curves, the 5-6 upshift of banks 0, 2, 8 and 9, 6 lift-off coast 5-6 structures | 04B33 in `T-0022-20 - 04B33.cuw` | SHA-256 per table of the stock 04B31 image |
| Toyota 2021 gear-holding ECT PWR schedule | 04B31, 04B33, 04B81, 04B82, 04B83 | the ten bank-1 (ECT PWR) shift lines; five change | 04C21 in `T-0011-21 - 04C21.cuw` | 04B33 in `T-0022-20 - 04B33.cuw` or 04B82 in `T-0012-21 - 04B82.cuw` |

The T-SB-0092-20 toggle writes the 265 bytes in 16 tables that differ between
the stock 04B31 and 04B33 images. Both builds have the same code and table
addresses, so the result equals 04B33 except for the 23 bytes Toyota also
changed outside the tables, which it leaves alone: the calibration ID blocks at
`0x1004`, `0x1084` and `0x1FFFE0`, the ID digit at `0x49DC`, the version stamp
at `0x64881` and the checksum fields at `0x3080`–`0x3087`, which the host finalizer
recomputes. The image keeps its 04B31 ID. There is no TCM toggle: the gearbox
half of the bulletin (04070 to 04072) moves the tables by 8 bytes and changes
code, so it is not a change of values at the same addresses; flash Toyota's
04072 image for it.

The ECT PWR toggle maps each `Bank 1 ECT PWR` line by title from the 04C21 XDF
to the build's own. 04C21 moves the light-pedal 3-4 upshift from 1525 to 1670
output rpm (held to 13.5 % demand instead of 10 %), the 4-5 upshift from 2300
to 2485/2700, and the 4-3, 5-4 and 6-5 downshifts from 720, 1100 and 1600 to
1370, 2185 and 2700 output rpm; the other five lines equal stock. Bank 1 is
selected only in ECT PWR mode, while the engine is warm, outside cruise
control, outside 4L and with ATF below 130 °C, and every key-on starts in
normal mode, so normal driving does not change. The ten stock bank-1 lines
are byte-identical in 04B31, 04B33, 04B81, 04B82 and 04B83.

No calibration byte is in the source. The new values, and the stock values
where a package carries them, are decoded at run time from Toyota's packages
in `~/yotaflash/cuw/` or the other package folders described above, or from the Virtual ECU's
image store when the folder has no package. Each package is decoded once and
again if the file changes. Without either a toggle is unavailable and says
where it looked; Revert still works, as it needs only the opened image.

The backend reports the toggles with `POST /api/tune/toggles` (the edited
image), and `POST /api/tune/toggles/apply?id=` (the edited image) and
`POST /api/tune/toggles/revert?id=` (the image as opened) return the edits as
offsets and hex bytes; a refused toggle answers 409 with its reason.
`TestToggleApplyAndRevert` and `TestToggleRefusals` use synthetic images and
packages, and `TestTuneToggleEndpoints` writes synthetic CUW files.
`TestIntegrationTogglePackages` decodes the bundled packages. With
`YOTAFLASH_TUNE_IMAGES`, `TestTogglesOnStockImages` applies the T-SB-0092-20
toggle to the stock 04B31 image and compares it with 04B33 byte for byte,
saves and reverts it, refuses it on every other image, and applies and
reverts the ECT PWR toggle on all five builds.

`TestScanRealImages` checks the scanner and the definition against real
calibrations when `YOTAFLASH_TUNE_IMAGES` points at a directory of BINs. With
the same variable, `TestBuiltinsOnStockImages` and
`TestIntegrationTuneStockImages` open each image with its own XDF,
`TestBuiltinsRefuseOtherBuilds` checks that every XDF refuses every other
build, and `TestBuiltinsRefuseDisplacedImages` that it refuses its own image
moved 2 to 8 bytes. With `YOTAFLASH_TACOMA_REPO`,
`TestBuiltinsMatchTheTacomaRepo` compares the bundled files with the Tacoma
checkout.

### Write and recovery

Writes from the **Read & Write ECU** card use the same Go code and gates as
the CLI writer. Any checksum-correct 1.5 or 2 MiB engine BIN or 1.25 MiB TCM
BIN can be written, including a calibration change or a downgrade. The BIN's
calibration picks the module: an `89665-` image goes to the TCM. Checksum-correct
means the stored checksums satisfy the module's rule; a calibration outside the
verified list is accepted on that alone and shown as "self-checked".

- The engine is read on `0x700` and programmed through its loader on
  `0x001/0x002`. The TCM is read on `0x701` and programmed through its loader
  on `0x003/0x004`, with the TCM login (`20 07 03 00 04 00`, `01 00`, then the
  installed TCM calibration's password). The arm is the same for both: both
  cores are armed, as PCMflash and Toyota's tool do, and the core being
  written must answer.
- The TCM write is the engine's PCMflash-style write (`05`, header record,
  flash, `55` finalizer). The finalizer formula matches PCMflash's TCM write
  (`55 21 5E 39 A5` for 04070-A).
- A core keeps a security lockout for some seconds after power-up and answers
  the seed request with `7F 27 37` (required time delay not expired); the 2017
  bench ECM's TCM did 7 s after key-on. The arm asks again every second for up
  to 10 s, renewing both cores' programming sessions meanwhile; a seed request
  is not a key attempt.
- A blank TCM boots into its loader and does not answer on `0x701`; recovery
  watches for that and logs in without arming. TCM recovery has only run
  against the simulator.

The steps:

1. Choosing a file runs the writer's offline checks (size, mirrored metadata,
   ROM checksums) and shows the result.
2. **Start write** reads the identity, opens a setup checklist and walks you
   through a power cycle (key off, a 10 s wait, key on). It then reads the
   running ECU's metadata (or the authenticated stock fallback described below)
   and compares its loader layout with the target:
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
are kept together in `~/yotaflash/pending/`. On Windows the home folder is
`%USERPROFILE%`. Set `YOTAFLASH_STATE_DIR` to choose another data root.
If an earlier version left an interrupted write in the system configuration
directory, the web UI uses that recovery folder for the session.
If a write stops after erase begins, the page shows a recovery banner on every
launch until **Recover** finishes. Recovery reuses the recorded adapter and
image and asks for the same 5-second hold. Keep the same ECM connected and
cold-boot it when prompted.

### CUW updates

The write picker also takes a Toyota calibration update (`.cuw`). YotaFlash
applies its TCM and engine attachments the way Toyota's tool did on the bench
ECMs: 04B81 to 04B82 on November 19, 2026, and T-0034-18 (TCM 04013 to 04014,
then engine 04B03 to 04B04) through Techstream on November 25. Both cores are
armed once, the TCM is updated first and ends with `65`, then the engine, and
`80` on `0x720` ends reprogramming. The report lists each part; **Update**
applies both (Toyota's order), the engine only or the TCM only. Every chosen
part is written, even when its module already runs the destination: that is a
reflash, and the installed metadata must match the destination's exactly.

- The installed calibration must be one the CUW lists as a source, read from
  each core's mirrored metadata, or its live calibration ID plus an authenticated
  matching stock CUW when memory reads are explicitly blocked, before anything
  is erased.
- The login uses the installed calibration's password. The CUW's own records
  are sent unchanged, then the loader verifies the whole stream a second time
  (`17`), and `80` on `0x720` ends reprogramming. There is no header record
  and no `55` finalizer.
- The running ECU's loader layout must match the destination, and its
  calibration must be a listed source unless the update is a downgrade.
- Each part's decoded destination is staged like a BIN before its erase, so an
  update interrupted in either part is recovered with the BIN writer.

Against the November 19 J2534 log, everything this writer sends from the login
to `80` (3,124 messages, status polls excluded) matches Toyota's byte for
byte; see `TestCUWReplayMatchesToyotaCapture`. Against the November 25
Techstream log of T-0034-18, all 4,180 messages to the TCM and engine loaders
match, including the TCM's `65` and the final `80`; see
`TestCUWReplayMatchesTechstreamWithTCM` (`YOTAFLASH_TCM_REPLAY`). YotaFlash
has not yet run either update on hardware.

With **Virtual ECU** selected, reads, writes and recovery run against a
simulated bench ECM that keeps what you write, so a readback shows it. Its
read and write are deliberately slowed (about 10 s each) so progress is visible.

### CUW updates on the WiCAN Pro

The device menu lists **WiCAN Pro** (two-stage) under *Safest for
flashing*. It flashes in two stages:

1. **Stage**, from this computer. The WiCAN reads each core's identity, and YotaFlash applies
   the gates: a CUW's, or for a BIN the BIN writer's (checksums, and a loader layout that
   matches the running core). You hold to confirm, and the records go to the WiCAN's SD card.
2. **Flash**, on the WiCAN. Its script engine runs
   [`wican/toyota_gen2.be`](../wican/README.md): it arms the ECM, writes, verifies every record
   and ends reprogramming on its own. Once the write is authorized and programming starts,
   neither a dropped connection nor this computer sleeping stops it. A write that fails after the erase is retried in the same power cycle.

The WiCAN needs firmware with the script engine's flash bindings, an SD card, and these Scripts
settings: the script engine on, **Allow reflash** on, and a max runtime of at least
600000 ms for writing or standalone verification, and 1200000 ms to read.
Write confirmation happens before the programming job starts.

- **Picking the entry.** Enter the WiCAN's IP address (`192.168.0.10`) and select **Check**.
  The browser remembers the address, and a `tcp://` or `j2534://` device fills in its host. The
  check reports the WiCAN's firmware, settings and flash lock, and what keeps a run from
  starting. Hovering over the **two-stage** badge explains the two stages.
- **Reads.** **Read** runs on the WiCAN too. It reads the core's flash into its SD card
  (`10 03`, `23 15 01` in 250-byte blocks, `10 01`), then YotaFlash downloads the file and
  checks its size and two word sums of the bytes the WiCAN received. A
  dropped connection only delays the download. Cancel stops the run, since a read commits
  nothing. The ECU sets the pace at 115 ms for each block, so a 2 MiB engine read takes about 16
  minutes, as over any adapter. On November 29, 2026, the CLI read the bench engine this way over
  WiFi in 995 s, byte-identical to its 04B33 image.
- **Diagnostics.** Read IDs, Diagnostics and the console go through the WiCAN's own SLCAN at
  `tcp://<host>:3333` (the Virtual ECU for `virtual`).
- **The address.** Use any network address this computer reaches the WiCAN at. A dropped
  connection costs only the page's view of the run: the run goes on, and reopening the page
  reattaches to it.
  - With its USB role set to `device` (Settings, USB; class NCM), the WiCAN's USB-C port is a
    network link too: the WiCAN is at `192.168.82.1`, and the computer gets `192.168.82.2`
    by DHCP. macOS asks once to allow the accessory. In this role the CH342 serial ports go
    away, so diagnostics use the WiCAN's SLCAN at `tcp://192.168.82.1:3333`.
  - On the bench WiCAN (November 28, 2026), that link uploaded 1.3 MB in 4.7 s, identified both
    cores in 0.9 s, and read IDs over the SLCAN in under 50 ms.
- **BINs.** The entry writes a 1.5 or 2 MiB engine BIN or a 1.25 MiB TCM BIN as YotaFlash's
  BIN writer does, a tune included. The sequence is `3C`, `05`, `75` and the `76` map, then
  `05`, the header record over the last page, the records, and the `55` finalizer, with no
  `17` and no `80`.
  - The script's write sends the BIN writer's frames, one for one, in the simulator: an engine
    tune at 1.5 and 2 MiB, an engine reflash, and a TCM reflash and tune.
  - A BIN's dry run compares its records with `17`, as the throughput check does. On the
    bench ECM, the CLI dry-ran the TCM's own 04072 BIN through the WiCAN: 320 records
    in 30 s, all matching. It then wrote that BIN over the same calibration: the header record,
    320 records in 39.5 s, and an acknowledged `55`. After a power cycle, the TCM identified as
    04072 and set the same DTCs as before, and a second dry run matched all 320 records.
  - Once a BIN's header record is written, the loader takes the destination's password, so a
    recovery after a power cycle preselects it. The script logs `header page erased` and
    `header record written`, and the default follows the last of these.
  - A recovery checks that the loader reports the same 9-byte memory map as the interrupted
    write, as the BIN writer does.
  - A failure before the first erase (the write's `05`) ends with nothing written: power-cycle.
  - A dry run of another image (a tune, an update) finds a difference (`02`) by design and
    reports the path as working.
- **Separate actions.** After loading a valid BIN or CUW, choose **Dry run** or
  **Write ECU**. Dry run compares every record without erase, accepts a complete
  content mismatch (`02`), closes both comparisons with `65`, and finishes.
  Power-cycle afterward before another operation. Write ECU starts its own
  preparation and five-second hold, without a pre-write comparison.
- **The run.** **Write ECU** opens the checklist and the power cycle. The steps then
  read *Check, Confirm, Stage* (stage 1) and *Arm, Flash, Verify* (stage 2):
  - the activity log shows the script's log, and the bar its progress per pass;
  - **Stop on the WiCAN**, before the erase, ends the run with nothing erased; after the erase,
    the part being written still finishes, and a part that has not started does not start;
  - reloading the page reattaches to the run.

How the run ended decides what the result says and what the banner offers.
`pending/wican.json` in the state directory keeps the staged script, the params
and the outcome:

| The script's outcome | Banner |
| --- | --- |
| a part is half-written (`next: recover`) | **Recover**. You say whether the ECM stayed powered. After a power cycle, you also choose the password of its single login: the installed calibration's, or the destination's. It reruns the part from its erase with the files already on the SD card. The WiCAN refuses uploads while it holds its lock. |
| nothing is half-written, but the lock is held | **Release the lock**, after you power-cycle the ECM |
| the TCM is verified, but its `65` went unanswered | **Release the lock**, after you power-cycle the ECM and check that the TCM answers. Never recover. |
| a BIN's records are written, but its `55` finalizer went unanswered | **Release the lock** once a power cycle shows the ECM runs. If it does not boot, recover with the CLI (`-force -password target`). The script asks for the finalizer three times on its own and never erases the written records for it. |
| this computer lost track of the run | **Follow the run** while it goes on. Once it has ended, the page reads its result back, and the banner then follows that result. |
| the WiCAN's lock is idle again | **Forget**. For a record that may hold a half-written part, it asks first. |

The rules:
- Recover rewrites only the part the script named, or the part of the run's last
  phase. A record that names neither goes to the CLI (`yotaflash wican recover -part`).
- Release and Forget never drop the record of a part that may be half-written.
- The ECU state `unknown` under a failed lock means a verified TCM. Neither the page
  nor the CLI recovers it without `-force`.
- While the banner shows, every other write is refused, local or on the WiCAN.
- **Stop on the WiCAN** pressed before the run starts (during the identify run, the
  hold or the upload) keeps it from starting.

With `YOTAFLASH_WICAN_SIM` set to a `wican-flash-sim` built by
`wican/sim/build.sh`, the address `virtual` is a WiCAN running in this
process.
- It runs the real script and the firmware's flash bindings against `sim://`'s
  vehicle, at four times real time.
- The vehicle profile must run a source calibration of the CUW: for example,
  the 2019 profile for T-0022-20.
- A completed write becomes `sim://`'s flash.

| Request | Purpose |
| --- | --- |
| `GET /api/wican/status?device=` | the WiCAN's script engine, flash lock and problems (`problem`, `dry_problem`) |
| `POST /api/read` with `"device"` | read a core on the WiCAN; the read's usual stream and download |
| `GET /api/read/status` | the read a reloaded page reattaches to (running, or ended unseen) |
| `POST /api/read/follow?device=` | take over the read the WiCAN runs (`reading` in `/api/wican/status`) |
| `POST /api/write?route=wican&device=&module=&dry=1` | start an update or a dry run (the CUW in the body) |
| `POST /api/write/stop?job=` and `/api/write/answer?job=` | Stop on the WiCAN; answer the script's question |
| `POST /api/recover?route=wican&powered=&password=&part=` | recover the recorded write (`powered` is `still-powered` or `power-cycled`) |
| `POST /api/wican/follow`, `/release`, `/forget` | the banner's actions |

The same steps run in the CLI (`yotaflash wican`), through the same library
(`internal/wicanjob`). On November 28, 2026, the CLI dry-ran and wrote the
bench ECM's TCM and engine with T-0022-20 through the WiCAN. The page dry-ran the
TCM through the real WiCAN (320 records matching in 30 s). On November 29 it wrote both
cores of T-0022-20 in one run on the WiCAN: the TCM in 70 s with its verify, then the
engine in 2m18s. Both booted and identified.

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

If the ECU explicitly refuses metadata reads, the writer and dry run can resolve
the installed password and metadata from an exact matching stock CUW. It tries
the selected CUW first, then the lookup folders. The live
calibration ID must match the decoded attachment, and the package hash must match
the registry. If the selected CUW does not install the **current** calibration,
keep that calibration's stock package in `~/yotaflash/cuw/` (or
`YOTAFLASH_CUW_DIR`). A source-list entry alone is not a matching attachment.
Any live metadata that could be read must agree with the stock source. The log
marks this as a stock fallback, not a verified live mirror. Timeouts, malformed
replies, missing packages and rejected loader passwords stop the operation.
See the [CUW guide](../cuw/README.md) for lookup details and limitations.
BIN transfer encoding follows its memory-info flag; version-3 journals save
that complete profile and reject changes during recovery. Old version-1/2
journals remain limited to the original 2 MiB `04 97 01` profile.

The last 4 KiB page index is `0x017F` for 1.5 MiB and `0x01FF` for 2 MiB.
It determines both erase commands and CUW verification ranges. CUW manifests
must pair CPU 87 with 1.5 MiB or CPU 86 with 2 MiB; OEM records require the
loader's transformed mode. Decoded BINs support plaintext mode as well.
These Go paths are virtually tested; physical 1.5 MiB write/recovery is unverified.

```sh
go run ./cmd/yotaflash -write -transport serial:///dev/cu.wchusbserialDEVICE -image corrected.bin
go run ./cmd/yotaflash -recover -transport serial:///dev/cu.wchusbserialDEVICE -image corrected.bin
```

The CLI defaults to `~/yotaflash/pending/cli-journal.json`. If an interrupted
write used an explicit `-journal` path, use that same path for recovery.

`-write` also takes a CUW (`-image update.cuw`) and applies it as described in
[CUW updates](#cuw-updates); `-module engine` or `-module transmission`
applies one part. `-recover` with the same CUW recovers an interrupted update
by writing the decoded destination of the part the journal names. A TCM BIN
(`-image tcm.bin`) is written to the TCM, and `-module transmission` on a read
dumps the TCM:

```sh
go run ./cmd/yotaflash -transport serial:///dev/cu.wchusbserialDEVICE -module transmission -out tcm.bin
```

Both operations require typed confirmation. If a write stops after erase
begins, preserve the journal and exact target BIN, cold-boot the same isolated
ECM, and run the recovery command. Recovery uses the journal to match the
image and adapter, then starts programming from erase. A blank loader can
report a blank identity, so keep the same physical ECM connected. After
finalization, cold-boot and compare a full readback with the target.

The Go write and recovery paths are exercised against the CAN-frame simulator.
The Tacoma writer is the hardware-verified reference.

#### Write speed

Writes space consecutive CAN frames 300 µs apart over USB SLCAN and 1 ms apart over TCP
SLCAN. Windows J2534 uses adapter-managed ISO-TP and honors the ECU’s flow control.
For host-managed transports, add `?gap=` to change the spacing, for example
`serial:///dev/cu.wchusbserialDEVICE?gap=1ms`. `-throughput` measures what a cold-booted
ECM's loader accepts without erasing anything:

```sh
go run ./cmd/yotaflash -throughput -transport serial:///dev/cu.wchusbserialDEVICE -image installed.cuw -full
```

The image must be the installed calibration: a BIN, or a CUW whose `-module` part is
installed. After the arm and login, the loader verifies (`17`) 24 records (`-sample`) at
each spacing in `-gaps` (default `1ms,600us,450us,350us,300us,250us`), and `-full` adds a
pass over every record at the fastest spacing that passed. The first failure ends the
run. The ECM then waits in its loaders until it is power-cycled, and runs its calibration
again afterwards. See [frame pacing](../docs/write-findings.md#frame-pacing).

### Standalone full-image dry run

In **Read & Write ECU**, load a BIN or CUW and choose **Dry run**. It compares
every record without erasing. A two-part CUW checks engine, then TCM in one
powered session; `65` closes each comparison and must be acknowledged. The job
then ends and asks for a power cycle before Read IDs or any other operation.
It never presents write confirmation or retains a loader for writing.

A fully framed `02` after the final record means the contents differ and does
not fail the transport check. Timeouts, early mismatches, and malformed or
incomplete replies stop the run. Neither successful nor failed comparisons
create a recovery journal or write flash.

**Write ECU** is independent. Its power-cycle guide precedes identification,
so a preceding dry run cannot leave it stuck trying to identify a loader.
The backend checks the installed identity, asks for a five-second hold, then
arms and programs. It performs no pre-write comparison. CUW writing retains
Toyota's TCM-first order and strict verification after each core is written.

The app rejects the old `verify=1` combined request before opening the adapter,
including requests from stale browser pages. `dry=1` selects standalone
comparison; absent `dry` or `dry=0` selects writing. An older WiCAN job paused
at its combined dry-run/write prompt is cancelled without authorizing a write.

The previously combined retained-loader flow completed a same-calibration
04B33/04072 reflash on the bare bench over J2534 on December 5, 2026. It did not
establish reliability through the truck's gateway and is no longer the app's
workflow. The independent paths are covered by virtual ECU and Berry VM tests.

The CLI also offers a separate verify-only run, which never proceeds to erase.
Use the exact installed image, preferably a verified readback. Start from a cold boot
and select one core. For example, with the installed WiCAN J2534 driver on Windows,

```powershell
.\yotaflash.exe -dry-run -transport "j2534dll://WiCAN" -image installed-tcm.bin -module transmission
```

For host-managed ISO-TP, the CLI default spacing is 1 ms and `-gaps 5ms` selects a
slower comparison. The browser uses the selected transport's default spacing.
Windows J2534 sends complete ISO-TP payloads; host gap settings do not apply, and
it performs one full pass. Host-managed `-throughput` supports spacing sweeps.
The loader compares the supplied records against its flash. A modified tune can
produce a comparison mismatch. After completion or failure, power-cycle the ECM
before starting another operation.

A successful comparison establishes that the tested adapter, driver, connection,
image, and timing completed that pass. Erase, programming, power stability during
programming, and repeatability require separate validation. A transport failure must be investigated before attempting a write; a fully
completed content mismatch is expected when the target differs.

The Windows J2534 transport owns vendor calls on one locked OS thread and drains
incoming frames between sends. Driver or host receive-buffer overflow is reported
as an error. The worker design was informed by GoCAN's J2534 adapter.
[GoCAN source](https://github.com/roffe/gocan/blob/master/adapters/j2534/j2534.go)
