#!/usr/bin/env python3
"""
Offline Toyota 2GR ROM/CVN checksum calculator (Denso, V850E2/Fx4-H).

Recompute an image's ROM checksums with NO PCMflash / closed-source tool, so a
modified plaintext tune can be made valid for flashing.  The 8-byte field at
0x3080..0x3087 holds two checksums, both derived from ONE Adler-32 over the
field-zeroed image:

  Let  adler = Adler-32(image with bytes 0x3080..0x3087 set to 0x00)   # zlib.adler32
       A     = adler & 0xFFFF            (Adler s1 = 1 + sum(bytes) mod 65521)
       B     = (adler >> 16) & 0xFFFF    (Adler s2)
       A_odd = sum(image[p] for p odd) mod 65536      # sum of ODD-offset bytes

  u32 @ 0x3084 = adler                                   # full Adler-32, little-endian
  u16 @ 0x3080 = (C16 - 2*A - B - 255*A_odd) mod 65536   # engine only

The **u32 is the same algorithm for every module and size** (just Adler-32 of the
field-zeroed image), so it transfers unchanged. The **u16 depends on the calibration**:

  * Engine: use both the calibration ID at 0x100C and the image size.
    The profile table reproduces the fields in the local stock corpus. The
    modified-image formula has independent PCMflash evidence for 04B33 and
    04B83. Other entries are based on their stock images.
  * TCM / gearbox (89665-04070, 0x140000 bytes): u16 @ 0x3080 is UNUSED -- the real
    89665-04070-A dump carries 0x0000 there (and its pad), while its u32 @ 0x3084
    matches Adler-32(field-zeroed) byte-exact (0x6beccbc4).  So a tuned TCM is
    checksummed by recomputing the u32 and leaving 0x3080 = 0x0000; no extra
    constant.  (The u16 being unused is inferred from the stock dump, not yet
    confirmed by a modified-TCM PCMflash CVN probe.)

With an unknown image size or unrecognized engine calibration, the tool
recomputes u32 and preserves the existing u16, with a warning.

0x3082..0x3083 (a separate smaller-region u16) is 0x0000 on both and is not regenerated.
"""
from __future__ import annotations

import argparse
from pathlib import Path
import struct
import sys
import zlib

FIELD     = (0x3080, 0x3088)   # 8-byte field: u16 (0x3080) | u16 pad (0x3082) | u32 Adler (0x3084)
U16_OFF   = 0x3080
ADLER_OFF = 0x3084
C16_ENGINE = 0x45BA            # historical constant for 04B33
ENGINE_SIZES = frozenset((0x180000, 0x200000))
TCM_SIZE = 0x140000
CAL_ID_FIELD = slice(0x100C, 0x101D)
CHECKSUM_PROFILES = {
    # calibration ID: (image size, C16 or None for an unused u16)
    "89663-04A61-": (0x200000, 0x44CA),
    "89663-04A71-": (0x200000, 0x3D2C),
    "89663-04A72-": (0x200000, 0x3D2C),
    "89663-04B04-": (0x180000, 0x3183),
    "89663-04B14-": (0x180000, 0x2A30),
    "89663-04B31-": (0x200000, C16_ENGINE),
    "89663-04B33-": (0x200000, C16_ENGINE),
    "89663-04B42-": (0x200000, 0x3E3A),
    "89663-04B81-": (0x200000, 0x486C),
    "89663-04B82-": (0x200000, 0x486C),
    "89663-04B83-": (0x200000, 0x486C),
    "89663-04B91-": (0x200000, 0x3F0C),
    "89663-04C21-": (0x200000, 0x483F),
    "89665-04014-": (TCM_SIZE, None),
    "89665-04041-": (TCM_SIZE, None),
    "89665-04070-A": (TCM_SIZE, None),
    "89665-04072-": (TCM_SIZE, None),
    "89665-04101-": (TCM_SIZE, None),
}
ENGINE_C16_BY_CAL = {
    cal: c16 for cal, (_, c16) in CHECKSUM_PROFILES.items() if c16 is not None
}


def calibration_id(image: bytes) -> str:
    """Read the space-padded Toyota calibration ID from the plaintext image."""
    return image[CAL_ID_FIELD].rstrip(b" ").decode("ascii", errors="replace")


def checksum_profile(image: bytes) -> tuple[int, int | None] | None:
    """Return the known profile only when the embedded ID and size both match."""
    profile = CHECKSUM_PROFILES.get(calibration_id(image))
    return profile if profile is not None and profile[0] == len(image) else None


