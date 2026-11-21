# ROM and CVN checksum findings

The checksum tool reproduces both ROM checksum fields for the calibration IDs and sizes in
the [local firmware profiles](../internal/firmware/checksum.go). The 04B83 formula also reproduced
the modified image used in the bench write and readback.

Supported engine profiles store two ROM check values in one eight-byte field.
Both derive from Adler-32 over the image with the field zeroed. CUW container
integrity uses separate CRC32 values. See the [firmware guide](../firmware/README.md).

## The field (little-endian, at image offset `0x3080`)

| offset | size | field |
| --- | --- | --- |
| `0x3080` | u16 | checksum #1 (solved below) |
| `0x3082` | u16 | auxiliary field with an uncharacterized purpose (`0x0000` on the 04B82 bench image) |
| `0x3084` | u32 | Adler-32 |

Checksum preparation sets the known fields at `0x3080` and `0x3084` and preserves
the stored bytes at `0x3082`.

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

## Worked example for the stock 2 MiB 04B82 image

The image decoded from the factory CUW matches the 04B82 bench readback.

```text
adler(zeroed) = 0xB7B70BE7   ->  A = 0x0BE7,  B = 0xB7B7,  A_odd = 0x735A
u32 @ 0x3084 = 0xB7B70BE7    ->  stored bytes E7 0B B7 B7
u16 @ 0x3080 = (0x486C - 2*0x0BE7 - 0xB7B7 - 255*0x735A) & 0xFFFF
             = 0x9241        ->  stored bytes 41 92
```

## How an edit changes the checksum

For a byte edit at zero-based offset `p` outside the zeroed field, let `Δ`
be the signed change in that byte. Adler adds `Δ` to `A` and `(N − p) × Δ`
to `B` for image length `N`, both modulo 65521. Odd offsets also contribute
`Δ` to `A_odd`. The u16 formula uses the reduced Adler halves and reduces its
own result modulo 65536.

## How it was found (reproducible, black-box)
During reverse engineering, single bytes were set to several values and the
tool's recomputed fields were recorded. Those probes identified the separate
odd-offset contribution. The fitted relation
`c = C + α·A + β·B + γ·A_odd` used `(α, β, γ) = (−2, −1, −255)` and
`C = 0x45BA` for the 04B33 profile, including probes that crossed Adler
reduction boundaries.

## Caveats
- On a new calibration, verify the field offsets and constant against a factory dump.
  Stock matches for a profile are evidence for its layout and constant. Modified-image
  verification was independent for 04B33 and 04B83. See
  [compatibility.md](compatibility.md).
- The function of the auxiliary bytes at `0x3082` remains uncharacterized.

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
