# YotaFlash

**Read, tune and flash supported Toyota and Lexus ECUs from your browser.** YotaFlash targets Denso Gen-2 controllers across sedans, SUVs, trucks and minivans. Check your model below, or try a full read with the built-in virtual ECU. The app runs locally on **Windows, macOS and Linux**.

**YotaFlash is source-available.** Before you connect an adapter, you can inspect the code that reads your calibration and writes it back. We publish our bench results alongside the code so owners can learn how their ECUs work and help catch mistakes. [Build from source](DEVELOPMENT.md#build-and-run-locally) · [Tacoma bench results](docs/compatibility.md#what-a-matching-cuw-establishes)

**YotaFlash is free for noncommercial use. Every commercial use requires a separate paid written license.** This includes paid tuning and turbocharger or supercharger kit makers bundling or advertising YotaFlash with their products. [Commercial licensing](COMMERCIAL-LICENSE.md) · [bachajon@protonmail.com](mailto:bachajon@protonmail.com)

**[Download YotaFlash](https://github.com/bachajon/YotaFlash/releases/latest)** · [Try the virtual ECU](https://yotaflash.io/demo/) · [Check your vehicle](#-vehicle-compatibility) · [Supported adapters](#supported-adapters) · [User guide](webui/README.md)

YotaFlash’s Gen-2 flasher grew out of reverse-engineering **Toyota Techstream’s official CUW update protocol**. We used **PCMFlash Module 46** as a source of truth for how the tool programs the ECU and corrects checksums, then verified writes on Tacoma bench hardware by reading the flashed images back. [Write findings](docs/write-findings.md) · [Checksum findings](docs/checksum-findings.md)


| Read ECU | Tune BIN | Flash ECU |
| :---: | :---: | :---: |
| [![Completed ECU read with a BIN download and SHA-256](docs/screenshots/read-complete.webp)](docs/screenshots/read-complete.webp) | [![Calibration map displayed as a grid and a 3D surface](docs/screenshots/tune-maps.webp)](docs/screenshots/tune-maps.webp) | [![Completed WiCAN Pro write with engine and transmission verification](docs/screenshots/write-complete.webp)](docs/screenshots/write-complete.webp) |
| Detect flash size and save a BIN with its SHA-256. | Inspect tables, compare edits and correct checksums for supported images. | Apply a matching Toyota CUW or prepared BIN. A recovery journal tracks interrupted writes. |

## See it in action

- [USB SLCAN truck flash](https://youtu.be/reKHdqBsIwU)
- [Mac truck flash with WiCAN two-stage flashing](https://www.youtube.com/watch?v=gHAVKE-spv0)
- [Windows CUW update](https://www.youtube.com/watch?v=AYKbNfgkQVo)

These demonstrations cover successful truck flashing over USB SLCAN, WiCAN two-stage flashing and a Windows CUW update.


## 🚗 Vehicle compatibility

Candidates include the **Camry V6 and Lexus ES 350** sedans, **Highlander and Lexus RX 350** SUVs, and **Sienna** minivan. The **Tacoma 3.5L V6** is the bench-verified reference for engine reads, writes and checksum correction on specific calibrations.

| Status | Make | Models and years |
| --- | --- | --- |
| 🟢 Bench verified on select ECUs | Toyota | **Tacoma** (2016–2023 generation, 3.5L V6) |
| 🟡 Same V6 family · candidate | Toyota | **Highlander** (2017–2023) · **Sienna** (2017–2020) · **Avalon** (2016–2022) · **Camry V6** (2018–2024) |
| 🟡 Same V6 family · candidate | Lexus | **RX 350** (2016–2022) · **ES 350** (2019–2024) · **IS 350** (2016–2023) · **GS 350** (2016–2020) |
| 🟠 Lower confidence | Toyota | **Corolla / Auris 1.2T** (2015–2019) · **Camry 2.0**, China market (2015–2019) |
| 🟠 Lower confidence | Lexus | **NX / RX / IS / GS / RC** with the 2.0T, 200t–300 variants (2015–2022) |

For a 🟡 or 🟠 vehicle, start with **Read IDs**, then the **dry-run verify** before authorizing a write. The ECU part number, calibration ID and flash size tell you more than the badge or model year. Owner reports help confirm individual combinations. [Full read, write and CVN matrix](docs/compatibility.md#vehicle-matrix) · [Report a result](CONTRIBUTING.md#compatibility-reports)

## Supported adapters

| MeatPi WiCAN Pro (recommended) | Tactrix OpenPort 2.0 | CANable 2.0 |
| :---: | :---: | :---: |
| [<img src="https://www.meatpi.com/_astro/wican-pro-hand.LRtVIqWM_Z13JkFq.webp" height="125" alt="MeatPi WiCAN Pro OBD-II adapter held in one hand">](https://www.meatpi.com/products/wican-pro/) | [<img src="https://ecutools.eu/resized/thumb_272_0_box320x240_539e9c175c768b471733132b54e20d06dbf23d46.jpg" height="125" alt="Tactrix OpenPort 2.0 with its clear case and OBD-II plug">](https://ecutools.eu/chip-tuning/openport-20/) | [<img src="https://canable.io/images/canable2-1_sm.jpg" height="125" alt="CANable 2.0 board with a USB cable and CAN screw terminals">](https://canable.io/) |
| **2 Stage wireless Flashing** · Windows, macOS, Linux | **J2534 PassThru** · Windows | **USB SLCAN** · Windows, macOS, Linux |
| The safest of all options, calibration is sent to the WiCAN SD Card storage and flashed from the device itself. Also supports wired and wireless J2534 and SLCAN | Windows J2534 support for those that already have an adapter, use the 32 bit build | Cheapest option for multi-platform support |

### Open a BIN and load your own definitions

Open a supported BIN in **Tune** and load a user-supplied XDF, A2L or native
definition when you want named maps, units and scaling. The structural scanner
also reports self-describing table layouts without a definition. The registry
continues to provide calibration identity, image size and checksum metadata.

The repository also ships independently recovered Tacoma definitions in
[`definitions/independent`](definitions/independent/README.md). Tune loads a
reviewed XDF automatically when the image's exact calibration ID is in the
model-scoped manifest; unknown calibrations remain on structural scan or an
explicit user definition. Every shipped pack has a bin-decode note and source
SHA-256 provenance.

## First run — start with a dry-run verify

1. **Download and launch** the binary for your OS and processor. It opens YotaFlash in your browser. [GitHub Releases](https://github.com/bachajon/YotaFlash/releases/latest) · [Verify a signed download](DEVELOPMENT.md#verify-a-download)
2. **Connect to your vehicle.** Plug your adapter into the OBD-II port, keep battery power stable and turn the ignition on with the engine off. Select your adapter in YotaFlash and choose **Read IDs** to confirm the ECU and calibration.
3. **Read and save your ECU.** Leave flash size on **Auto** and choose **Read ECU**. YotaFlash reads the calibration directly from the connected ECU. When the read finishes, choose **Download .bin** and keep the original file as your backup.

4. **Test the transfer without writing.** Load a compatible BIN or CUW and choose **Dry run**. Nothing is erased: a full CUW compares the engine and TCM, then finishes. A completed content mismatch is expected when the selected calibration differs. Power-cycle the ECM afterward before Read IDs or another operation.
5. **Write when you choose.** **Write ECU** is a separate action with its own power-cycle guide and **five-second hold** to confirm. It does not repeat the dry run. CUW updates still verify each core after writing it. A completed dry run gives more confidence in the connection, but does not guarantee erase/program success or stable power.

**Already tuned by a service such as OTT?** Some custom tunes block ECU reads. If **Read IDs** works but your tune blocks **Read ECU**, use a Toyota CUW that matches your ECU and transmission as your stock base in Tune. The CUW contains Toyota’s factory calibration. To keep a copy of your installed custom tune, ask your tuner for the original tune file.

If metadata reads are also blocked, YotaFlash can obtain the installed calibration’s loader password from an exact matching stock CUW. It checks your selected CUW first, then your [CUW folder](cuw/README.md), using the live calibration ID and the package’s registered SHA-256. This requires the CUW that **installs your current calibration**, which may differ from the update you want to flash. A tune that changed the loader password may still prevent access; this fallback has been tested with the virtual ECU, not an OTT-tuned truck.

**Looking for a stock Tacoma update?** The first post in TacomaWorld’s [ECU TSB Update thread](https://www.tacomaworld.com/threads/ecu-tsb-update.562550/) has CUW downloads for third-generation Tacomas. Match your calibration ID and transmission, then extract the `.cuw` into `~/yotaflash/cuw/` or set `YOTAFLASH_CUW_DIR` to your package folder. [CUW package guide](cuw/README.md) · [Write and recovery guide](webui/README.md)

## Project

YotaFlash is independent software for research and off-road or competition use on vehicles you own. ECU programming carries risk. You are responsible for emissions compliance and use the software without warranty. Toyota firmware is supplied by the user. The project-owned software is licensed under the [YotaFlash Noncommercial License 1.0](LICENSE); third-party components retain their own licenses. The documentation describes observable diagnostic behavior as a factual reference.

[License](LICENSE) · [Commercial licensing](COMMERCIAL-LICENSE.md) · [Contributor agreement](CLA.md) · [Development](DEVELOPMENT.md) · [Contributing](CONTRIBUTING.md)
