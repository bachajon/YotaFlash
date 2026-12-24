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

`YOTAFLASH_STATE_DIR` overrides the data root. The repository records hashes for known packages and images. [Package checksums](cuw/SHA256SUMS) · [Calibration registry](internal/registry/calibrations.json)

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

Sign an annotated `v*` tag for a commit on `main` with a key in [.github/release-signers](.github/release-signers). The current YotaFlash release key has fingerprint `SHA256:cqToIjg63GRf764kjRizIk1dtGxkC86dfo6dI0Zrw38`. To rotate it, update the trusted public keys on `main` before tagging. Keep copies of retired public keys for historical verification.

For example, on the maintainer's Mac with Secretive, set `TAG` to the new version and run the following from the repository root.

```sh
git fetch origin main --tags
export SSH_AUTH_SOCK="$(ssh -G github.com 2>/dev/null | awk '$1 == "identityagent" { print $2 }')"
git -c gpg.format=ssh -c user.signingkey="$HOME/.ssh/yotaflash-release-key.pub" tag -s "$TAG" origin/main -m "YotaFlash $TAG"
bash scripts/verify-release-tag.sh "$TAG" origin/main
git push origin "refs/tags/$TAG"
```

The release workflow verifies the signature, runs the tests, and builds six binaries. Linux and macOS have amd64 and arm64 builds. Windows has 386 and amd64 builds to match J2534 driver bitness. Hyphenated tags create prereleases. The reusable build workflow signs provenance for the binaries, license files and SHA-256 manifest using GitHub Actions and Sigstore. The publishing job verifies the bundle and checks each file against the signed manifest. [Release workflow](.github/workflows/release.yml)

### Verify a download

Download the binary and `provenance.sigstore.json` from the same release. With a current GitHub CLI, substitute the actual file name and release tag below. The command checks the binary's digest, the repository, the workflow that signed it and the source tag. For an independent check against a locally verified SSH tag, add `--source-digest "$(git rev-parse "$TAG^{commit}")"`.

```sh
gh attestation verify YotaFlash-linux-amd64 --bundle provenance.sigstore.json \
  --repo bachajon/YotaFlash --signer-workflow bachajon/YotaFlash/.github/workflows/signed-build.yml \
  --source-ref "refs/tags/$TAG" --deny-self-hosted-runners
```

This verification applies to releases carrying the provenance bundle. To check a tag locally, use Git 2.34 or later and a trusted copy of the release signers file with `git -c gpg.ssh.allowedSignersFile=/absolute/path/to/release-signers verify-tag "$TAG"`.

Before changing repository visibility, address the Toyota packages and identifying screenshots in earlier Git history. Review release assets and reachable refs as well as the current source tree.
