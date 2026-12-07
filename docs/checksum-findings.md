# ROM and CVN checksum findings

Engine images store two ROM check values in one eight-byte field: a 16-bit
balancing word and an Adler-32. Gearbox images use only the Adler-32. CUW
container integrity uses separate CRC32 values. See the [firmware guide](../firmware/README.md).

The rule below reproduces both stored fields byte-exactly on every engine image in
the reference corpus: 04A61, 04A71, 04A72, 04B04, 04B14, 04B31, 04B33, 04B42, 04B81,
04B82, 04B83, 04B91 and 04C21, in 1.5 and 2 MiB sizes. The tool applies it to the
calibrations in the [local firmware profiles](../internal/firmware/checksum.go).

## The field (little-endian, at image offset `0x3080`)

| offset | size | field |
| --- | --- | --- |
| `0x3080` | u16 | engine: balancing word; gearbox: unused, `0x0000` |
| `0x3082` | u16 | separate structural field, kept exactly as stored (`0x0000` on every known image) |
| `0x3084` | u32 | Adler-32 |

## Engine images

All little-endian 16-bit words of a finished engine image sum to `0xAA55` modulo
65536. The u16 at `0x3080` is the word that balances that sum.

1. Zero `0x3080..0x3087`.
2. Store the standard Adler-32 of that image at `0x3084`, little-endian.
3. Keep the word at `0x3082` exactly as stored. Do not recompute it.
4. Sum every 16-bit little-endian word of the image with only `0x3080..0x3081` zeroed.
   The new Adler-32 and the `0x3082` word are included.
5. Store `(0xAA55 - sum) & 0xFFFF` at `0x3080`, little-endian.

```text
zeroed = image with bytes 0x3080..0x3087 set to 0x00
adler  = Adler32(zeroed)                        # standard Adler-32, modulo 65521
work   = image with 0x3080..0x3081 = 00 00 and 0x3084..0x3087 = adler (LE)
sum    = (sum of every LE u16 word of work) & 0xFFFF
       = (even-offset byte sum + 256 * odd-offset byte sum) & 0xFFFF

u32 @ 0x3084 = adler                            # store little-endian
u16 @ 0x3080 = (0xAA55 - sum) & 0xFFFF          # store little-endian
```

The rule has no per-calibration constant and holds for edits of any size.

## Gearbox images

The 1.25 MiB `89665-…` images store only the Adler-32 at `0x3084`, computed the same
way. Their u16 at `0x3080` stays `0x0000`, and their word sums are not `0xAA55`, so
the balancing rule must not be applied to them. The unused u16 is inferred from the
stock images; no modified gearbox image has been checked against an independent tool.

## Adler-32, for an implementer without a library

```text
s1 = 1
s2 = 0
for each byte b in data:
    s1 = (s1 + b) % 65521
    s2 = (s2 + s1) % 65521
adler = (s2 << 16) | s1          # s2 is the high half, s1 the low half
```

## Delta repair when the image cannot be read

For a narrowly defined, known edit, the new fields can be calculated without
the rest of the image. `internal/firmware.CalculateDelta` and the offline
`yotaflash-checksum-delta` command require the complete image size, the original
stored fields, and every old/new byte range. They deliberately reject overlaps,
unknown ranges, and edits to `0x3080..0x3087`.

For a zero-based byte offset `i` and `d = new - old`:

```text
new_s1 = (old_s1 + sum(d)) mod 65521
new_s2 = (old_s2 + sum((image_size - i) * d)) mod 65521
new_adler = (new_s2 << 16) | new_s1
```

For an engine image, the balancing word also changes for the new Adler halves:

```text
delta_words = sum(d << (8 * (i mod 2)))
new_u16 = old_u16 - delta_words
           - ((new_adler_low + new_adler_high)
              - (old_adler_low + old_adler_high))
           mod 65536
```

Example for the verified read-lock edit:

```sh
go run ./cmd/yotaflash-checksum-delta \
  -size 0x200000 -profile engine -u16 0x8e11 -adler 0x81e10495 \
  -patch 0x529c4:ffffffff:00000000

# new u16: 676D  (little-endian bytes 6D 67)
# new adler: AC7F0099 (little-endian bytes 99 00 7F AC)
```

This is a checksum calculator, not a recovery or flash command. A CVN read can
provide the original Adler value, but the engine balancing word still needs a
trusted source. The calculation also cannot prove that omitted bytes are intact,
or make an unsafe selective native-loader write safe.

## Worked example for the stock 2 MiB 04B82 image

The image decoded from the factory CUW matches the 04B82 bench readback.

```text
adler(zeroed) = 0xB7B70BE7             ->  stored bytes E7 0B B7 B7
with 0x3080..0x3081 zeroed:
  even-offset byte sum = 103742484     ->  0xFC14 modulo 65536
  odd-offset byte sum  =  73036828     ->  0x741C modulo 65536
  sum = (0xFC14 + 256 * 0x741C) & 0xFFFF = 0x1814
u16 @ 0x3080 = (0xAA55 - 0x1814) & 0xFFFF = 0x9241  ->  stored bytes 41 92
```

## Evidence and limits

- The stored fields of all 13 engine calibrations above, and of the bench
  readbacks, are reproduced byte-exactly. Tests check the 11 bundled factory CUWs and,
  with `YOTAFLASH_TUNE_IMAGES` set, local plaintext dumps.
- In an earlier black-box sweep, 303 completed single-byte PCMflash probes on 04B33
  all match the rule.
- Small modified images were written and read back on the bench ECM. No large edit
  prepared with this rule has been written to hardware yet. An image whose word sum
  is not `0xAA55` is expected to fail the ECU's start-up ROM test.

## History: the per-calibration formula (do not use)

The first u16 formula was fitted to single-byte PCMflash probes:

```text
u16 @ 0x3080 = (C16 - 2*A - B - 255*A_odd) & 0xFFFF
A = adler & 0xFFFF, B = adler >> 16, A_odd = odd-offset byte sum of zeroed
C16 = a per-calibration constant (0x45BA for 04B31/04B33, 0x486C for 04B81/04B82/04B83, ...)
```

It is the balancing word with `A - 1` (Adler's s1, the byte sum modulo 65521)
standing in for the byte sum modulo 65536. Because 65521 = 65536 - 15, the byte sum
`S` of the zeroed image is `A - 1 - 15k` modulo 65536 with `k = floor((S + 1) / 65521)`,
so each table entry was `C16 = 0xAA56 + 15k` for its stock image. An edit that changes
`k` leaves the formula 15 off per crossing of a multiple of 65521. Single-byte probes
never moved `k`, so the fit looked complete. On 04B33, random contiguous edits broke
it 1/20 times at 1 KiB, 16/20 at 4 KiB and 20/20 from 9 KiB up, with word sums such
as `0xAA46` (`0xAA55 - 15`).

## Unlisted calibrations

For a calibration outside the built-in table, an untouched original BIN or matching
attachment in a factory CUW can confirm the rule. Its Adler-32 must match and its
`0x3082` word must be zero. An engine original's word sum must be `0xAA55`; a gearbox
original's u16 must be zero. The tool then prepares edited copies of that calibration
with the same rule. Use an original from before any edits.

Use [the offline firmware tool](../firmware/README.md) to verify or prepare a BIN or CUW.
Its preparation command preserves the field at `0x3082`.
