# P5 data-list interoperability

This is an implementation/research checkpoint, not a claim of complete data-list
support. Static traces use installed Techstream 18.00.008 as the oracle. No
physical ECU was contacted. The initial six-parameter native-UI experiment is
recorded below. The preview has since expanded to twelve measurements with
reviewed availability checks; see [P5 support conditions](p5-support-conditions.md)
for the newer evidence and remaining limits.
Decompiled code remains private research evidence outside the application.

## Table relationships

ECU-table selectors use the `0x200` range. The offline container stores their low
byte. These joins are established by the database accessors and the data-monitor
item builder, not by matching plausible text alone.

| Table | Row size | Reviewed fields (byte offsets) |
| --- | --- | --- |
| DataIdForDm `0x23d` | 8 | Data-ID lookup key at 2; support mode at 6 |
| DatamonitorP5 `0x23e` | 64 | Name string ID at 24; signal key at 36; conditional support key at 38; physical key at 42; bit range at 44/46; sort key at 48; display-pattern key at 50; data ID at 54 |
| PhyData `0x20d` | 24 | Default multiplier/divisor/offset at 0/4/8; key at 12; unit key at 14; sign mode at 20; decimal metadata at 21 |
| Unit `0x20f` | 12 | Name string ID at 0; key at 4 |
| DataIdBitForDm `0x23f` | 16 | Conditional-support key at 0; remaining predicate bytes retained raw |

`KgpDataCtrl.dll` preferred VAs: monitor lookup `10028719`, name join
`1002857a`, physical lookup `10040e59`, unit lookup `1004f249`, unit name join
`1004f0ab`. `DataMonitorPhase5_DT.dll` at `1000c8d0` joins physical and unit
records into the display item. The item builder at `1000bb40` also takes runtime
field information from the monitor cache. Database positions alone are not a
complete specification of the assembled polling packet.

## Extracted scope

| Shared database | Signal rows | Distinct linked data IDs | Unresolved data-ID links | Rows with extra support conditions |
| --- | ---: | ---: | ---: | ---: |
| Engine_P5 | 2,167 | 720 | 26 | 239 |
| ECT_P5 | 2,077 | 709 | 26 | 235 |

These catalogs overlap and span multiple vehicles. They must not be added up as
4,244 unique Tacoma features. Both have 25 zero data-ID references and a
`FFFF`-adjacent `FFFE` reference labelled Number of DTC; the importer preserves
all of these as unresolved rather than inventing read requests. Duplicate names
and keys are not deduplicated. Missing unit records remain explicit empty joins,
matching the native display fallback; missing required conversion/condition
records fail extraction.

Engine database SHA-256:
`82b8e6faab24dffd2fc9c910f0193f98d22a70355186a46ddb8e183e8dfcbc81`.
ECT database SHA-256:
`3ccede15a89f13d08378ae56ff8518ad570e4b3521073d48ff67324a22223fbb`.

Examples of linked defaults include Engine Speed (`1F0C`, multiplier 1,
divisor 4, offset 0, rpm) and Coolant Temperature (`1F05`, multiplier 1,
divisor 1, offset -40, degrees Celsius). These examples establish catalog
meaning, not support on the connected vehicle or permission to poll it.

## Support discovery

`CommandCommon.dll` `CreateEnableDataIdList` at `100569d0` gets function 200
through the management database. For engine categories 372 and 374, function 200
resolves to frame 977, request `22 01 01`, with a positive-service check. The
native caller takes at most 32 body bytes after the response header, decodes
group flags, and queries advertised groups except `F300` on this path.

`AnalyzeFrameData` at `10057950` establishes two MSB-first bitmap layouts:

* Group bit n names base `n * 256`.
* Page bit n names `base + n + 1`; bit 255 is excluded from a full page.

The independent Go decoder implements just these body layouts. It validates
length and page alignment and retains coverage for short replies. It does not
send requests, validate transport headers, or treat an advertised ID as a fully
supported signal. Header correlation, ECU/session identity and query sequencing
must be handled by a separately reviewed caller.

`CheckSupportPid` at `10063070` then checks the data ID, response length, support
mode, optional support bits/value conditions and cached per-signal results.
Later cases and specialized support paths remain to be fully specified. A
negative response or missing page must not become an all-zero capability mask.

## Numeric conversion and runtime overrides

`DatMonCommon.dll` packet conversion has an ordinary integer path and several
special formats. The ordinary path supports signed interpretation, multiplication,
integer division and offset; special paths include packed/time-like formats.
The ordinary helper at RVA `0x7480` has now been executed natively in the installed
32-bit Windows DLL for 1,521 inputs spanning all 131 distinct integer-conversion
shapes in the two extracted catalogs, plus signed boundary cases. The independent
Go converter matches all results: interpret the sign, multiply and divide with
truncation toward zero, then add the offset and retain the low 32 bits. Go also
reports overflow explicitly. This is fixed-point integer output, not final
display formatting. Special formats, enumeration labels and runtime packet
layouts remain unvalidated.

