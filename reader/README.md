# Read a Denso Gen-2 ECU

The Go reader uses the stock extended UDS session and ReadMemoryByAddress service.
See the [read protocol](../docs/read-protocol.md).

```sh
go build ./cmd/yotaflash
./yotaflash -self-test
./yotaflash -transport tcp://192.168.0.10:3333 -size auto -out dump.bin
./yotaflash -transport serial:///dev/cu.usbserial10 -size 1.5M -out dump.bin
```

The read sizes are `1.28M` (1.25 MiB), `1.5M`, and `2M` (default).
Select `-size auto` or
**Auto** in the web UI to compare the ROM signature against mirrors at the possible
flash endpoints. It compares the 36 bytes at `0x1000` with `0x13FFDC`,
`0x17FFDC`, and `0x1FFFDC`. If detection reports no unique match, select the
size explicitly. Auto detection has virtual coverage at all three sizes.

For a partial dump, pass `-start` and an exclusive `-end`. Use `-block` to lower
the request size from its default of 250 bytes. Use `-expect-sha256` to verify
the output before YotaFlash saves it.

| URL | Interface |
| --- | --- |
| `tcp://host:3333` | SLCAN over TCP |
| `serial:///dev/cu.usbserialX` or `serial://COMx` | SLCAN over USB |
| `j2534://host:6809` | WiCAN native raw-CAN TCP server |
| `j2534dll://Driver key` | Installed Windows J2534 04.04 PassThru driver |

### Windows J2534 PassThru

Install the adapter vendor's driver. The Go executable must match the DLL's
architecture. For a 32-bit DLL, build with `GOARCH=386` in PowerShell:

```powershell
$env:GOARCH = '386'
go build -o yotaflash-386.exe ./cmd/yotaflash
reg query HKLM\SOFTWARE\PassThruSupport.04.04 /reg:32
```

Use the last component of the registered key in the interface URL. The driver
uses adapter-managed ISO-TP (J2534 protocol 6) for the physical engine/TCM
diagnostic and loader channels at 500 kbit/s. It submits complete payloads; the
adapter handles segmentation, flow control and the ECU's requested STmin.
A simultaneous raw CAN channel carries gateway traffic and monitors the loader
handoff. The driver must support both channels and message filters. Failure to
set up ISO-TP stops the operation; there is no automatic raw-frame fallback.
Functional OBD queries retain raw CAN handling. Builds support 32-bit and 64-bit
Windows; hardware results apply only to the adapters actually tested.

SLCAN and the direct WiCAN TCP transport continue to use host-managed ISO-TP.
Host `?gap=` / `-gaps` settings do not pace adapter-managed ISO-TP frames. On a
Windows J2534 driver, `-dry-run` and `-throughput` perform one full installed-image
verify pass and report payload submissions instead of claiming a CAN frame count.
The test uses the loader's `0x17` compare command without erasing or programming;
a passing result checks that transfer and comparison, not erase/program reliability.

Bench result (2026-12-04): the original WiCAN DLL with beta.17 firmware passed
all 320 records of a 04014 TCM verify over Wi-Fi in 41.9 seconds, using complete
ISO-TP payloads. No erase or programming was performed in that test.
