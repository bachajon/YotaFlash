# Offline firmware preparation

Use `python3 -m firmware FILE` from the repository root. It recognizes plaintext BINs,
complete native ZV streams, and CUW v4 containers using the Gen-2 calibration layout.
CUW inspection verifies the container and attachment CRCs, then reports the embedded
calibration ID, CPU type, image size and factory-listed source CIDs for each attachment.

```bash
python3 -m firmware package.cuw
python3 -m firmware package.cuw --module gearbox -o gearbox.bin
python3 -m firmware edited-engine.bin -o corrected-engine.bin
```

For multi-module packages, select one attachment with `--module engine`, `--module gearbox`,
or `--calibration` followed by the exact displayed ID. Output is a new plaintext BIN. The
tool reports its SHA-256 and native finalizer and leaves the input untouched.

The tested corpus includes CPU 86 2 MiB engines, CPU 87 1.5 MiB engines and CPU 89
1.25 MiB transmissions. ROM checksum repair needs an explicit calibration-and-size
profile from [the checksum table](checksum.py). A CUW can identify an official
source-to-destination upgrade path. Physical ECU compatibility and write validation
are separate from file preparation.
