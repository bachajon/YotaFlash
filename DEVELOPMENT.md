# YotaFlash development

YotaFlash is a Go executable with an embedded browser UI. Use **Go 1.23 or newer** and run the commands below from the repository root. For downloadable binaries and vehicle compatibility, see the [project README](README.md).

## Build and run locally

```sh
go build -trimpath -o yotaflash ./cmd/yotaflash
go run ./cmd/yotaflash -web
```

The server listens on loopback and opens the browser. Add `-no-browser` to use the printed URL. Select the virtual ECU to try a full read without hardware. It can also present a vehicle profile to other diagnostic software. [Web UI guide](webui/README.md) · [Virtual ECU listener](docs/blackbox-re.md)

## CLI workflows

Inspect an update offline, list its attachments, then extract and checksum the engine image.

```sh
go run ./cmd/yotaflash -image package.cuw
go run ./cmd/yotaflash -image package.cuw -module engine -fix-checksum -out prepared.bin
```

Run the self-test or read from an adapter. Substitute your adapter address or serial port for the example values.

```sh
go run ./cmd/yotaflash -self-test
go run ./cmd/yotaflash -transport tcp://192.0.2.1:3333 -size auto -out my_ecu.bin
go run ./cmd/yotaflash -transport serial:///dev/ttyUSB0 -size 2M -out my_ecu.bin
go run ./cmd/yotaflash -transport serial:///dev/ttyUSB0 -module transmission -out my_tcm.bin
```

The CLI also supports `-probe` to inspect loader memory ranges, `-throughput` to measure a verify pass against an installed CUW, and `-reset-learning` to reset learned values. Use `-help` for flags. [Reader and PassThru setup](reader/README.md) · [Firmware profiles](firmware/README.md) · [Web UI and CLI reference](webui/README.md)

## Packages, journals and logs

| Default location | Contents |
| --- | --- |
| `~/yotaflash/cuw/` | User-supplied Toyota service packages. Set `YOTAFLASH_CUW_DIR` to use another collection. |
| `~/yotaflash/pending/` | Recovery journals and the web writer’s companion files. |
| `~/yotaflash/logs/` | Virtual ECU session captures. |

`YOTAFLASH_STATE_DIR` overrides the data root. The repository records hashes for known packages and images. [Package checksums](cuw/SHA256SUMS) · [Calibration registry](internal/registry/calibrations.json) · [Built-in map definitions](internal/tune/xdfs/README.md)

CUW attachment entries also carry their researched `programming_profile`.
[Gateway profiles and observations](internal/registry/gateway_profiles.json)
keep CUW configuration separate from evidence for a hardware ID in a vehicle
or on a bench. Record the installed calibration, environment, actual E9/5F
responses and evidence when adding an observation; never infer gateway absence
from an ECM hardware ID. See [gateway preparation](docs/gateway-programming.md).

## Tests

```sh
go test -count=1 -skip '^TestIntegration' ./...
go test -count=1 -run '^TestIntegration' ./...
go vet ./...
node --test webui/tests/*.test.cjs
```

The unit suite covers read bounds and retries, ISO-TP framing, programming acknowledgements, erase order, journal validation and checksum vectors. Integration tests exercise the virtual ECU, SLCAN over TCP, WiCAN TCP and the web API. They interrupt a simulated write, recover it and compare the recovered image byte-for-byte. Tests that compare Toyota packages with reference outputs run when the fixtures are available.

CI runs the suites on Linux, macOS and Windows. Linux enables the race detector. Windows also checks the 32-bit PassThru message layout. [CI workflow](.github/workflows/go.yml) · [Contribution guidelines](CONTRIBUTING.md)

### Windows bench validation — 2026-12-05

CUW updates on the Tacoma bench ECM have succeeded from Windows through all three WiCAN Pro routes: J2534 PassThru, USB SLCAN, and WiCAN two-stage flashing. The operator confirmed the USB SLCAN update completed on December 5, completing this transport comparison. This records successful updates, not a new full readback comparison or validation of other J2534/SLCAN adapter models.

## Releases

A `v*` tag on a commit reachable from `main` runs the release tests and publishes six binaries with a `SHA256SUMS` file. Linux and macOS have amd64 and arm64 builds. Windows has 386 and amd64 builds to match J2534 driver bitness. A hyphenated tag such as `v1.0.0-rc1` creates a prerelease. [Release workflow](.github/workflows/release.yml)

Before changing repository visibility, address the Toyota packages and identifying screenshots in earlier Git history. Review release assets and reachable refs as well as the current source tree.
