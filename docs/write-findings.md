# Write findings

The open Tacoma bench writer completed stock and one-byte modified 04B83 reflashes,
an 04B83 → 04B82 downgrade, and an 04B82 → 04B83 restore over USB SLCAN. Each image
booted and matched the complete 2 MiB readback. The restore used live metadata from
the installed calibration without a full stock reference.

Interrupted-write recovery was verified on November 20, 2026, using the
`89661-04L50` bench ECM with calibration `89663-04B82-`. The test stopped after
erasing the application. After a cold boot, the loader answered over OBD without
a BOOT-pin connection. The open writer restored the original image over WiCAN
USB SLCAN. Normal diagnostics returned and the full 2 MiB readback matched the
pre-erase dump byte for byte. The Tacoma reference writer also has virtual
coverage for 1.5 MiB engine and 1.25 MiB gearbox writes and recovery.
[Bench recovery evidence](https://github.com/bachajon/tacoma/blob/54b60ba/evidence/bench-recovery-20261120/RESULT.md)

A separate Toyota CUW bench update completed 04B81 → 04B82 and reported the destination
engine CID after ignition cycling. That trace showed a full second transfer for
verification and a distinct completion command. The open writer's bench readback
evidence applies to its own completion path. See [Tacoma bench status](https://github.com/bachajon/tacoma/blob/b393623/README.md#2-writing--verified-on-the-04b83-bench-ecm).

YotaFlash's Go writer supports 1.5 and 2 MiB engine BINs and CPU 87/86 CUW
updates. The installed metadata mirror and native memory range must match the
target size. BIN encoding follows memory-info byte 7 bit `0x80`; OEM CUW records
require transformed mode. Version-3 journals bind recovery to the exact memory
map, including its encoding trailer. Legacy journals retain the original 2 MiB
`04 97 01` profile. Go write and recovery have virtual-ECU coverage, including
04B04; the hardware results above came from the Tacoma reference writer. See the [Go bench commands](../webui/README.md#bench-write-and-recovery).

## Go dynamic-size validation — 2026-11-22

The Go tests cover both 1.5 and 2 MiB BINs in plaintext and transformed mode,
CPU 87/86 CUW selection, interrupted writes, full virtual readback, and journal
compatibility. The real stock 04B04 CUW is a golden fixture (384 flash records;
stock finalizer `55 63 A0 6F B8`). Browser-backend coverage checks that 04B04 is
writable, writes a modified image, and reads it back byte-for-byte. The existing
CI unit and integration groups execute these tests on Linux, macOS and Windows.
Both groups passed locally with `-race`; `go vet` and macOS/Windows-386 builds passed.

An additional run used the TCP J2534 virtual ECU on the Mac. A corrected 04B04
BIN was changed at `0x40000`; the write was deliberately cancelled after 32 KiB,
then restarted using its version-3 recovery journal. The completed capture was
independently decoded using Tacoma's Python LZF decoder:

- 385 records: one separate header plus 384 flash records.
- Erases: `42 01 7F 01 7F FF`, then `42 00 00 01 7F FF`.
- Memory map: `00 00 00 17 FF FF 00 11 00` (plaintext fixture).
- All 1,572,864 transmitted flash bytes matched the modified target.
- Target SHA-256: `f93fb1aa9769b12a5020d611dd637a2d09de635505dee3d5170f1fe851d29119`.
- Modified-target finalizer: `55 64 CC 6E 8C`.

Local capture, interrupted journal, verifier, and result are kept in the Tacoma
research checkout under `wican-transport/flash_capture/go-04b04-dynamic-20261122/`.
That TCP fixture acknowledges and captures transfers; it does not persist flash
or model MCU boot failures. This run proves transport and payload reproduction.
Persistent simulated readback comes from the Go integration tests, not that TCP
fixture. No physical ECU was contacted for this validation.

## Interrupted-write recovery is conditional

Recovery of an interrupted write is **not guaranteed**; whether it works over CAN depends on
how far the write had progressed when it stopped — specifically whether **block 0, the reset
vector, had been rewritten to a valid value**.

- **Interrupt before block 0 is valid (e.g. right after the full erase).** The reset vector
  is blank, so the boot-ROM falls through to its resident native loader, which answers on
  `0x001`/`0x002` over CAN with no arm and no BOOT pin. `-recover` logs in and reflashes.
  This is the November 20 case above.
- **Interrupt after block 0 is valid again (the first blocks reprogrammed).** The boot-ROM
  jumps into the half-written application, which crashes before starting CAN services, so the
  native loader is **never entered**. The ECU powers up drawing normal current but never
  broadcasts, never answers `10 02`, and simply crashes when it receives the `0x001` login
  (`-recover` draws no `0x002` response). This state is **not recoverable over CAN** — it
  needs the chip's hardware serial boot ROM (FLMD0/UART). Reproduced on a 2026-11-21
  interrupted CUW write (blocks `0x000–0x007` written after the erase); full analysis in the
  Tacoma [partial-write recovery notes](https://github.com/bachajon/tacoma/blob/main/docs/research/partial-write-recovery-20261121.md).

**Writer mitigation:** program the reset-vector sector (block 0) **last**, or re-erase it on
failure, so any interruption leaves an invalid reset vector and the cold-boot loader path
stays reachable over CAN. A proposed write order, partial-write flow and live-loader recovery
are in the [safer-write design](safe-write-design.md).

## Overview
The native write path has four parts:
1. a **diagnostic programming session** + a **security unlock** (challenge/response — required for
   writing, never for reading),
2. a **CheckID and memory-info gate** (the writer verifies the loader profile),
3. **native block erase + program** (no RAM "flash kernel" is uploaded on this CPU type), with
4. the two ROM checksums ([checksum-findings.md](checksum-findings.md)) regenerated so the ECU
   accepts the image.

On the physical 04B83 capture, the flash image is transformed in 4 KiB blocks before ZV
compression. The separate first header block is compressed without that transform.

## Transport and addressing

- Main UDS diagnostic pair `0x700` → `0x708`. Loader entry can also probe
  the auxiliary diagnostic pair `0x701` → `0x709`.
- Native CheckID and programming pair `0x001` → `0x002`.
- Gateway entry traffic uses `0x750` / `0x758` for the initial probe and
  `0x720` for `A0 27`. The standalone bench flow tolerates no gateway response.
  A responding legacy gateway requires the complete
  [CUW gateway authentication and mode change](gateway-programming.md), not
  just the seed request. This newly recovered path is virtual-tested only.
- The Go backend handles ISO-TP segmentation and flow control above the
  frame-level CAN transport.

## Loader entry

The Go preflight normally reads and compares both 36-byte metadata copies and
the auxiliary field at `0x3082`. If service `23` explicitly refuses a metadata
read with NRC `11`, `31` or `33`, it can resolve the installed metadata and
password from a registry-authenticated stock CUW using the live `22 F1 81`
calibration ID. Readable blocks must still agree with that stock source;
timeouts, malformed replies and contradictory metadata stop the operation.
Stock-derived mirrors do not establish that the live mirrors match. See the
[CUW fallback requirements](../cuw/README.md#when-installed-metadata-reads-are-blocked).

The target must have valid checksums and a compatible loader layout; a
same-calibration target must match the installed metadata exactly. Native
password acceptance, loader identity and memory-map checks still precede erase.
The bench loader entry then uses the following diagnostic payloads. The
transport adds ISO-TP framing.

```text
750/758 AE E9                    cancel automatic ignition-off when supported
750/758 AE 5F                    gateway preparation (see linked sequence above)
700  10 02                        enter programming session
708  50 02 …
700  27 01                        request seed
708  67 01 <seed:4>
700  27 02 <key:4>                seed XOR 00 60 60 00
708  67 02
720  A0 27                        repeated three times
700  31 01 10 03                  halt the application and enter the loader
```

The timed sequence also addresses any supported auxiliary diagnostic responder.
The writer checks that application broadcasts on `0x1C4` have stopped. A
recovery attempt can enter the target's native loader directly when its
application fails to boot. It still prepares E9 and the gateway, requests
programming sessions from both cores, and unlocks/arms whichever applications
answer. This handles a dead engine with a healthy TCM, or the reverse. Only
session silence is tolerated; explicit refusals and transport errors stop the
attempt. A normal write continues to require the engine and target application.

If the target application is running, Go checks its metadata before loader
entry. Recovery also probes the engine diagnostic address after a quiet boot
window, so an adapter filtering `0x1C4` does not bypass that preflight. The
journal's target, permitted identity, password and memory-map checks still
apply before erase. Recovery starts the journaled image again from erase.

This preparation follows the captured PCMFlash recovery with a fully erased
engine and healthy TCM. Virtual tests cover both engine sizes, TCM recovery,
raw CAN and adapter-managed ISO-TP, full post-boot readback, and failures before
erase. It does not make an unreachable native loader recoverable. WiCAN's
power-cycled recovery uses the same preparation; its still-powered branch
keeps the existing loader session and does not re-arm or re-authenticate.

## CheckID and memory gate

The native login sends several single-frame payloads before reading the
loader acknowledgement. The file password is the four bytes at
`0x1004–0x1007` in a matching engine BIN.

```text
001  00
001  00
001  20 07 01 00 02 00
001  07 00
001  <password:4>
002  3C
002  <loader identity>
001  3C
001  05
001  75
001  76
002  3C
002  00 00 00 1F FF FF 04 97 01
002  3C
```

The writer checks the native identity and all nine memory-info bytes before
erase. The application identity can be blank during recovery. Memory info
starts with the inclusive three-byte addresses `0x000000` and `0x1FFFFF`.
The remaining `04 97 01` bytes identify the bench profile. The high bit
of `0x97` selects transformed flash records.

An earlier PCMflash emulator trace used the alternate trailer `00 11 00`.
Its size check exposed that GetMemoryInfo carries the inclusive end address.
Returning `0x200000` as the end implied a size of `0x200001` and triggered
“Wrong ECU.” The physical bench trace supplied the trailer used by Go.

## Native erase, transfer and finalization

```text
001  05                          readiness poll
002  3C
001  42 01 FF 01 FF FF           erase header region
002  3C
001  5A 56 …                     header record, chunked into application messages
002  3C
001  50                          commit after each acknowledged message
002  3C <status> 3C              three replies
001  42 00 00 01 FF FF           erase code flash
002  3C
001  5A 56 …                     transformed flash records, same per-message commit
…
001  55 <validation:u32be>       finalize after all commits
002  3C
```

The separate 4 KiB transfer header is compressed without the flash substitution.
Its bytes at `0xFE0–0xFE7` come from ROM offsets `0x1004–0x100B`, and its
bytes at `0xFF8–0xFFF` come from `0x101C–0x1023`. The remaining bytes are zero.
Flash records carry 4 KiB pages. The bench flow uses native erase and transfer
commands in place of a downloaded RAM kernel.

## On-wire payload
Each ZV record is split into application messages of at most 1,024 bytes. The loader
acknowledges and commits each message before the next. A commit response contains a leading
acknowledgement, a status byte (`00` done, `40` busy), and a trailing acknowledgement.

The `55` finalizer is the sum of little-endian 32-bit words in the plaintext firmware plus
`0x3D38E359`, reduced modulo 2³² and sent in big-endian order. The 4 KiB transfer header
is excluded. Virtual-ECU captures from PCMflash independently matched this calculation
for 04A61, 04C21, 1.5 MiB 04B04 and 1.25 MiB 04070. See the
[finalizer evidence](https://github.com/bachajon/tacoma/tree/b393623/evidence/2026-11-19-finalizer-families).

## Frame pacing
The native loaders answer flow control with block size 0 and STmin 0, so every 1,024-byte
message goes out as one first frame and 146 consecutive frames. Write time is almost all
consecutive-frame sending: on the 2019 bench ECM, YotaFlash's T-0022-20 update streamed the
engine's write and verify passes as 375,354 frames in 496.5 of 511.7 s, about 1.32 ms
apart, and the loader reported each commit done on its first status poll. YotaFlash then
paused at least 1 ms after every frame, which the macOS timer stretched to 1.15–1.32 ms.
Techstream's T-0034-18 log sends a message in about 40 ms, roughly 0.27 ms per frame,
close to the 500 kbit/s bus's limit.

YotaFlash now schedules each consecutive frame at a fixed time from the first, so timer
overshoot does not add up, and falls back to the current time if sending runs more than
5 ms late. WiCAN's SLCAN firmware drops a frame its 100-frame TX queue cannot take without
reporting it, so a burst must not get far ahead of the bus.

The web UI's standalone dry run reads both installed identities before arming
once, then compares engine and TCM with `17`. It sends `65` (requiring `3C`) and
waits 500 ms after each comparison. The job ends without erase or a write offer;
power-cycle before another operation.

Writing is a separate action with fresh preparation and a five-second hold.
No pre-write comparison runs. CUW updates write and verify the TCM, close it,
then log into the already-armed engine loader to write and verify the engine.

The earlier retained-loader dry-run-to-write flow passed Go/Berry tests and a
same-calibration 04B33/04072 bare-bench reflash on December 5, 2026. It was not
validated through the truck's gateway. The app no longer uses that flow; the
remaining core switch and login are still required by Toyota's write sequence.

On December 4, 2026, the 04B04/04014 bench ECM completed all 384 engine and 320
TCM records over adapter-managed J2534 ISO-TP. Both cores acknowledged `65` and
accepted a fresh login and memory-map query later in the same boot. A second
TCM comparison with one changed byte completed with `02` and also acknowledged
`65`. These tests performed no erase or write; they validate loader handoff and
reentry, including the completed-mismatch case.

`-throughput` measures the loaders without erasing. After the usual arm and login it asks
the loader to verify (`17 <first> <last> FF`) the installed calibration's own records and
streams them at each spacing in `-gaps`. The loader takes `17` with nothing erased, compares
against flash, and answers status `20` while it checks. 2026-11-26, 2019 bench ECM over
WiCAN USB SLCAN, T-0022-20 CUW records, 24 records per spacing and then a full pass:

| Spacing | Engine 04B33, per frame | TCM 04072, per frame |
|---|---|---|
| 1 ms | 1.042 ms | 1.044 ms |
| 600 µs | 650 µs | 650 µs |
| 450 µs | 501 µs | 498 µs |
| 350 µs | 402 µs | 397 µs |
| 300 µs | 354 µs | 344 µs |
| 250 µs | 306 µs | 308 µs |
| 250 µs, every record | 512 records, 1,306,359 bytes, 61.4 s | 320 records, 524,121 bytes, 28.1 s |

Every pass completed and every record matched, so the full passes also confirmed the
installed 04B33 and 04072 against Toyota's images. Per-frame times include the first frames,
flow control and status polls. At 250 µs a CUW update's two passes would stream in about
2 minutes for the engine and 1 minute for the TCM, against 8.5 and 3.2 minutes at the old
pacing. The writer uses 300 µs over USB SLCAN (`serialFrameGap`), which is Techstream's
rate and 20% over the spacing that passed the full passes, and 1 ms over TCP SLCAN. Windows J2534 now sends complete ISO-TP payloads
(protocol 6), with adapter-managed pacing governed by the ECU's flow control.
A host-managed transport's `?gap=` overrides its spacing, for example
`serial:///dev/cu.wchusbserialDEVICE?gap=1ms`. A loader's mismatch report to `17` has not
yet been seen on hardware.

The first write at 300 µs, T-0022-20's TCM part reflashing 04072 on the same ECM over USB
SLCAN (2026-11-26), took 73 s from the arm to `80` on `0x720`: 40 s to erase and write and
32 s for the loader's verify pass, against 3m11s for the same part at the old pacing. A full
readback after a cold boot matched the destination (SHA-256 `76ed9d9a…c380`). The engine
part, reflashing 04B33, then took 2m20s (70 s to erase and write, 70 s to verify) against
8m32s, and its full readback matched too (`ff829349…e659`).

## Evidence by profile
- **Bench-verified on 04B83:** the physical loader entry, identity and memory range, erase and
  transfer sequence, finalizer, reboot and full readback. The status and erase arguments
  observed for this controller do not establish the layout on other ECU variants.
- **Package evidence:** a matching OEM CUW supplies the target image, CPU type, image size,
  and the factory-listed source CIDs. Confirm the actual controller, installed CID,
  memory layout and recovery procedure before adding its write profile.

The [offline tooling](../firmware/README.md) can inspect and prepare matching packages
and report the target profile for further bench validation.
