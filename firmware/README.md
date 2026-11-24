# Offline firmware preparation

YotaFlash recognizes plaintext BINs, complete native ZV streams, and version 4 Toyota CUW
packages. It verifies CUW container, metadata, and attachment CRC32 values and checks that
the embedded calibration IDs match the manifest. A package may have both an engine and
a gearbox attachment.

```sh
go build ./cmd/yotaflash
./yotaflash cuw inspect package.cuw
./yotaflash cuw decode package.cuw extracted/
./yotaflash -image package.cuw -module engine -fix-checksum -out prepared.bin
./yotaflash -image edited.bin -checksum-reference original.cuw -fix-checksum -out corrected.bin
./yotaflash -image package.cuw -module engine -stock-reference installed.bin -inspect
```

Use `-calibration` to select an exact ID, including the trailing hyphen when present.
`cuw decode` writes each attachment's plaintext bytes as stored in the package. The
firmware preparation command writes a corrected copy using the
[known profiles](../internal/firmware/checksum.go) or a trusted original with the same
calibration. The reference must have valid stored checksums. For an unknown profile,
`-fix-checksum -adler-only` updates the Adler-32 field while preserving the 16-bit field.
On an edited engine image this leaves the 16-bit word sum different from `0xAA55`, so the
balancing word at `0x3080` still has to be set (see [checksum findings](../docs/checksum-findings.md)).
Use `-stock-reference` with a plaintext BIN to check a factory source list or
validate a same-calibration reference. A matching source CID is package evidence.
Live compatibility depends on the controller and loader profile.

Rebuild a container or replace an attachment using its 1-based index:

```sh
./yotaflash cuw reencode package.cuw rebuilt.cuw
./yotaflash cuw reencode -attachment 1=replacement.bin package.cuw rebuilt.cuw
```

Replacement retains the manifest and verifies the resulting embedded IDs against it.
Prepare the replacement BIN's ROM checksums separately. Rebuilding recalculates
container CRCs. These commands run offline. The Go bench writer accepts a prepared
plaintext BIN and applies its own calibration and live ECM checks. Its current
write scope is supported checksum profiles for 1.5 and 2 MiB engine images,
including compatible calibration changes. See the
[bench write and recovery commands](../webui/README.md#bench-write-and-recovery).
