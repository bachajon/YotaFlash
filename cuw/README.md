# Tacoma factory CUW packages

These 11 stock Toyota service packages are byte-for-byte copies of the archives
tracked in the Tacoma research repository. Its source notes point to the
[TacomaWorld ECU TSB Update thread](https://www.tacomaworld.com/threads/ecu-tsb-update.562550/).
The filename records the service package ID and its engine destination calibration.
Some packages also contain a transmission attachment. SHA256SUMS records the
container hashes. The firmware files are outside YotaFlash's source code license.

From the repository root, inspect the attachments and factory-listed source CIDs:

```sh
python3 -m firmware "cuw/T-0012-21 - 04B82.cuw"
```

Compare an installed calibration dump and prepare the engine attachment offline:

```sh
python3 -m firmware "cuw/T-0012-21 - 04B82.cuw" --module engine --stock-reference original-read.bin -o prepared-engine.bin
```

Check the package's listed source CID against the installed ECU before choosing
an update. The offline command reports the match and prepares a BIN. Live CUW
flashing is handled by the Tacoma bench writer. See the
[firmware guide](../firmware/README.md) and [write findings](../docs/write-findings.md).
