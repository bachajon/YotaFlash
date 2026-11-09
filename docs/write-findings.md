# Write findings (documented; NOT implemented, NOT verified)

**Status: reproduced in a software emulator only — never run against real hardware. No writer is
published.**

What we understand about the write path on this ECU generation:

- Writing uses **native block erase + program** over the same diagnostic session, after a
  **security handshake** (a challenge/response unlock — required for writing, never for reading).
- Calibration data crosses the wire as **compressed plaintext** with a small header — there is no
  additional scrambling to undo.
- The two ROM checksums (see [checksum-findings.md](checksum-findings.md)) must be regenerated for
  the ECU to accept the image.

We have reproduced this full sequence against a **software emulator** — a controlled, offline
stand-in — producing a clean "completed" result. **That is not proof it works on a real ECU**,
and writing is destructive: a wrong step can brick the unit.

## Why there is no writer here
We will not ship a writer we have not validated on hardware. The validation is to be done on a
**spare/bench ECU**, or by **passively capturing** a genuine update — **never on a daily-driven
vehicle**:

- **Passive capture.** Record a genuine factory-style calibration update on the bus *without
  transmitting*, and confirm our understanding against it.
- **Bench write.** Perform a controlled write into a sacrificial bench/mule ECU.

A validated, open writer — together with the checksum tool — will be released once, and only
once, that is done.
