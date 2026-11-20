# ROM and CVN checksum findings

The checksum tool reproduces both ROM checksum fields for the calibration IDs and sizes in
the [local firmware profiles](../firmware/checksum.py). The 04B83 formula also reproduced
the modified image used in the bench write and readback.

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
u16 @ 0x3080 = (C16 - 2*A - B - 255*A_odd) & 0xFFFF       # store little-endian
```

- The `0x3080` reduction is **mod 65536** (the final `& 0xFFFF`), *not* mod 65521.
- Use the calibration ID and image size to look up `C16`. 04B31 and 04B33 use `0x45BA`,
  while 04B81, 04B82 and 04B83 use `0x486C`, all with 2 MiB images.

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
- On a new calibration, verify the field offsets and constant against a factory dump.
  Stock matches for a profile are evidence for its layout and constant. Modified-image
  verification was independent for 04B33 and 04B83. See
  [compatibility.md](compatibility.md).
- `0x3082` (the third, smaller-region checksum) is still uncharacterized.

Use [the offline firmware tool](../firmware/README.md) to verify or prepare a BIN or CUW.
Its preparation command preserves the uncharacterized field at `0x3082`.

For an engine calibration outside the built-in table, an untouched original BIN or
matching attachment in a factory CUW can supply C16. After validating the original
Adler-32, compute the original u16 with C16 set to zero. Subtract that result from
the stored u16 and reduce modulo 65536. This inference assumes the same Gen-2 field
layout and formula. Adler-32 excludes the stored checksum fields, so it cannot
authenticate the original u16. Use an original from before any edits.

For supported 1.25 MiB gearbox references, the offline profile uses the Adler-32
field and expects the stored u16 to be zero.
