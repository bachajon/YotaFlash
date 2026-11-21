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
opens a classic CAN channel at 500 kbit/s. The Go DLL port builds for 32-bit and
64-bit Windows. Adapter-specific live validation is pending.
