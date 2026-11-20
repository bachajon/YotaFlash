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
pre-erase dump byte for byte. The 1.5 MiB engine and 1.25 MiB gearbox recovery
paths have virtual-ECU coverage. [Bench recovery evidence](https://github.com/bachajon/tacoma/blob/54b60ba/evidence/bench-recovery-20261120/RESULT.md)

A separate Toyota CUW bench update completed 04B81 → 04B82 and reported the destination
engine CID after ignition cycling. That trace showed a full second transfer for
verification and a distinct completion command. The open writer's bench readback
evidence applies to its own completion path. See [Tacoma bench status](https://github.com/bachajon/tacoma/blob/b393623/README.md#2-writing--verified-on-the-04b83-bench-ecm).

## Overview
Writing a modified calibration to this ECU generation is:
1. a **diagnostic programming session** + a **security unlock** (challenge/response — required for
   writing, never for reading),
2. a **CheckID + memory-info gate** (the ECU confirms the file matches it),
3. **native block erase + program** (no RAM "flash kernel" is uploaded on this CPU type), with
4. the two ROM checksums ([checksum-findings.md](checksum-findings.md)) regenerated so the ECU
   accepts the image.

On the physical 04B83 capture, the flash image is transformed in 4 KiB blocks before ZV
compression. The separate first header block is compressed without that transform.

## Transport & addressing
- **ISO-TP (ISO 15765-2) over CAN.** The interface assembles ISO-TP; the ECU sees whole UDS messages.
- Main UDS diagnostic pair: request **`0x700`** → response **`0x708`** (response id = request id **+ 8**).
- Auxiliary channels:
  - **CheckID / native-write channel: request `0x001` → response `0x002`** — mapping is **+1**, not +8.
  - **Gateway `0x720`:** an `A0 27` probe must be echoed back as **`E0 27`** (+0x40 on byte 0).
  - `0x750`: a capability probe — answer a negative response (`7F …`) so the tool falls back.

## Security unlock (`0x27`)
`key = seed XOR 00 60 60 00` (4-byte seed/key). No AES on this ECU; the unlock is this one step.

In the sequences below, `→` = tester→ECU, `←` = ECU→tester; all bytes are hex.

### Phase 1 — UDS front end (on `0x700` / `0x708`)
```text
→ 10 02                              enter programming session
← 50 02 00 32 01 F4
→ 27 01                              request seed
← 67 01 SS SS SS SS                  4-byte seed
→ 27 02 KK KK KK KK                  key = seed XOR 00606000
← 67 02                              unlocked
→ 22 F1 81                           identify running calibration id (must match the file)
← 62 F1 81 01 <cal id bytes> 00
→ 3E 80                              TesterPresent keep-alive (suppressed reply)
```
A calibration-id mismatch at `22 F1 81` is what the tool reports as **"Wrong ECU."**

### Phase 2 — CheckID + memory-info gate (on `0x001` → `0x002`)
The tool streams the file's location words and a **4-byte file password** as single frames
*without reading between them*, then reads the ECU's ack only after the password. Then it probes
the memory layout:
```text
→ … location words … (no per-frame ack)
→ <4-byte file password>
← 3C <software-id string>            3C = ack; software-id = the ECU part-number string from the image
→ 05            ← 3C
→ 75            ← 3C
→ 76            ← 3C <memory-info> 3C   the probe that returns the layout AND opens the write gate
```
`memory-info = 00 00 00  1F FF FF  00  11  00`
- bytes **[3..5] = the END address = `0x1FFFFF`.** The tool computes `size = end + 1 = 0x200000`
  (2 MB) and requires it to equal the expected flash size — so report the **end address**, not the
  size (reporting `20 00 00` gives `0x200001 ≠ 0x200000` → "Wrong ECU").
- byte [7] = `0x11` = a CPU identifier; bytes [0..2] = base = `0`.

### Phase 3 — native erase + program (on `0x001`)
This CPU type has **no `0x34/36/37` RAM-kernel download** — the write is native block erase +
program. After the `76` gate passes, the tool streams (ack each with `3C`, except `50`):
```text
→ 42 01 FF 01 FF FF        ← 3C          prepare / erase
→ 5A 56 <block table / auth: file password + signature>   ← 3C
→ 50                       ← 3C <status> 3C   completion/status poll
→ 5A 56 <block data …>     ← 3C          transformed flash data framed as ZV
  … repeat 5A56 blocks …
```

## On-wire payload
Each ZV record is split into application messages of at most 1,024 bytes. The loader
acknowledges and commits each message before the next. A commit response contains a leading
acknowledgement, a status byte (`00` done, `40` busy), and a trailing acknowledgement.

The `55` finalizer is the sum of little-endian 32-bit words in the plaintext firmware plus
`0x3D38E359`, reduced modulo 2³² and sent in big-endian order. The 4 KiB transfer header
is excluded. Virtual-ECU captures from PCMflash independently matched this calculation
for 04A61, 04C21, 1.5 MiB 04B04 and 1.25 MiB 04070. See the
[finalizer evidence](https://github.com/bachajon/tacoma/tree/b393623/evidence/2026-11-19-finalizer-families).

## Confirmed vs. tentative
- **Bench-verified on 04B83:** the physical loader entry, identity and memory range, erase and
  transfer sequence, finalizer, reboot and full readback. The status and erase arguments
  observed for this controller do not establish the layout on other ECU variants.
- **Package evidence:** a matching OEM CUW supplies the target image, CPU type, image size,
  and the factory-listed source CIDs. Confirm the actual controller, installed CID,
  memory layout and recovery procedure before adding its write profile.

The [offline tooling](../firmware/README.md) can inspect and prepare matching packages
and report the target profile for further bench validation.
