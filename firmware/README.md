# Offline firmware preparation

Use `python3 -m firmware FILE` from the repository root. It recognizes plaintext BINs,
complete native ZV streams, and CUW v4 containers using the Gen-2 calibration layout.
CUW inspection verifies the container and attachment CRCs, then reports the embedded
calibration ID, CPU type, image size and factory-listed source CIDs for each attachment.

```bash
python3 -m firmware package.cuw
python3 -m firmware package.cuw --module gearbox -o gearbox.bin
python3 -m firmware edited-engine.bin -o corrected-engine.bin
python3 -m firmware edited-engine.bin --stock-reference original-read.bin -o corrected-engine.bin
python3 -m firmware edited-engine.bin --checksum-reference original.cuw -o corrected-engine.bin
python3 -m firmware package.cuw --module engine --stock-reference original-read.bin
```

For multi-module packages, select one attachment with `--module engine`, `--module gearbox`,
or `--calibration` followed by the exact displayed ID. Output is a new plaintext BIN. The
tool reports its SHA-256 and native finalizer and leaves the input untouched.

The tested corpus includes CPU 86 2 MiB engines, CPU 87 1.5 MiB engines and CPU 89
1.25 MiB transmissions. ROM checksum repair uses [the calibration and size table](checksum.py)
or a trusted stock reference for same-calibration Gen-2 engine edits. Stock-based inference
assumes the documented Gen-2 formula. Use the untouched original read, since Adler-32
verification excludes the stored 16-bit field. For a different calibration, the tool checks
the CUW's factory source list and keeps the source ROM profile separate from the target's.
Physical erase layout and live write validation remain separate from file preparation.

Use `--checksum-reference` with a trusted original BIN or factory CUW for the destination
calibration. The tool selects the matching attachment, validates its Adler-32, checks the
image size and preserves the field at `0x3082`. Unknown engine profiles use the original
stored u16 to derive C16. A gearbox reference must have zero in the unused u16 field.
Use `--stock-reference` for the installed ECU's plaintext dump and source CID comparison.
