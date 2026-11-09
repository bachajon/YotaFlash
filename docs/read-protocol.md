# Reading a Denso Gen-2 (RH850) ECU over OBD-II

The full internal flash of these ECUs can be read over the OBD-II port with stock UDS
(ISO 14229) services. No vendor tool, no bootloader kernel, no security unlock, no password.
This is the protocol the reference reader in [`../reader/`](../reader/) implements.

## Diagnostic pair
- **Engine ECU:** request `0x700`, response `0x708` (11-bit CAN, ISO-TP / ISO 15765-2).
- The automatic-transmission controller answers on a different pair and is a separate target.

## Sequence
1. `10 03` — DiagnosticSessionControl → **Extended Session** (positive reply `50 03 …`).
2. Keep the session alive with suppressed TesterPresent `3E 80` during the read.
3. Loop `23 15 01 <AAAAAAAA> <LL>` — **ReadMemoryByAddress**:
   - ALFID `0x15` means a **5-byte address** (1-byte region/bank prefix `01` + a 4-byte offset)
     and a **1-byte length**.
   - `LL` up to `0xFA` (250) bytes per request.
   - Positive reply is `63 <data…>`.
   - Walk the offset from `0x000000` to the end of flash.
4. `10 01` — back to Default Session.

## Flash window
The protocol is identical across the Gen-2 chips; only the size differs — **1.28 MB, 1.5 MB, or
2 MB**. See [compatibility.md](compatibility.md).

## Why it is safe
`10 03`, `3E`, `23`, `10 01` are read / session-control services. **None erase or program
flash**, so a read cannot brick the ECU. Reading is non-destructive and can be done on the
vehicle (key ON, engine OFF, battery maintainer recommended). Writing is a separate, different
sequence and is not part of this tool — see [write-findings.md](write-findings.md).
