# Central gateway preparation

YotaFlash prepares E9 ignition control, then a responding legacy Toyota central
gateway, before arming the engine and transmission loaders. These paths were
recovered from Toyota's CUW binaries and tested against a virtual vehicle.
Before E9 was implemented, the truck's subsequent on-device
job reached the end of both dry-run comparisons, then failed at a fresh TCM
login after confirmation. Its exported log excludes the on-device CAN traffic,
so the gateway exchange has not been independently verified frame by frame on
the vehicle. A successful bench write without a gateway does not validate it.

## Protocol

E9 uses CAN request/response IDs `750`/`758` with extended address `E9`.
Its preparation precedes every **new arm**, including a standalone dry run.
Dry run and Write ECU are separate app actions; the power-cycle guide starts
each operation before its identity checks and preparation.
The recovered executable sequence, shown as reassembled payloads, is:

```text
Tester -> E9        10 03
E9 -> tester        50 03 <four timing bytes>
Tester -> E9        22 20 01
E9 -> tester        62 20 01 A B
                    if (A & 40) != 0:
Tester -> E9        2E 20 01 A (B | 40)
E9 -> tester        6E 20 01
                    continue with 5F below
```

The two setting bytes are preserved except for setting bit `40` in B. If A
does not advertise that capability, no write is sent. An already-set bit is
written back unchanged, as CUW does. For example, settings `D3 A5` produce
`750#E9052E2001D3E5AA`, not a blind write of `40 40`.

Only a silent **initial** `10 03` probe is treated as an absent E9 node. An
explicit `7F 10 12` instead selects `10 70`, expecting a one-byte `50` reply.
That fallback alone tolerates unsupported responses `7F 10 11/12/13`.
Other refusals, malformed replies, incomplete ISO-TP, or silence after a
response stop preparation before arming or erasing either core.

The initial E9 wait is one second. Explicit response-pending (`7F <SID> 78`)
extends the receive interval to 5530 ms for the session/read/write sequence,
or 5000 ms for `10 70`, without resending. YotaFlash bounds pending time at
180 seconds from the first pending reply in both branches. This reproduces
the main E9 helper's time bound; the fallback's CUW helper instead has a
pending-count limit. Neither is a native CheckID acknowledgment timeout.

Requests use CAN ID `750`, responses `758`, with ISO-TP extended address `5F` in
both directions. That address precedes the ISO-TP PCI: single and consecutive
frames carry up to six payload bytes, and first frames carry five. The receiver
requests block size one with `5F 30 01 00 AA AA AA AA` when collecting the seed.

The following shows reassembled application payloads, not raw CAN frames:

```text
Tester -> gateway   3E                         detect legacy gateway
Gateway -> tester   7E
Tester -> gateway   27 51                      request seed
Gateway -> tester   67 51 <16-byte seed>
                    wait 100 ms
Tester -> gateway   27 52 <16-byte key>
Gateway -> tester   67 52 34
                    wait 100 ms
Tester -> gateway   10 60                      enter programming gateway mode
Gateway -> tester   50                         one-byte acknowledgment
                    wait 1500 ms
                    continue existing ECM/TCM programming entry
```

The submitted key is AES-128 ECB encryption of the 16-byte seed, without padding,
using key `83FA98419CDFD3C2021395B27259E507`. This is separate from the engine/TCM
UDS XOR key and the installed calibration's native-loader password.

An independently generated AES test vector is:

```text
seed: 000102030405060708090A0B0C0D0E0F
key:  332EB7E6080AE28E0C65A0D58CCCCA0A
```

## Detection and failure handling

Cold-boot recovery also performs E9 and gateway preparation, even when the
target application is silent. It then unlocks and arms only the applications
that answer `10 02`; the erased target is accessed through its existing native
loader. A healthy TCM is therefore prepared before recovery of a dead engine.
Explicit refusals, failed security exchanges and transport errors still stop
recovery. WiCAN's still-powered recovery retains the existing authenticated
session instead of repeating this sequence.

**Read IDs** runs only the `3E` / `3E 00` detection probes and displays a Gateway
row: **Detected**, **Not detected**, or **Unknown** if the exchange fails. The
newer branch displays **Detected (unsupported)**. Details are recorded in the
activity log. Identification does not request a gateway seed/key, change E9
settings, or enter gateway programming mode. Programming always probes again;
an earlier identification result never substitutes for live preparation.

- If the legacy probe is silent or negatively acknowledged, probe `3E 00`.
- Silence on both probes permits a gateway-free bench operation.
- A `7E 00` response identifies CUW's newer gateway branch. Its separate
  `27 21` / `27 22` authentication is not implemented; stop before arming the ECM.
  This gateway classification is distinct from the engine's P5-CAN protocol.
- A partial, malformed, refused, or stalled exchange with a detected gateway is
  an error. Do not continue as though no gateway existed.
- A seed response alone never marks the virtual gateway open. The correct key
  and successful `10 60` are both required.

E9 and 5F are separate logical targets even though they use the same CAN ID
pair. An E9 reply cannot satisfy a 5F request or vice versa. Our raw-CAN
extended-address transport does not change the adapter's normal-address
ECM/TCM ISO-TP settings or install persistent E9 receive filters.

## Official CUW lifecycle

Ghidra analysis of CUW 8.35.0.1 and its DLLs was checked against the installed
Windows binaries' SHA-256 hashes. Decoding `Parameter.ini` shows that the
`0P5-CAN86`, `0P5-CAN87`, and `0P5-CAN89` profiles select the writer built into
`Cuw.exe`, with both central-gateway preparation and automatic-ignition-off
cancellation enabled. They do not request an ignition cycle between cores.

