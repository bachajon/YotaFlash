# Write findings — protocol documented in full; no writer shipped

**Status: the write path is documented here in full and reproduced against a software emulator.
It has never been run on real hardware, and this repo ships no writer tool.** Writing is
destructive — a wrong step bricks the ECU.

## Overview
Writing a modified calibration to this ECU generation is:
1. a **diagnostic programming session** + a **security unlock** (challenge/response — required for
   writing, never for reading),
2. a **CheckID + memory-info gate** (the ECU confirms the file matches it),
3. **native block erase + program** (no RAM "flash kernel" is uploaded on this CPU type), with
4. the two ROM checksums ([checksum-findings.md](checksum-findings.md)) regenerated so the ECU
   accepts the image.

Calibration data crosses the wire as **compressed plaintext** (liblzf) behind a small header —
there is no extra scrambling to undo.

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
→ 5A 56 <block data …>     ← 3C          program block; payload = liblzf-compressed plaintext
  … repeat 5A56 blocks …
```

## On-wire payload
The flashed image is **liblzf-compressed plaintext**, carried in the `5A56` blocks behind a small
header block. Reassembling the `5A56` stream, decompressing, and dropping the header yields the
exact image written — byte-for-byte the input, except the regenerated checksum field.

## Confirmed vs. tentative
- **Confirmed / live-validated:** transport + CAN ids, the `0x27` key (`seed XOR 00606000`), the
  identify step, the CheckID password ack, the memory-info end-address gate (`1F FF FF`), the
  `0x720` `E0 27` echo, and the liblzf-plaintext payload. The full sequence runs green against the
  emulator.
- **Tentative (a single clean real capture would pin these):** the exact `42 …` erase arguments,
  the `5A56` auth/signature layout, and the `50` status byte.

## Why no writer is shipped here
The protocol is documented above; a **turnkey writer is not**, and won't be until it is validated
on hardware that is safe to brick — a spare/bench ECU, or by passively capturing a genuine update —
**never on a daily-driven vehicle**. Documenting a protocol and handing out a one-click flasher are
different things; this repo does the first, not the second.