def discover_checksum_profile(stock: bytes) -> tuple[int, int | None]:
    """Derive a profile from a trusted unmodified BIN or decoded factory CUW."""
    cal = calibration_id(stock)
    sizes = ENGINE_SIZES if cal.startswith("89663-") else {TCM_SIZE}
    if not cal.startswith(("89663-", "89665-")) or len(stock) not in sizes:
        raise ValueError("reference has an unsupported calibration or image size")
    stored16, stored32 = read_stored(stock)
    zero16, expected32 = cvn(stock, 0)
    if stored32 != expected32:
        raise ValueError("reference Adler-32 does not match; use an unmodified stock reference")
    known = checksum_profile(stock)
    if known is not None:
        if (stored16, stored32) != cvn(stock, known[1]):
            raise ValueError("reference ROM checksum differs from its known profile")
        return known
    if stock[0x3082:0x3084] != b"\x00\x00":
        raise ValueError("reference uses an uncharacterized nonzero 0x3082 field")
    if cal.startswith("89665-"):
        if stored16 != 0:
            raise ValueError("gearbox reference uses an uncharacterized nonzero u16 checksum")
        return len(stock), None
    return len(stock), (stored16 - zero16) & 0xFFFF


def cvn(image: bytes, c16):
    """Return (u16 @ 0x3080, u32 @ 0x3084) from the field-zeroed image.
    c16 int -> active u16 formula; c16 None -> u16 unused (0x0000)."""
    d = bytearray(image)
    d[FIELD[0]:FIELD[1]] = b"\x00" * (FIELD[1] - FIELD[0])
    adler = zlib.adler32(bytes(d)) & 0xFFFFFFFF
    if c16 is None:
        return 0x0000, adler
    A = adler & 0xFFFF
    B = (adler >> 16) & 0xFFFF
    A_odd = sum(d[p] for p in range(1, len(d), 2)) & 0xFFFF   # sum of odd-offset bytes
    u16 = (c16 - 2 * A - B - 255 * A_odd) & 0xFFFF
    return u16, adler

def read_stored(image: bytes):
    return struct.unpack_from("<H", image, U16_OFF)[0], struct.unpack_from("<I", image, ADLER_OFF)[0]

def fix(image: bytes, c16, write_u16: bool = True) -> bytes:
    """Return a copy with u32 @ 0x3084 corrected, and (when write_u16) u16 @ 0x3080 too."""
    d = bytearray(image)
    u16, u32 = cvn(image, c16)
    if write_u16:
        struct.pack_into("<H", d, U16_OFF, u16)
    struct.pack_into("<I", d, ADLER_OFF, u32)
    return bytes(d)

def main() -> int:
    ap = argparse.ArgumentParser(description="Offline Toyota Gen-2 ROM/CVN checksum tool")
    ap.add_argument("image", type=Path, help="plaintext engine or transmission .bin image")
    ap.add_argument("-o", "--out", type=Path, help="write a checksum-corrected copy here")
    args = ap.parse_args()
    image = args.image.read_bytes()
    if len(image) < FIELD[1]:
        ap.error("image is too short to contain the ROM checksum fields")

    cal = calibration_id(image)
    profile = checksum_profile(image)
    write_u16 = profile is not None
    c16 = profile[1] if profile is not None else None
    if profile is None:
        print(f"warning: no verified checksum profile for {cal!r} ({len(image):#x}); "
              "leaving u16 @ 0x3080 unchanged",
              file=sys.stderr)

    s16, s32 = read_stored(image)
    c16v, c32 = cvn(image, c16)
    print(f"image        : {args.image} ({len(image):#x} bytes) — {cal!r}")
    if not write_u16:
        print(f"u16 @ 0x3080 : stored={s16:#06x}  (left unchanged — no verified C16)")
    elif c16 is None:
        verdict = "OK (unused)" if s16 == 0 else "NONZERO — unexpected on this module"
        print(f"u16 @ 0x3080 : stored={s16:#06x}  expected=0x0000 (unused)  {verdict}")
    else:
        print(f"u16 @ 0x3080 : stored={s16:#06x}  calc={c16v:#06x}  {'MATCH' if s16 == c16v else 'MISMATCH'}")
    print(f"u32 @ 0x3084 : stored={s32:#010x}  calc={c32:#010x}  {'MATCH' if s32 == c32 else 'MISMATCH'}")

    if args.out:
        args.out.write_bytes(fix(image, c16, write_u16))
        print(f"wrote checksum-corrected image -> {args.out}")
    return 0

if __name__ == "__main__":
    raise SystemExit(main())
