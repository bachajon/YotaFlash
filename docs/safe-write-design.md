# Safer writes and interrupted-write recovery

Status: design proposal. Nothing here is implemented yet. The hardware questions that block
it are listed at the end.

## Why a partial write can strand the ECU

A full write erases all 512 4 KiB blocks, then streams them in order. Block 0 holds the reset
vector and is among the first records written. If the write stops after block 0 lands, the
reset vector is valid again but the application behind it is incomplete. Removing power at
that point makes the boot-ROM start that application instead of the native loader. The loader
is then unreachable over CAN, and recovery needs the chip's serial boot ROM. See
[write findings](write-findings.md#interrupted-write-recovery-is-conditional) and the Tacoma
[partial-write recovery notes](https://github.com/bachajon/tacoma/blob/main/docs/research/partial-write-recovery-20261121.md).

## 1. Recover from the live loader before removing power

While a write is running, the application has already been armed out of the way and the
native loader is in control. Toyota's CPU-type-86 parameters set `IGOffRetriableFlag = 1`: the
OEM tool expects to retry after an ignition cycle, which in a vehicle leaves B+ connected.

- After a failed or interrupted write, keep the ECU powered and keep the journal.
- Reconnect and send bare status polls on `0x001` (`3C`, then `05`) before anything else.
- If the loader answers, erase again and rewrite the image in that session.
- Remove power only as a last resort. It recovers only while block 0 is still blank.

Today `-recover` asks the operator to power the ECU on and then goes straight to the native
login, which assumes a cold boot. It should look for a live loader first.

## 2. Read, diff, then erase and write only changed blocks

Tunes and other same-calibration edits change a few blocks. Write only those.

1. Read the full image. Require a coherent read that matches the expected calibration; it is
   both the diff baseline and a health check.
2. Compare installed and target images per 4 KiB block. Always include block 3, which holds
   the ROM checksums at `0x3080`/`0x3084`, recomputed over the full target image.
3. For each contiguous run of changed blocks, send `42 <first> <last> FF` and then that run's
   records in order. Records carry no address and fill the erased range from its first block.
4. Finish with `55`, computed over the full target image, and read back the changed blocks.

Each skipped block already equals the target, so the flash ends up identical to the target
image and its checksums hold. A tune never erases block 0, block 1 (identity and password) or
the operating system. An interruption then leaves an ECU that still boots and answers on OBD.

Every changed block still needs an erase, because programming only moves bits from 1 to 0.
Renesas automotive flash commonly adds per-word ECC, which would also forbid reprogramming a
word without an erase. That is not verified for this chip.

## 3. Full writes: write block 0 last

A cross-calibration update changes most blocks, so a diff saves little. Order the write so the
reset vector stays blank until the rest of the image is in place:

1. `42 00 00 00 00 FF` erases block 0. The reset vector is now blank.
2. `42 00 01 01 FF FF` erases blocks 1–`0x1FF`; then write their 511 records.
3. `42 00 00 00 00 FF` erases block 0 again to position the write; then write its record.
4. Finalize with `55` and verify.

An interruption before step 3 finishes leaves block 0 blank, so the loader comes up on the next
boot even after a full power removal.

## Open hardware questions

These need a working bench ECM. The virtual ECM encodes our own assumptions and cannot answer
them.

- Does `42` accept a middle range, with a first block other than 0 or the last block?
- Does the loader accept an erase with no write before the next erase, and an erase of a block
  that is already blank?
- Does `55` validate a session that never erased the full range?
- Does a live loader answer `3C`/`05` after the host disconnects, and how long does it wait?
- Does the loader survive IGSW off while B+ stays on?

Hardware evidence so far: the Tacoma reference writer already sends `42 01 FF 01 FF FF` and one
record before each full write. A non-zero first block, positional placement and two
erase/write cycles per session have therefore worked on the bench. Toyota's own CPU-86 writer
only ever erases a prefix from block 0.
