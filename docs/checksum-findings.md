# Checksum findings — method documented in full; no tool shipped

**Status: both ROM checksums are fully specified below and validated offline against factory
images — every byte matches, across many samples. This repo ships no turnkey checksum tool.**

A modified calibration is rejected unless two ROM checksums, stored in a small fixed field, are
regenerated. Both derive from a single **Adler-32** over the image with that field zeroed —
neither is a CRC.

## The field (little-endian, at image offset `0x3080`)

| offset | size | field |
| --- | --- | --- |
| `0x3080` | u16 | checksum #1 (solved below) |
| `0x3082` | u16 | a separate, smaller-region checksum — not yet characterized (`0x0000` on the reference image) |
| `0x3084` | u32 | Adler-32 |

A flashable image needs `0x3080` and `0x3084` correct; leave `0x3082` as-is.

## The algorithm

```text
zeroed = image with bytes 0x3080..0x3087 (the whole 8-byte field) set to 0x00
adler  = Adler32(zeroed)                 # standard Adler-32, modulo 65521
A      = adler & 0xFFFF                   # Adler s1 (low 16 bits)
B      = (adler >> 16) & 0xFFFF           # Adler s2 (high 16 bits)
A_odd  = (sum of zeroed[p] for every ODD offset p: 1,3,5,…) & 0xFFFF

u32 @ 0x3084 = adler                                       # store little-endian
u16 @ 0x3080 = (0x45BA - 2*A - B - 255*A_odd) & 0xFFFF     # store little-endian
```

- The `0x3080` reduction is **mod 65536** (the final `& 0xFFFF`), *not* mod 65521.
- **`0x45BA` is specific to the 2 MB (`0x200000`-byte) image size** — it absorbs the Adler init and
  the byte count. A different flash size needs a different constant (re-derive; see caveats).

## Adler-32, for an implementer without a library

```text
s1 = 1
s2 = 0
for each byte b in data:
    s1 = (s1 + b) % 65521
    s2 = (s2 + s1) % 65521
adler = (s2 << 16) | s1          # s2 is the high half (B), s1 the low half (A)
```

## Worked example — reference 2 MB 2GR-FKS (stock)

```text
adler(zeroed) = 0x26E3198C   ->  A = 0x198C,  B = 0x26E3,  A_odd = 0x42B2
u32 @ 0x3084  = 0x26E3198C                                   stored bytes: 8C 19 E3 26
u16 @ 0x3080  = (0x45BA - 2*0x198C - 0x26E3 - 255*0x42B2) & 0xFFFF
              = 0x7C71                                        stored bytes: 71 7C
```

Both match the factory-stored values byte-for-byte.

## Why this shape
Both checksums are linear in the image bytes. For the u16, byte at offset `p` contributes a weight
of `-(2 + ((N − p) mod 65521))`, plus an extra `-255` when `p` is odd (that is the `A_odd` term;
`N = 0x200000`). The `-2·A` and `-B` terms express those weights through the two Adler halves. The
u32 is plain Adler-32.

## How it was found (reproducible, black-box)
A commercial tool's "verify & fix checksum" is a **linear oracle**: zero the stored field, change
one byte, and read the recomputed field back to get that byte's response. The key step was
*setting* a byte to varying values (0x00, 0x01, 0x02, 0x04, …) rather than only flipping all bits —
the response is exactly linear in the byte value, which proves it is a weighted sum, not a CRC.
Solving `c = C + α·A + β·B + γ·A_odd` across the probes gives a perfect fit at
`(α, β, γ, C) = (−2, −1, −255, 0x45BA)` — every probe exact, even and odd offsets, including carries.

## Caveats
- `0x45BA` and the `0x3080`/`0x3084` offsets are the **2 MB 2GR-FKS** layout. On another ECU or
  flash size, verify the method against a **factory dump** first — if the stored fields match what
  this computes, it transfers; otherwise re-derive the constant/offsets. See
  [compatibility.md](compatibility.md).
- `0x3082` (the third, smaller-region checksum) is still uncharacterized.

## Why no tool is shipped here
A one-click checksum generator is only useful for producing a **flashable, modified** image, and
the write path isn't hardware-verified yet (see [write-findings.md](write-findings.md)). The method
is documented in full above; the **turnkey tool** is what we hold back until flashing is proven
safe — not the method, which is standard and re-derivable by anyone determined.
