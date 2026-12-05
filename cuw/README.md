# Toyota CUW packages

YotaFlash does not ship Toyota's service packages: they are Toyota's files,
outside this project's license. Place your packages in `~/yotaflash/cuw/`
(`%USERPROFILE%\yotaflash\cuw` on Windows), or set `YOTAFLASH_CUW_DIR` to
your package folder. Lookup also supports a `cuw/` folder in the working
directory or beside the executable when the override is unset. Package and
image hashes live in the
[calibration registry](../internal/registry/calibrations.json).

[SHA256SUMS](SHA256SUMS) lists the verified packages, so a download can be
checked before it is trusted:

```sh
cd cuw && sha256sum -c SHA256SUMS
```

The filename convention is the service package ID and its engine destination
calibration, e.g. `T-0012-21 - 04B82.cuw`. The registry records, per
calibration: the packages that install it (file name, SHA-256, attachment),
the SHA-256 of the decoded images, the calibrations each package updates, and
the bundled XDF that describes it. For third-generation Tacomas, the first
post in TacomaWorld’s [ECU TSB Update thread](https://www.tacomaworld.com/threads/ecu-tsb-update.562550/)
lists updates for automatic and manual transmissions. Choose the package
that covers your current calibration ID and transmission, extract the `.cuw`
from the ZIP, and compare the extracted file’s SHA-256 with the registry.

### When installed metadata reads are blocked

The writer normally reads the installed password and mirrored metadata directly
from the ECU. If service `23` explicitly refuses those reads, YotaFlash can use
the live `22 F1 81` calibration ID to find an exact stock attachment instead.
YotaFlash first checks the **selected CUW** for an authenticated attachment that
installs the currently reported calibration. If it matches, no lookup-folder copy
is needed. Otherwise it searches the folders above for the CUW that **installs
the currently reported calibration**. An update that merely lists that
calibration as a source is insufficient. The target update may be a different
file. A selected custom BIN is not treated as an authenticated stock package.

Lookup uses the live calibration ID (for example `8966304B0400` →
`89663-04B04-`), not the OBD CVN. A tune can change the CVN while retaining the
factory calibration ID and loader password.

The package must match a SHA-256 registered for that calibration, module and
flash size; renaming an unrelated package does not make it eligible. The log
identifies the stock source. Any readable metadata must agree with it, and the
native loader must accept its password and return the expected identity and
memory map before that core can be erased. Timeouts and malformed responses do
not trigger this fallback. If a tune changed the password, or no matching
package is available, the operation stops. This is tested with a read-blocked
virtual ECU; it is not a guarantee of compatibility with a particular tuner.

When live metadata reads work, no stock packages are required: read
your ECM and the read can be sent to Tune or filed in the Virtual ECU's image
store; write any checksum-correct BIN; apply a CUW update from a package you
provide. With a package in this directory:

```sh
go run ./cmd/yotaflash cuw inspect "cuw/T-0012-21 - 04B82.cuw"
```

```sh
go run ./cmd/yotaflash -image "cuw/T-0012-21 - 04B82.cuw" -module engine -stock-reference original-read.bin -fix-checksum -out prepared-engine.bin
```

Maintainers with the packages regenerate the derived registry fields with
`go run ./tools/genregistry` (it merges; hand-added entries, hardware and
notes are kept). Contributors without them add verified SHA-256s to
`internal/registry/calibrations.json` by pull request — hashes only, never
file contents.

See the [firmware guide](../firmware/README.md) and [write findings](../docs/write-findings.md).
