# Flashing on the WiCAN Pro

`toyota_gen2.be` reflashes the 2GR-FKS ECM's engine and TCM cores from the WiCAN Pro's own
script engine: a Toyota CUW update, or one BIN (an engine or TCM image, a tune included).
It also reads either core's whole flash into the WiCAN's SD card.
Once a run starts, it no longer depends on this computer or its network link. YotaFlash
checks the CUW, identifies the ECU, applies its gates, stages the records on the WiCAN's SD
card, reads each staged file back to compare it, and follows the run. The script uses only the
transport, SD and run bindings: it computes no checksum in C, and an ECU image's own checksums are
corrected on the computer before anything is staged.

The sequence is Toyota's CUW update as `ecu.ProgramCUW` sends it:

1. `10 03` / `23` / `10 01` identity reads.
2. The arm: `27 51` to the gateway, `10 02`, `27` on both cores, `A0 27` three times,
   `31 01 10 03`, then 1.2 s with no `0x1C4`.
3. For each core:
   - the login, `3C`, `76`;
   - `42` erase, the records, and a `17` verify pass;
   - `65` on the TCM.
4. `80` on 0x720.

In the simulator below, the script's write puts the same frames on the bus as
`ProgramCUW` does. `ProgramCUW` matched Techstream message for message, and it has run on the
bench ECMs at 300 µs per frame.

## What the WiCAN needs

