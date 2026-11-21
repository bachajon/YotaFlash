# Tacoma factory CUW packages

These 11 stock Toyota service packages are byte-for-byte copies of the archives
tracked in the Tacoma research repository. Its source notes point to the
[TacomaWorld ECU TSB Update thread](https://www.tacomaworld.com/threads/ecu-tsb-update.562550/).
The filename records the service package ID and its engine destination calibration.
Some packages also contain a transmission attachment. [SHA256SUMS](SHA256SUMS) records the container hashes. The firmware files are outside YotaFlash's source code license.

From the repository root, inspect the attachments and factory-listed source CIDs:

```sh
go run ./cmd/yotaflash cuw inspect "cuw/T-0012-21 - 04B82.cuw"
```

Compare an installed calibration dump and prepare the engine attachment offline:

```sh
go run ./cmd/yotaflash -image "cuw/T-0012-21 - 04B82.cuw" -module engine -stock-reference original-read.bin -fix-checksum -out prepared-engine.bin
```

The offline command reports source-CID eligibility and prepares a BIN. Verify
the report and the controller before choosing an update. The Tacoma reference
writer covers live CUW updates. YotaFlash's Go writer takes a plaintext BIN and
currently checks for the same installed calibration.
See the [firmware guide](../firmware/README.md) and [write findings](../docs/write-findings.md).
