#!/usr/bin/env python3
"""Read the full internal flash of a Toyota/Lexus Denso Gen-2 (RH850) engine ECU over
OBD-II CAN, on macOS / Linux / Windows, using only the Python standard library.

The read is stock UDS on the engine ECU's diagnostic pair (request 0x700, response 0x708):

    10 03                          enter Extended Session
    23 15 01 <4-byte off> <len>    ReadMemoryByAddress, looped across the flash window
    10 01                          back to Default Session

No bootloader kernel, no SecurityAccess, no password. See docs/read-protocol.md.

READ-ONLY and non-destructive: only 10 03 / 3E / 23 / 10 01 are ever sent. None of them
erase or program flash, so a read cannot brick the ECU. (Writing is a separate, different
sequence and is not part of this tool.)

Bring any CAN interface that can carry ISO-TP on the OBD-II port -- an SLCAN adapter over
WiFi or USB, or a J2534 pass-thru you already own (supply its driver). This tool does not
ship or favor any particular interface; the choice is yours.

    python3 read_ecu.py -t tcp://192.168.0.10:3333 -o dump.bin        # SLCAN over WiFi
    python3 read_ecu.py -t serial:///dev/cu.usbserial10 -o dump.bin   # SLCAN over USB
    python3 read_ecu.py --self-test                                   # offline, no hardware

Flash size varies by ECU chip (same protocol): 1.28 MB / 1.5 MB / 2 MB. Pick with
--size (default 2M) or give an explicit --end. See docs/compatibility.md.
"""
from __future__ import annotations

import argparse
import hashlib
import sys
import time

from isotp import IsoTp, IsoTpError
from link import open_link

REQ_ID, RESP_ID = 0x700, 0x708
REGION = 0x01                       # 1-byte region/bank prefix inside the 5-byte address
BLOCK = 0xFA                        # 250 bytes per ReadMemoryByAddress request

# Gen-2 RH850 flash sizes. The read protocol is identical across all of them; only the end
# offset changes. (Chip -> size, for reference: D76F0199 = 1.28 MB, D76F0196/0198 = 1.5 MB,
# D76F0219 = 2 MB.)
FLASH_SIZES = {"1.28M": 0x140000, "1.5M": 0x180000, "2M": 0x200000}
DEFAULT_SIZE = "2M"


class ReadCancelled(Exception):
    """Raised by dump() when should_cancel() returns True (used by the web UI to stop a read)."""


def read_block(tp: IsoTp, off: int, length: int, retries: int = 6, timeout: float = 2.0) -> bytes:
    """One ReadMemoryByAddress: 23 15 01 <4-byte big-endian offset> <1-byte length> -> 63 <data>.
    Resilient to transient ISO-TP timeouts (a slow Flow Control over WiFi): the whole block is
    re-sent rather than aborting the dump. A genuine negative response (7F 23 xx) still aborts."""
    req = bytes([0x23, 0x15, REGION]) + off.to_bytes(4, "big") + bytes([length])
    last: Exception | None = None
    for _ in range(retries):
        try:
            replies = tp.request(REQ_ID, req, timeout=timeout)
        except IsoTpError as e:                 # no FC / CF timeout: a transient, retry the block
            last = e
            time.sleep(0.1)
            continue
        for m in replies:
            if m.negative:
                raise RuntimeError(f"ECU refused read at 0x{off:06X}: {m}")
            if m.data[:1] == b"\x63":
                data = m.data[1:]
                if len(data) == length:
                    return data
                last = RuntimeError(f"short read at 0x{off:06X}: got {len(data)}, wanted {length}")
                break
        else:
            last = RuntimeError(f"no 0x63 response at 0x{off:06X}")
        time.sleep(0.05)
    raise RuntimeError(f"read failed at 0x{off:06X} after {retries} tries ({last})")


def dump(tp: IsoTp, start: int = 0x000000, end: int = 0x200000, block: int = BLOCK,
         progress: bool = True, on_progress=None, should_cancel=None) -> bytes:
    """Enter Extended Session, read [start, end) in `block`-sized ReadMemoryByAddress requests,
    return to Default Session, and return the assembled image.

    on_progress(done, total, rate_kib) -- optional callback, invoked at ~64 KiB intervals (for a
    GUI/web UI to show progress). should_cancel() -> True aborts with ReadCancelled, after the ECU
    is returned to the default session."""
    r = tp.request(REQ_ID, b"\x10\x03", timeout=2.0)
    if not r or r[0].negative or r[0].data[:2] != b"\x50\x03":
        raise RuntimeError(f"could not enter Extended Session (10 03): {r or 'no reply'}")

    image = bytearray(end - start)
    t0 = time.monotonic()
    off = start
    try:
        with tp.keepalive(REQ_ID):      # 3E 80 in the gaps; back-to-back reads also hold S3 open
            while off < end:
                if should_cancel is not None and should_cancel():
                    raise ReadCancelled()
                length = min(block, end - off)
                image[off - start: off - start + length] = read_block(tp, off, length)
                off += length
                if (off % (64 * 1024) < block) or off >= end:
                    done = off - start
                    rate = done / max(time.monotonic() - t0, 1e-6) / 1024
                    if on_progress is not None:
                        on_progress(done, end - start, rate)
                    if progress:
                        print(f"\r  {done:>8}/{end - start} B ({100 * done / (end - start):5.1f}%)"
                              f"  {rate:6.1f} KiB/s", end="", file=sys.stderr, flush=True)
    finally:
        try:
            tp.request(REQ_ID, b"\x10\x01", timeout=1.0)   # always return to default session
        except Exception:                                  # noqa: BLE001 - best-effort cleanup
            pass
    if progress:
        print(file=sys.stderr)
    return bytes(image)


