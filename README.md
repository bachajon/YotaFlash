# YotaFlash

[![Go tests](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml/badge.svg)](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml)

**Open-source ECU read, write, and checksum correction for Denso "Gen-2" (RH850) Toyota & Lexus engine ECUs.**

Confirmed on several **2016-2020 Toyota Tacoma 3.5L V6 (2GR-FKS) ECUs**. The same OBD read protocol is
shared across a wide range of same-generation Toyota/Lexus engine ECUs.

<p align="center">
  <img src="docs/screenshots/write-complete.webp" width="32%" alt="A CUW update written to the TCM and the engine on the WiCAN Pro, every record verified" title="Write on the WiCAN Pro: both cores, verified">
  <img src="docs/screenshots/read-complete.webp" width="32%" alt="Read ECU: the engine read on the WiCAN Pro, with its identity, SHA-256 and the dump to download" title="Read: identity, SHA-256 and the dump">
  <img src="docs/screenshots/tune-maps.webp" width="32%" alt="Tune: a calibration map as a table and a 3D surface" title="Tune: maps and 3D surfaces">
</p>
<p align="center">
  <img src="docs/screenshots/write-checks.webp" width="24%" alt="The power cycle before a write: checks, key off, wait, key on" title="The power cycle before a write">
  <img src="docs/screenshots/write-wican.webp" width="24%" alt="A write running on the WiCAN Pro, the engine's verify pass under way" title="A write running on the WiCAN Pro">
  <img src="docs/screenshots/diagnostics.webp" width="24%" alt="Diagnostics: trouble codes and emission readiness monitors" title="Diagnostics: trouble codes and readiness">
  <img src="docs/screenshots/can-console.webp" width="24%" alt="CAN Console with read-only UDS and OBD requests, and the bus monitor" title="CAN Console and bus monitor">
</p>
<p align="center">
  <img src="docs/screenshots/read-wican.webp" width="32%" alt="A 2 MiB engine read running on the WiCAN Pro" title="A read running on the WiCAN Pro">
  <img src="docs/screenshots/tune-hex.webp" width="32%" alt="Tune: the hex editor" title="Tune: hex editor">
  <img src="docs/screenshots/virtual-ecu.webp" width="32%" alt="Virtual ECU: the vehicle profile and the network listener" title="Virtual ECU and listener">
</p>

### 🚗 Will it work on your Toyota / Lexus?

🟢 Verified on a reference ECU · 🟡 Candidate · 🟠 Lower-confidence candidate.
See the [compatibility guide](docs/compatibility.md) for scope and evidence.