The executable prepares `E9` before `5F`. Its E9 sequence is `10 03`, then
`22 20 01`. Given reply `62 20 01 A B`, it sends `2E 20 01 A (B | 40)` only if
`A & 40` is set. A specific `7F 10 12` response to the initial session request
selects a `10 70` fallback. Both the Go backend and the WiCAN script now implement
this sequence; a silent physical bench does not validate the responding branch.

Legacy gateway cleanup restores the adapter's addressing configuration and
removes a receive filter; it sends no gateway logout. CUW's periodic `3E 80`
every two seconds is in the newer `27 21/27 22` branch, not the legacy branch
above. No legacy keepalive requirement was found in the traced path.

The app offers **Dry run** and **Write ECU** as independent actions. A dry run
compares both cores, closes each with `65`, and finishes without offering a
write. Power-cycle before the next operation. A write has its own confirmation,
gateway preparation, and loader entry; it does not perform a pre-write `17`
comparison. CUW's strict post-write verification remains enabled. This avoids
relying on a dry-run session surviving confirmation or being reusable for erase.

## Implementation and validation

The host implementation is in `internal/ecu/ignition.go`, `gateway.go`, and
`gateway_transport.go`. Gateway traffic uses the raw CAN channel even when the
ECM/TCM diagnostic channels use adapter-managed ISO-TP. The WiCAN two-stage job
contains the same exchange and a standalone AES implementation in
`wican/toyota_gen2.be`; it does not need a computer callback during the job.

Tests cover independent AES vectors, exact transmitted frames, gateway absence,
truncated and out-of-order responses, negative responses, response-pending,
incorrect key acknowledgment, refused mode change, cancellation, and rejection
of the unsupported newer gateway branch. Integration tests require gateway
authentication before a complete engine-and-TCM dry run over both raw CAN and
adapter-managed ISO-TP; they assert that flash remains unchanged. The actual
Berry VM test harness exercises the WiCAN script, including a full simulated
CUW write with a gateway present.

E9 tests use the same independently specified request/response fixtures in Go
and the actual Berry VM. They cover bit preservation, absent capability,
already-set settings, absence, fallback, refusals, malformed acknowledgments,
pending replies and stalls. Full two-core dry runs and confirmed/cancelled
virtual writes require E9 before 5F. The simulator's ordering gate deliberately
detects an omitted step; it does not prove real gateways enforce that gate.

Run Go tests with `go test -race ./...`. Tests requiring local CUW fixtures need
those fixtures available as described in the development documentation. Berry
VM tests additionally use `YOTAFLASH_WICAN_SIM`; without that executable they
are skipped, not counted as hardware validation.

## Registry and hardware observations

Each known CUW attachment in `internal/registry/calibrations.json` now has a
`programming_profile`, the exact `KindOfECU + ContactType + CPUType` key from
its manifest, such as `0P5-CAN86`. Package SHA-256 and attachment identity tie
that profile to the installed/destination calibration records. These mappings
were checked against the packages, not inferred from image size. The registry
generator preserves them and derives new mappings only to researched profiles.

`internal/registry/gateway_profiles.json` records CUW version and binary hash,
the E9-before-5F preparation, and separate hardware/capture observations:

| Association | What the evidence establishes |
| --- | --- |
| `0P5-CAN86`, `0P5-CAN87`, `0P5-CAN89` | CUW selects the built-in writer, enables E9 cancellation and central gateway preparation, and does not request a power cycle between cores. |
| Engine hardware `04L01`, installed `04B31` / `04070-A`, vehicle | A legacy `67 51` seed response was captured. E9 is unobserved; this is not proof of completed gateway authentication. |
| CUW `04B33` / `04072`, bare bench | E9 and 5F probes were silent and the official update succeeded. Hardware ID was not captured with that exchange. |

Lookup APIs resolve an exact package hash and attachment to its profile, and
hardware **plus** calibration to observations. Unknown hardware stays unknown.
This registry is evidence metadata, not permission to skip probing or to select
an authentication method from an ECM part number. The installed vehicle's live
responses still select the supported path; a bare bench does not establish
what will be present when the same ECM is installed in a truck.

## Why cancel automatic ignition-off?

Toyota's [2019 Tacoma owner's manual, p. 198](https://cdn.dealereprocess.org/cdn/servicemanuals/toyota/2019-tacoma.pdf#page=198)
describes automatic power-off on Smart Key vehicles after more than an hour
in ignition ON, engine stopped, with the selector in Park (20 minutes in ACC).
Its [Techstream programming procedure, pp. 10–13](https://static.nhtsa.gov/odi/tsbs/2019/MC-10164330-9999.pdf)
requires ignition ON / engine OFF throughout programming and stable external
power. Taken together with CUW's `CAutomaticIGOFFCanceller`, the supported
interpretation is to prevent an automatic ignition shutdown during programming.
A battery maintainer does not itself cancel an ignition timer.

CAN carries the frames; ISO-TP addressing selects E9 or 5F, and Toyota defines
the meaning of DID `2001`. This is distinct from maintaining a diagnostic
session with `3E` TesterPresent, whose role is defined in
[AUTOSAR DCM §7.4.2.16](https://www.autosar.org/fileadmin/standards/R24-11/CP/AUTOSAR_CP_SWS_DiagnosticCommunicationManager.pdf#page=207).
No E9 or legacy-5F periodic keepalive or E9 restoration write was found in the
traced CUW helper. The duration/reset behavior of the cancellation on the truck
still needs measurement. We have no evidence that it inhibits engine starting,
overrides a deliberate ignition-off, or caused the earlier TCM login failure.