IDENTITY_DIDS = {
    0xF190: "VIN",
    0xF187: "Part number",
    0xF18C: "ECU serial",
    0xF194: "Software version",
    0xF195: "Software calibration",
    0xF191: "Hardware version",
    0xF181: "Active calibration",
}


def _ascii(b: bytes) -> str:
    s = "".join(chr(c) if 32 <= c < 127 else "" for c in b)
    return s if len(s) >= max(1, len(b) // 2) else ""


def identify(tp: IsoTp, dids=None) -> dict:
    """Read UDS identification DIDs (0x22) in an extended session; non-destructive. Returns
    {"F190": {"name": "VIN", "hex": "...", "ascii": "..."}, ...} for the DIDs that answer."""
    dids = dids or IDENTITY_DIDS
    out: dict = {}
    tp.request(REQ_ID, b"\x10\x03", timeout=2.0)
    try:
        with tp.keepalive(REQ_ID):
            for did, name in dids.items():
                key = did.to_bytes(2, "big")
                try:
                    replies = tp.request(REQ_ID, b"\x22" + key, timeout=1.5)
                except Exception:                      # noqa: BLE001 - a DID that times out is just skipped
                    continue
                for m in replies:
                    if not m.negative and m.data[:1] == b"\x62" and m.data[1:3] == key:
                        raw = m.data[3:]
                        out[f"{did:04X}"] = {"name": name, "hex": raw.hex(), "ascii": _ascii(raw)}
                        break
    finally:
        try:
            tp.request(REQ_ID, b"\x10\x01", timeout=1.0)
        except Exception:                              # noqa: BLE001
            pass
    return out


def self_test() -> int:
    """Offline end-to-end check against a simulated ECU (no hardware, no car)."""
    import os
    from selftest import SimEcuLink
    img = os.urandom(5003)
    got = dump(IsoTp(SimEcuLink(img)), 0, len(img), block=250, progress=False)
    ok = got == img
    print(f"self-test: dumped {len(got)} bytes, byte-exact = {ok}")
    return 0 if ok else 1


def main() -> int:
    ap = argparse.ArgumentParser(description="Open-source Denso Gen-2 (RH850) OBD flash reader.")
    ap.add_argument("-t", "--transport", default="tcp://192.168.0.10:3333",
                    help="tcp://host:3333 (SLCAN/WiFi) | serial:///dev/... (SLCAN/USB) | "
                         "j2534://host:6809 (WiCAN TCP) | j2534dll://Driver key (Windows). "
                         "Default: %(default)s")
    ap.add_argument("-o", "--out", default="ecu_dump.bin")
    ap.add_argument("--size", choices=sorted(FLASH_SIZES), default=DEFAULT_SIZE,
                    help="flash size by ECU chip (default: %(default)s); overridden by --end")
    ap.add_argument("--start", type=lambda x: int(x, 0), default=0x000000)
    ap.add_argument("--end", type=lambda x: int(x, 0), default=None,
                    help="explicit end offset, exclusive; overrides --size")
    ap.add_argument("--block", type=lambda x: int(x, 0), default=BLOCK)
    ap.add_argument("--expect-sha256", default="",
                    help="optional: compare the dump's SHA-256 to this hex digest")
    ap.add_argument("--self-test", action="store_true", help="offline test against a simulated ECU")
    args = ap.parse_args()

    if args.self_test:
        return self_test()

    end = args.end if args.end is not None else FLASH_SIZES[args.size]
    print(f"reading 0x{args.start:06X}..0x{end:06X} over {args.transport} "
          f"(key ON, engine OFF, battery maintainer on) ...", file=sys.stderr)
    with open_link(args.transport) as link:
        # generous N_Bs / N_Cr so WiFi jitter on a long dump does not trip a timeout
        image = dump(IsoTp(link, n_bs=3.0, n_cr=2.0), args.start, end, args.block)
    with open(args.out, "wb") as f:
        f.write(image)
    digest = hashlib.sha256(image).hexdigest()
    print(f"wrote {args.out}  ({len(image)} bytes)  sha256={digest}")
    if args.expect_sha256:
        ok = digest == args.expect_sha256.strip().lower()
        print("verify vs expected: " + ("MATCH" if ok else "MISMATCH"))
        return 0 if ok else 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