> 📝 **This table is updated as GitHub users confirm results on their own vehicles** — open an
> issue or PR with your make / year / model and what worked (or didn't).

| Years | Make / Model | Engine | Read | Write | CVN |
| --- | --- | --- | :-: | :-: | :-: |
| 2016–2023 | Toyota Tacoma | 3.5 V6 (2GR-FKS) | 🟢 | 🟢 04B82/04B83, 04B03/04B04 + TCM bench | 🟢 |
| 2017–2023 | Toyota Highlander | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2017–2020 | Toyota Sienna | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2016–2022 | Toyota Avalon | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2018–2024 | Toyota Camry | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2016–2022 | Lexus RX350 | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2019–2024 | Lexus ES350 | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2016–2023 | Lexus IS350 | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2016–2020 | Lexus GS350 | 3.5 V6 (2GR-FKS) | 🟡 | 🟡 | 🟡 |
| 2015–2022 | Lexus NX/RX/IS/GS/RC 200t–300 | 2.0T (8AR-FTS) | 🟠 | 🟠 | 🟠 |
| 2015–2019 | Toyota Corolla / Auris | 1.2T (8NR-FTS) | 🟠 | 🟠 | 🟠 |
| 2015–2019 | Toyota Camry (China) | 2.0 (6AR-FSE) | 🟠 | 🟠 | 🟠 |

### Prepare a BIN or CUW offline

The [bundled Tacoma service packages](cuw/README.md) include 11 stock Toyota CUWs.

```bash
go run ./cmd/yotaflash -image package.cuw
go run ./cmd/yotaflash -image package.cuw -module engine -fix-checksum -out prepared.bin
```

The first command lists every attachment, its CPU type and the factory-listed source
calibrations. The second extracts one attachment and prepares a checksum-corrected BIN
without opening a CAN connection. See [supported image profiles](firmware/README.md).

---

## 🛒 What you need to get started

Choose a supported CAN transport:

- **An SLCAN adapter** over WiFi or USB (for example a MeatPi WiCAN Pro, or a USB CANable).
  The reference hardware read used WiCAN USB SLCAN.
- **WiCAN raw CAN over TCP** through its on-device J2534 server.
- **A Windows J2534 04.04 pass-thru** with a vendor CAN driver and a matching 32-bit or 64-bit Go executable.
  The [reader guide](reader/README.md#windows-j2534-passthru) shows how to select it.
  Individual adapter models still need hardware verification.

Battery maintainer (highly recommended for any ECU session), key ON / engine OFF.

### Web UI

With Go 1.23 or newer, launch the local server and open the loopback URL it prints.

```bash
go run ./cmd/yotaflash -web
```

Without Go, download a binary for Linux, macOS or Windows from the
[releases](https://github.com/bachajon/YotaFlash/releases) and run it with `-web`. Pushing a
`v*` tag on a commit on `main` builds and publishes a release.

Select **Use the virtual ECU** to try a full read without hardware. Select **Auto**
to detect the flash size from mirrored Gen-2 metadata.

Read (live progress → **Download .bin** + SHA-256), **Read identification** (VIN / part / cal),
a read-only **CAN console**, and a built-in **🧪 virtual ECU** so the whole page works with no
adapter and no car. Loopback-only and gated by a per-launch token. More:
[webui/README.md](webui/README.md). The **Virtual ECU** page chooses the vehicle it
presents (synthetic, your own BIN, or a stock Tacoma from the bundled CUW packages) and can
serve it to Techstream or PCMflash over the network
([docs/blackbox-re.md](docs/blackbox-re.md)).

### CLI

```bash
go run ./cmd/yotaflash -self-test
go run ./cmd/yotaflash -transport tcp://192.168.0.10:3333 -size auto -out my_ecu.bin
go run ./cmd/yotaflash -transport serial:///dev/cu.usbserial10 -size 2M -out my_ecu.bin
go run ./cmd/yotaflash -transport serial:///dev/cu.usbserial10 -module transmission -out my_tcm.bin
go run ./cmd/yotaflash -transport serial:///dev/cu.usbserial10 -probe   # each loader's memory map, no erase
go run ./cmd/yotaflash -throughput -transport serial:///dev/cu.usbserial10 -image installed.cuw -full   # loader speed, verify only
go run ./cmd/yotaflash -transport serial:///dev/cu.usbserial10 -reset-learning both   # Techstream's learned-value resets
```

See the [reader guide](reader/README.md) for manual sizing and Windows PassThru setup.

## Run the tests

```bash
go test -count=1 -skip '^TestIntegration' ./...
go test -count=1 -run '^TestIntegration' ./...
```

The unit suite covers reader bounds and retries, ISO-TP framing, programming
acknowledgements and erase order, recovery journal validation, and independent
checksum and write-record vectors. The integration suite covers the virtual
ECU, TCP SLCAN, WiCAN TCP, and the web API. It checks full image reads and
writes, then simulates interruption and verifies a byte-for-byte recovery. It also compares
all 11 bundled CUWs against the Tacoma reference outputs.

[GitHub Actions](https://github.com/bachajon/YotaFlash/actions/workflows/go.yml)
runs both suites on Linux, macOS, and Windows on pushes and pull requests. Linux
also runs them with the Go race detector. Windows checks the 32-bit PassThru
message layout. The suites use synthetic images and bundled CUWs, with no
adapter or ECM required.

## Scope & legal

- For research and for tuning **your own** vehicle; off-road / competition use.
- **You** are responsible for your vehicle's compliance. Emissions-related calibration changes
  on a road-registered vehicle are illegal in many jurisdictions (e.g. the US Clean Air Act).
  YotaFlash does not endorse or assist illegal modifications.
- This is independent, derivative research produced from owners' own vehicles. The Go application is open source.
  Bundled Toyota firmware packages are listed separately in the [CUW catalog](cuw/README.md),
  and Windows PassThru uses the adapter vendor’s installed DLL.
- No warranty. Working on an ECU carries risk; the read is non-destructive, but you proceed at
  your own risk.

## License

The software in this repository is released under the **MIT License** — see
[LICENSE](LICENSE). The documentation describes a publicly observable diagnostic protocol and
is provided as factual reference, not as a licensable work.
