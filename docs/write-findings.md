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

YotaFlash's Go CLI implements same-calibration 04B82 and 04B83 writes for
the 2 MiB engine profile with trailer `04 97 01`. Go write and recovery
have virtual-ECU coverage. The hardware results above came from the Tacoma
reference writer. See the [Go bench commands](../webui/README.md#bench-write-and-recovery).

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
- The Go backend handles ISO-TP segmentation and flow control above the
  frame-level CAN transport.

## Loader entry

The Go preflight reads and compares both 36-byte metadata copies and the
auxiliary field at `0x3082`. It requires a checksum-valid target for the
same calibration. The bench loader entry then uses the following diagnostic
payloads. The transport adds ISO-TP framing.

```text
750  5F 02 27 51 [padding]        extended-address gateway probe shown as a CAN frame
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
recovery attempt can enter the native loader directly when the application
fails to boot. If the application is running, Go checks its metadata and
uses the normal loader entry.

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

## Evidence by profile
- **Bench-verified on 04B83:** the physical loader entry, identity and memory range, erase and
  transfer sequence, finalizer, reboot and full readback. The status and erase arguments
  observed for this controller do not establish the layout on other ECU variants.
- **Package evidence:** a matching OEM CUW supplies the target image, CPU type, image size,
  and the factory-listed source CIDs. Confirm the actual controller, installed CID,
  memory layout and recovery procedure before adding its write profile.

The [offline tooling](../firmware/README.md) can inspect and prepare matching packages
and report the target profile for further bench validation.