The hash-pinned native output is retained in
`internal/diagnostics/testdata/native-p5-integer.json`. The separate research
manifest retains the harness, inputs and full output. No vendor DLL or decompiled
implementation is bundled. The helper run opened no diagnostic adapter.

`CCmdCommSignalLSBP5` at `1001f960` can replace scale coefficients for phase codes
`14`, `15` and `34` (hex). `GetSignalLSB` at `1001f9b0` consults selector `0x240`,
checks advertised support and a read result, then adjusts the coefficients.
The inspected Engine_P5 and ECT_P5 containers have no `0x40` table segment.
This still needs to be represented when supporting other ECU databases; blindly
applying one global conversion scheme would lose native behavior.

## Validation and next gates

The importer has synthetic tests for label/unit joins, duplicate keys, missing
references, unresolved data IDs, truncated layouts and invalid strings. Both
installed databases extract successfully. Go tests cover all 256 bitmap positions,
short coverage, empty support, malformed lengths and the highest page boundary.
These are specification tests, not a claim of native runtime equivalence.

Before offering live data lists: correlate accepted native support responses,
finish conditional support predicates, trace runtime packet layout and formatting,
validate a small set of values against Techstream on the virtual ECU, and then
add a bounded cancellable polling UI. Dynamic-ID setup, active tests and utility
commands are separate operations with their own session/cleanup requirements.

Private artifacts and source hashes are retained in the Tacoma research tree at
`evidence/2026-12-24-techstream-catalog/data-list/manifest.json`.

## Explicit synthetic measurements

`tools/diagnosticfixture` presents six fixed engine measurements over the existing
WiCAN J2534 simulator. It defaults to loopback, requires a new capture path, uses
only a deterministic synthetic image and disables firmware writes. An explicit
network bind permits the authorized Windows oracle to connect. The fixture's
support masks advertise only its supplied DIDs; other groups and values retain
negative responses. The ordinary simulator has no data list unless one is
explicitly attached, and engine/TCM fixtures are independent. The native UI has now accepted discovery and displayed all six supplied values;
the measurements below record that bounded validation. This does not establish
support for other signals or real vehicles.


## Native UI and YotaFlash preview validation

On 2026-12-24, Techstream 18.00.008 configuration 12044 connected through the
installed WiCAN DLL to the explicit synthetic J2534 fixture. SSH launched a
restricted desktop helper in the existing interactive user session. It navigated
Connect to Vehicle → Offline Mode → 2019 Tacoma / 2GR-FKS / Smart Key /
Radar Cruise → Engine → Data List. The temporary scheduled task was removed
when native capture finished.

| DID | Response body | Native displayed value | Preview metric value |
| --- | --- | --- | --- |
| 1F05 | 64 | 140 F | 60 °C |
| 1F0C | 0F A0 | 1000 rpm | 1000 rpm |
| 1F0D | 00 | 0 MPH | 0 km/h |
| 1F0F | 41 | 77 F | 25 °C |
| 1F10 | 01 5E | 3.50 gm/sec | 3.50 g/s |
| 1F42 | 34 BC | 13.5 V | 13.5 V |

These are six fixed native observations, not exhaustive numeric or unit-preference
validation. Nonzero imperial vehicle-speed conversion is not claimed.
The native trace includes `22 01 01`, positive group/page responses and successful
individual reads. `2C 03 F3 01` and `2C 03 F3 02` were rejected by the fixture;
Techstream continued with individual reads. The preview uses only that bounded
individual-read subset; it does not attempt dynamic-ID setup.

The opt-in fixture now answers `22 F1 86` from its actual core session state.
Session entry, default-session restoration and a virtual power cycle are tested.
The ordinary simulator remains unchanged when no data-list fixture is attached.

`internal/diagnostics/p5_preview.json` contains the six reviewed descriptors,
source database hash and row/key provenance. Runtime code first correlates
positive support replies, distinguishes unknown short-mask coverage from a
cleared bit, and reads only advertised reviewed DIDs. Unexpected lengths and
conversion overflow stop the run. No generic database row becomes executable.

The Diagnostics live-data preview samples for at most 30 seconds. Each exchange
is bounded; Stop cancels only the matching stream and retains adapter ownership
through a separately bounded default-session cleanup. The stream reports its
finished state after cleanup, so the browser does not enable another operation
prematurely. Closing the browser cancels through the request context. Errors
remain visible, and stopped values are labelled as last samples. Changing the
adapter clears old measurements.

Validation: native screenshots and captures; all six values independently decoded;
virtual-ECU API checks for token/adapter exclusion, support/header/length failures,
short masks, cancellation and cleanup; browser start → stop → immediate restart
using the network fixture. All six browser values matched the metric table above.
The retained capture distinguishes the Windows native client from the Mac preview
client. No flash image, routine or security-access operation was performed.

Conditional predicates, runtime scaling overrides, specialized formats, packed
polling, full TCM lists and the rest of Techstream diagnostics remain open work.