- Firmware with the script engine's flash bindings:
  [meatpiHQ/meatpi-components#18](https://github.com/meatpiHQ/meatpi-components/pull/18) and
  [meatpiHQ/wican-fw#1103](https://github.com/meatpiHQ/wican-fw/pull/1103).
- An SD card.
- These settings under Settings, Scripts:
  - **Enabled** on;
  - **Allow reflash** on;
  - **max runtime** at least 600000 ms for standalone verification or writing,
    and 1200000 ms to read. The app asks for write authorization before starting
    the programming job. A verify run or a read never
    commits, so the whole run counts against the budget. The ECU sends one consecutive frame
    about every 3 ms whatever the flow control asks, 115 ms for each 250-byte block, so a
    2 MiB engine read takes about 16 minutes on the WiCAN as over any adapter.

## Use

The web UI runs the same steps: pick **WiCAN Pro** (two-stage) in the device menu
and choose a CUW in **Read & Write ECU** (see
[the web UI's guide](../webui/README.md#cuw-updates-on-the-wican-pro)). The CLI:

Cold-boot the ECM before `verify` or `write`, because the arm only works then. Both modes
leave the ECM in its loaders, so power-cycle it afterwards.

```bash
yotaflash wican identify -device <wican-ip> -image "cuw/T-0022-20 - 04B33.cuw" -module transmission
```

```bash
yotaflash wican verify -device <wican-ip> -image "cuw/T-0022-20 - 04B33.cuw" -module transmission
```

```bash
yotaflash wican write -device <wican-ip> -image "cuw/T-0022-20 - 04B33.cuw" -module transmission
```

- **`identify`** reads each core's identity block. The CUW gates must accept it.
- **`verify`** arms the ECM and logs in. The part's loader then compares the records with its
  flash (`17`). Nothing is erased. `-verify any` also accepts status `02`, a difference, which
  still proves the transfer. Both parts can be checked in one powered session:
  engine first, then TCM, with each completed comparison closed by an acknowledged
  `65`. The web UI's standalone dry run requests one native 4 KiB comparison at a time and
  renders a compact match/different/not-checked map; it remains read-only and does not use
  that slower detail mode for a write's preflight. Standalone CLI verification remains
  read-only.
- **`write`** asks you to type WRITE. It saves the job next to the CUW for a recovery.
  `flash_commit()` comes just before the first erase. Leave out `-module` to program every part
  of the CUW, the TCM first.
- **`recover -journal <job> [-part engine|transmission]`** reruns an interrupted part with the
  same staged files. Without `-force` it runs only while the WiCAN holds a failed write's lock
  and the ECU isn't reported untouched. It asks whether the ECM stayed powered:
  - **yes:** it reaches the logged-in loader with a status poll;
  - **no:** it prepares ignition control and the gateway, then unlocks and arms any
    healthy application. A dead engine does not prevent preparation of a healthy TCM,
    and a dead TCM does not prevent preparation of a healthy engine. Only session
    silence is optional; refusals stop recovery before erase. It then logs in once
    to the loader that a blank application leaves running. That loader
    may name the installed calibration, the destination, or nothing. Nobody knows yet which
    password such a loader takes after an update, so the single login sends the installed one
    (`-password installed`, the default). If that gets no answer, nothing is erased; after the
    next power cycle, try `-password target`.
- **`read [-module engine|transmission] [-size auto|1.28M|1.5M|2M] -out <file>`** reads a
  core's flash on the WiCAN: `10 03`, `23 15 01` in 250-byte blocks, `10 01`, with no arm and
  no cold boot. The WiCAN appends the image to `/sd/yotaflash/<job>/<part>-read.bin` 16 KB at a
  time and logs the size and two word sums of the bytes it received (Fletcher's, over 32-bit
  words, in Berry). YotaFlash then downloads the file and checks both. A `7F 23 7F` (the ECU left
  its extended session)
  enters `10 03` again. Ctrl-C stops the run. In the web UI, **Read** reads this way while
  **WiCAN Pro** is picked.
- **`follow`** re-attaches to the WiCAN's current or last run, for example after this computer
  lost track of it.
- **`release`** leaves a failed flash's lock once the ECM holds a complete image. It asks you
  to type RELEASE.

If a write fails after its erase, **keep the ECM powered**. The script waits up to 5 minutes
for the loader, then tries again, up to two more times:
- a failure before every record is written starts again from the erase;
- a failure in the verify pass verifies again;
- a verify that finds a difference (`02`) starts again from the erase;
- the TCM's `65` is asked again on its own, and a verified image is never erased for it.

Each failure after the commit ends with the script's next step, and the CLI prints it:
- **recover:** the part is half-written;
- **power-cycle, then release:** nothing is half-written;
- **check the TCM:** it is verified, but its `65` went unacknowledged. Never recover in this
  case. A power cycle with a
half-written image can leave the ECM unreachable over CAN (see tacoma's
`docs/research/partial-write-recovery-20261121.md`).

Stop before the commit ends the run with nothing erased. After the commit, Stop only keeps a
part that has not started from starting: a two-part job stops after the TCM and leaves the
engine untouched.

A long run keeps about 1.7 MB of Berry heap at most. It collects garbage on its own every 16
records, because the WiCAN's PSRAM is too small for Berry's own collection to run in time (see
meatpi-components' script_engine README, "Memory in a long pass").

## Proven and not

| | |
|---|---|
| Frames of a write (TCM, engine, both; T-0022-20) | identical to `ProgramCUW` in the simulator |
| `ProgramCUW` itself | on hardware: T-0023-20, T-0034-18 (both parts), T-0022-20 TCM and engine at 300 µs |
| `17` verify-only pass, its `02` mismatch | on hardware (YotaFlash's probes) |
| This script on a WiCAN: `identify`, TCM `verify` (T-0022-20, 04072 over 04072) | on hardware: TCM matches, 320 records in 33 s at 300 µs |
| This script on a WiCAN: TCM `write` (T-0022-20, 04072 over 04072) | on hardware: erase and records 42.7 s, `17` 33.8 s; the TCM boots and identifies afterwards |
| This script on a WiCAN: engine `verify` (T-0022-20, 04B33 over 04B33) | on hardware: engine matches, 512 records in 68 s at 300 µs; lowest PSRAM free 816,588 B |
| This script on a WiCAN: engine `write` (T-0022-20, 04B33 over 04B33) | on hardware: erase and records 68.8 s, `17` 69.0 s, all 512 match; the engine boots and identifies afterwards; lowest PSRAM free 772,308 B |
| A BIN dry run on a WiCAN: TCM 04072 BIN over 04072 (`3C`, `76`, `17` over the BIN's records) | on hardware: TCM matches, 320 records in 30 s at 300 µs; memory map `00000013FFFF049E01` |
| A BIN write (ProgramBIN's sequence: `05`, header record, records, `55`) | identical to `ProgramBIN` in the simulator (engine 1.5/2 MiB, TCM) |
| A BIN write on a WiCAN: TCM 04072 BIN over 04072 | on hardware: header 0.14 s, erase and 320 records 39.5 s, `55` acknowledged; the TCM boots and identifies afterwards, and a BIN dry run on the next cold boot matches all 320 records |
| A BIN write on a WiCAN: engine | **not yet** |
| A BIN's in-session retry from `05` | **assumed**: `VirtualProgram.Restartable` |
| The web UI's WiCAN route | on hardware: a TCM dry run (T-0022-20) matches, 320 records in 30 s; the two-part write below was started from the page |
| A dry run of both parts in one power cycle | December 4, 2026 bench test over J2534: both full comparisons and subsequent loader logins succeeded after closing comparisons with `65`. WiCAN device-mode sequencing is covered by the Berry simulator; the earlier November 29 failure omitted `65`. |
| Both parts of a write in one power cycle on a WiCAN | on hardware (T-0022-20 from the page, November 29, 2026): TCM erase and records 39.7 s, verify 30.7 s, `65`; the engine records loaded in 11.5 s, then its login; engine erase and records 68.8 s, verify 68.9 s; both cores boot and identify, with the same trouble codes as before |
| Writing a part again in the same power cycle | **assumed**: `VirtualProgram.Restartable`, never seen on a loader |
| `recover` | **simulator only** |
| Berry heap under the WiCAN's PSRAM | simulator, capped at 2.0 MB (peak 1.67 MB for T-0022-20's two parts) |
| `read` | simulator: engine 2 MiB and TCM byte-exact, a session drop, Stop; heap peak 174 KB. On hardware: the bench engine's 2 MiB over WiFi in 995 s on the WiCAN, size found, no block asked twice, byte-identical to its 04B33 image. A TCM read has not run on hardware yet |
| The script with no checksum or request bindings (meatpi-components#18 at `1754b05`: 18 `flash_*` bindings) | on hardware (ELF `c5ab550223db82a9`, November 29, 2026): T-0022-20 written to both cores in one run (TCM 39 s plus a 30 s verify, engine 68 s plus 69 s), both boot and identify with the same trouble codes; an engine read of 2 MiB in 1002 s, its word sums matching the download |

## The simulator

`sim/` builds `wican-flash-sim` from a meatpi-components checkout. It compiles the Berry VM
and the firmware's own flash binding files unchanged. In place of the ISO-TP sessions, the
run state, the SD card and the clock it puts host stand-ins, and the CAN bus runs over stdin
and stdout. The tests in `internal/wicanjob` drive it against `ecu.VirtualProgram`.

```bash
wican/sim/build.sh ~/esp/wican-build/meatpi-components ~/esp/wican-build/wican-fw-flash/managed_components/espressif__cjson/cJSON /tmp/wican-flash-sim
```

```bash
YOTAFLASH_WICAN_SIM=/tmp/wican-flash-sim go test ./internal/wicanjob/
```

The records file format (`YFR1`) and every param are described at the top of `toyota_gen2.be`.
