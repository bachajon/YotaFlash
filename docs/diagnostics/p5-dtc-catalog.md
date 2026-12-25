# P5 trouble-code descriptions

This increment attaches exact three-byte DTC descriptions to the existing engine
code read. It is independent implementation informed by installed-library traces,
not a strict clean-room implementation. Vendor executables and decompiled code
are not shipped. It does not add clearing, programming, or security access.

## Reference data and applicability

The readable JSON catalogs contain 1,506 Engine rows and 1,505 ECT rows from
Techstream 18.00.008's shared P5 databases. Both have 1,505 distinct three-byte
keys. These counts describe reference vocabulary, not supported faults on a
particular truck. Each row retains its source index, labels, exception fields,
raw bytes, and source hashes. The offline importer is
`tools/diagnosticcatalog/export_dtc_reference.py`.

The Go catalog is loaded once and indexed by module and full three-byte key.
Powertrain UDS reports use the reviewed Engine/ECT paths. Every reviewed P5
module is also available through the authenticated read-only
`/api/diagnostics/dtc-reference?module=<module>&id=<full-id>` endpoint and the
Diagnostics reference lookup. The endpoint requires the complete rendered ID,
including the failure-type suffix (for example `P0555-12`), and returns
`reference_only: true`. It never acquires the adapter lock, sends a request,
clears a code, or treats a base-code-only lookup as a match. Body-module
catalogs remain vocabulary references until their native request and cleanup
sequences are independently traced.

The numeric key includes the failure-type byte. For example, `P2120-14` and
`P2120-1F` are distinct descriptions. Unknown codes remain visible without an
invented description. Duplicate keys, conditional rows, and rows whose native
display flag is off remain undescribed until their applicability is established.
YotaFlash does not hide a reported fault solely because a catalog display flag
is off.

`U1104-87` has two Engine rows: a default and an exception variant (exception
780, flag 2). Picking the first row would discard unresolved applicability.
The ECT catalog has one unconditional row for that key. `U1317-57` has its native
display flag off in both catalogs.

OBD reports contain a base code without the UDS failure type. If exactly one UDS
fault has the same base code, the existing association is retained. If multiple
UDS failure types match, the OBD report now gets a separate row rather than being
attached to the first one. OBD-only descriptions retain the generic base-code
dictionary, not the P5 three-byte dictionary.

## Traced record layout

`KgpDataCtrl.dll` exposes a 68-byte `DiagCodeP5` record (table `0x41`, selector
`0x241`). Its key is the little-endian u32 at offset 44; the diagnostic signature
at bytes 0–43 agrees with the J2012 rendering of the three-byte value in every
extracted row. Label references at 48, 52 and 56 resolve the name, failure-type
description and comment. Exception ID is at 60 and exception flag at 66.

`CommandCommon.dll`, `CGetDiagCodeP5Base::SetDiagCodeData` at `0x1007c9e0`, reads
the catalog, checks byte 64 before adding a known description, and obtains name
and division-name strings separately. Missing records use a generated code and
an unknown-description marker. Fields at 62–63 and 65 are preserved without
assigning broader meanings.

The 12-byte `DTCStatusMask` records (table `0x42`, selector `0x242`) have a u32
category key at 0 and secondary u16 key at 4. The shared consumer at
`0x1007cfb0` combines byte 9 values to form the requested status mask; the
consumer at `0x1007c990` classifies a status when
`(status & record[8]) == record[9]`. The importer therefore names bytes 8/9
`match_mask` and `match_value`. It retains the other fields and does not turn
these reference rows into executable commands or claim all category semantics
are validated.

## Native and browser validation

The firmware-write-disabled `dtc-known` fixture provides six UDS faults, five
OBD base codes, and no freeze-frame support. Native Techstream, configuration
12044, showed these separate enhanced-code rows:

| Full code | Native description |
| --- | --- |
| P0010-13 | A Camshaft Position Actuator Bank 1 Circuit Open |
| P0171-00 | System Too Lean Bank 1 |
| P2120-14 | Throttle/Pedal Position Sensor/Switch "D" Circuit Short to Ground or Open |
| P2120-1F | Throttle/Pedal Position Sensor/Switch "D" Circuit Intermittent |
| U0155-87 | Lost Communication with Instrument Panel Cluster (IPC) Control Module Missing Message |
| P3FFF-99 | Unknown (`???`) |

YotaFlash's browser showed the same five known descriptions and an explicit
unresolved description for the sixth. After the OBD association correction it
showed a seventh, OBD-only `P2120` row; neither UDS failure type inherited an
ambiguous OBD status. No browser warnings or errors were observed.

The separate `dtc-empty` fixture returned no faults: native Techstream displayed
`None` with MIL off, and YotaFlash displayed `No codes` with zero rows. Loading
the description catalog did not create reported faults.

The native capture reads `19 02 0D` after entering the extended session. It also
probes snapshot identification (`19 03`), then `19 05 FF` with fallback records
`01` through `0E` when the fixture refuses the subfunction. These are separate
from looking up descriptions. Blank native freeze-frame columns cannot be
interpreted as a successful decoded-snapshot test. The screen repeatedly polls
while open and returns to the default session; YotaFlash's existing manual read
uses `19 02 2D` to retain historical failures. This increment does not claim
wire-sequence or freeze-frame parity.

Validation includes synthetic importer bounds/signature/variant tests, Go catalog
and OBD-association tests, native/browser comparison, JavaScript formatting
tests, and a Go race run over the affected DTC paths. No real ECU was contacted.

## Provenance

| Source | SHA-256 |
| --- | --- |
| NA/DB/Engine_P5.ddb | `82b8e6faab24dffd2fc9c910f0193f98d22a70355186a46ddb8e183e8dfcbc81` |
| NA/DB/ECT_P5.ddb | `3ccede15a89f13d08378ae56ff8518ad570e4b3521073d48ff67324a22223fbb` |
| KgpDataCtrl.dll | `e5235bc0c241c6a450fe461031eed0915675032b1db994bd54d98818fac88aa9` |
| CommandCommon.dll | `07547a9e47378d37c3ef7d96c2f33f6c62c4151626d98d3f3ff03b7c74909de7` |

Captures, native screenshots, observations and their manifest are retained in
the research repository under
`evidence/2026-12-24-techstream-catalog/dtc/`. Remaining work includes native
status-matrix tests, snapshot decoding, database applicability selection, and
per-ECU health reports.
