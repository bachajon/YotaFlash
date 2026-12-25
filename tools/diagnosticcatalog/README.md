# Diagnostic catalog importer

This offline research tool reads structural facts from a locally installed
Techstream database. It never opens an adapter or sends diagnostic commands.
Vendor databases, executables, and decompiled source are not distributed here.

The application consumes reviewed JSON in `internal/diagnostics/data`. An import
is reference data, not permission to execute the bytes it contains.

P5 data-list reference extraction is documented in
[`data-list-findings.md`](../../docs/diagnostics/data-list-findings.md). It retains
raw records, unresolved data-ID links, duplicate-key variants and conversion
defaults. It does not establish live support or decode arbitrary replies:

```sh
python3 tools/diagnosticcatalog/export_monitor_reference.py /path/to/NA/DB/Engine_P5.ddb \
  --strings /path/to/expanded-M_English-table.bin --string-count 183244 \
  --output /tmp/engine-monitor-reference.json
```

P5 trouble-code reference extraction is documented in
[`p5-dtc-catalog.md`](../../docs/diagnostics/p5-dtc-catalog.md). Full three-byte
keys, failure-type descriptions, conditional variants, display flags, status
match fields and source hashes are retained. Catalog rows alone do not establish
vehicle faults or freeze-frame availability:

```sh
python3 tools/diagnosticcatalog/export_dtc_reference.py /path/to/NA/DB/Engine_P5.ddb \
  --module engine --strings /path/to/expanded-M_English-table.bin --string-count 183244 \
  --output /tmp/engine-dtc-reference.json
```

## Reproduce an extraction

The eight-signal transmission preview is a separately reviewed subset of the
ECT_P5 monitor reference. Its exporter keeps explicit standalone body lengths
and rejects ambiguous or conditional joins:

```sh
python3 tools/diagnosticcatalog/export_transmission_preview.py /tmp/ect-monitor-reference.json \
  --output /tmp/p5-transmission-preview.json
```

The 27 native-validated snapshot joins use a separate ID column and preserve
source-row and support-predicate provenance. Shared DIDs retain each signal. See [freeze-frame findings](../../docs/diagnostics/p5-freeze-frames.md):

```sh
python3 tools/diagnosticcatalog/export_freeze_preview.py /path/to/NA/DB/Engine_P5.ddb \
  --preview internal/diagnostics/p5_preview.json \
  --manufacturer /path/to/NA/DB/Toyota.ddb \
  --output /tmp/p5-freeze-preview.json
```

`expand_strings.ps1` uses the normal decompression export of the user-installed
Techstream 18 library on Windows. Run it with 32-bit Windows PowerShell. Its
current paths assume the standard installation and Public Documents output.
The expanded string table is private research material; do not commit it.

```sh
python3 tools/diagnosticcatalog/import_ddb.py /path/to/NA/DB/Toyota.ddb \
  --strings /path/to/expanded-M_English-table.bin --string-count 183244 \
  --model Tacoma --output /tmp/tacoma-catalog.json
python3 -m unittest discover -s tools/diagnosticcatalog -v
```

To export the complete P5 ECU management reference used by YotaFlash, provide
the same expanded English label table:

```bash
python3 tools/diagnosticcatalog/export_management_reference.py \
  /path/to/NA/DB/Toyota.ddb \
  --strings /path/to/expanded-M_English-table.bin \
  --string-count 183244 \
  --output internal/diagnostics/data/toyota-p5-management-full-reference.json
```

The exporter is read-only and emits reference records only. It does not emit
CAN addresses or executable diagnostic operations.

For a DDB whose matching expanded language table is available, the description
exporter can be used for any reviewed P5 database. Module names are lowercase
reference identifiers (for example `abs`, `epb`, or `meter`); they are catalog
labels only and do not enable probing or execution:

```bash
python3 tools/diagnosticcatalog/export_dtc_reference.py /path/to/NA/DB/ABS_P5.ddb \
  --module abs --strings /path/to/expanded-M_English-table.bin \
  --string-count 183244 --output /tmp/abs-dtc-reference.json
```

For a DDB whose matching expanded language table is not available, the
raw-key exporter preserves the numeric DTC key and unresolved label IDs:

```bash
python3 tools/diagnosticcatalog/export_raw_dtc_reference.py \
  /path/to/ABS_P5.ddb \
  --module abs \
  --output /tmp/abs-raw-dtc.json
```

Raw inventories are evidence only. They do not establish vehicle support,
fault status, applicability, or a safe clear operation.

The string count must come from the input table header, not from an assumption
that another Techstream version uses the same count. The observed count above
belongs to the installation recorded in `docs/diagnostics/implementation-status.md`.

## Established layouts

All numeric fields below are little endian. Offsets are relative to a record.

| Table | Record size | Reviewed fields |
| --- | ---: | --- |
| ECU category (`0x110`) | 76 | UTF-16 filename at 0, short name at 40; label ID at 60; ECU number at 68; protocol code at 72 |
| Vehicle name (`0x12b`) | 12 | Label ID at 0; 16-bit vehicle key at 4 |
| ECU group (`0x105`) | 12 | Label ID at 0; vehicle key at 4; group key at 6; group type at 11 |
| Installing ECU (`0x12c`) | 24 | Label ID at 0; group key at 4; ECU number at 6; ordering key at 22 |
| Vehicle labels (`0x12e`) | 12 | Label ID at 0; category at 4; value key at 6 |
| VIN decision (`0x13b`) | 32 | Selection keys for brand/model/year/engine at 4/6/8/10; option root at 12; vehicle key at 14 |
| Options (`0x12a`) | 16 | Label ID at 0; root at 4; level at 6; choice at 8; vehicle leaf at 10; next level at 12 |
| Communication frame (`0x111`) | 8 | Key at 0; variable references for request/mask/check at 2/4/6 |
| Communication settings (`0x11d`) | 16 | Send/receive timeout fields at 0/4; key at 10; retry count at 14 |
| Protocol info (`0x10d`) | 28 | ECU at 0; physical address at 8; extension at 10; logical bus at 24 |
| Function frame (`0x112`) | 16 | ECU at 0; function at 2; frame key at 6 |

Unresolved bytes are retained explicitly. Group type 1 has named group entries;
type 2 also exists and must not silently be treated as an ordinary group.
Vehicle key numbers are not years. Imported candidates may describe optional
equipment and multiple generations; they do not establish fitted equipment.

Named configurations follow `0x13b` to `0x12e` labels and traverse `0x12a`
option choices to a vehicle-key leaf. The current importer does not reproduce
protocol-dependent VIN matching or runtime option exclusions. It rejects cycles,
missing nodes, and ambiguous leaf/branch records. A missing old-generation
configuration is not filled in from a similarly named vehicle.

Candidate records retain their original byte span and add a `connection_check`
join. Installing-ECU offsets 8/10/19 provide the frame key, settings key, and
logical bus ID. A logical bus ID is not a CAN arbitration ID. The request and
reply mask/check come from the management variable table. Timeout values remain
marked `raw` until the lower communication layer's units and overrides are traced.

An empty frame is represented as `protocol_default`, never as an invented
TesterPresent request. In the 2019 configuration 12044, 28 of 29 candidates take
this path; occupant detection has an explicit `21 00` / `61 00` check with mask
`FF FF`. The protocol-default path delegates to `SendInt` and its initialization
logic. It cannot be implemented by treating the empty request as success.
The database settings retry count describes this call layer only; it does not
account for initialization retries deeper in the stack.

`export_routes.py` resolves the separately reviewed CAN initialization function
`0x67` through protocol, function and frame records. It accepts only the observed
`3E` / `3E00` initialization requests. Logical buses `0x12` and `0x22` retain
normal and extended physical addressing respectively; legacy addresses remain
unresolved. The generated catalog is reference-only and preserves source rows
and hashes. Ambiguous selected routes, source mismatch and unsupported requests
stop the export.

The application offers a separately constrained, one-attempt communication
check using these reviewed initialization fields. It does not execute arbitrary
database frames or claim the native retry/capability sequence is implemented.

```sh
python3 tools/diagnosticcatalog/export_routes.py /path/to/NA/DB/Toyota.ddb \
  --configurations internal/diagnostics/data/tacoma-configurations.json \
  --output internal/diagnostics/data/tacoma-discovery-routes.json
```

An existing native PDU capture can be correlated without contacting hardware:

```sh
python3 tools/diagnosticcatalog/compare_discovery_capture.py /path/to/native-pdus.log \
  --routes internal/diagnostics/data/tacoma-discovery-routes.json \
  --output /tmp/native-route-correlation.json
```

The report includes source hashes, timestamps, request counts, shared candidate
aliases and unmatched requests. A matching request is not evidence of response
semantics, fitted equipment or full diagnostic support.

## CUW links

`import_cuw_applicability.py` exports only ordinary vehicle and calibration
applicability fields from CUWs whose complete SHA-256 is already in the registry.
It does not export access data or decode firmware payloads.

```sh
python3 tools/diagnosticcatalog/import_cuw_applicability.py /path/to/stock-cuws \
  --registry internal/registry/calibrations.json \
  --output internal/diagnostics/data/cuw-applicability.json
python3 tools/diagnosticcatalog/export_configurations.py /tmp/tacoma-catalog.json \
  --first-year 2016 --last-year 2023 \
  --output internal/diagnostics/data/tacoma-configurations.json
```

Go's `OverlapsConfiguration` establishes only model/year/engine overlap. Exact
source/destination CID relations are provided separately by
`LinksForCalibration`. Neither is write authorization. CUW vehicle-type notation
is preserved literally, and optional body/chassis equipment cannot be inferred
from a powertrain update package.

The container has a 36-byte header, a directory of 32-bit table offsets, and
10-byte table headers (`kind`, `compression`, `record count`, `payload size`).
Variable data has six-byte offset/length entries and one-based record IDs.
The importer validates directory targets, counts, bounds, and cross-references.
Compressed payloads are not interpreted as raw records.

`table-types.json` records observed factory selector names. A recognized table
name does not imply that its record fields or behavior have been decoded.

## Evidence and limitations

Layout evidence comes from installed `KgpDataCtrl.dll` table lookup methods and
the database itself. Candidate group behavior was cross-referenced with
`GetMntEcuListV2_DT.dll`. Detailed observations and source hashes are retained in
the Tacoma research repository under `evidence/2026-12-24-techstream-catalog/`.
This is independent interoperability work, not a strict clean-room process.

Vehicle year/options resolution, command session rules, timing units, signal
conversion, and ECU feature availability require separate validation. No
generated candidate is automatically enabled for communication.
## Conditional P5 data-list references

`export_monitor_reference.py --manufacturer /path/to/NA/DB/Toyota.ddb`
resolves each ECU support-condition record's variable reference through the
manufacturer-wide variable table. The ECU-specific table numbered zero is a
different table and must not be used for this join. The export records both
source hashes, original row identity, bit ranges and the resolved data ID.
Without the manufacturer file, conditions remain explicitly unresolved.

Only the reviewed P5 nonzero-bit predicate is classified as resolved. Other
predicate kinds and malformed/unsupported variable payloads remain unreviewed;
the reference export never executes requests or establishes vehicle support.

## Display-pattern references

The exporter also joins `PatDisp` (`0x20e`): 24-byte records with a string ID at
offset 0, unsigned 32-bit value at 4, and pattern key at 12. Exception ID at 16
and exception flag at 23 remain explicit. All variants and source rows are
preserved, including duplicate values and empty labels; the importer does not
guess which variant an ECU or runtime context selects. Missing nonzero pattern
references are marked unresolved.

This join resolves patterns for 667 Engine and 641 ECT shared-catalog rows in
the inspected installation. It does not enable those measurements for polling.
The Go display-pattern decoder accepts only separately reviewed, unambiguous
raw-value mappings and returns an unknown result for an unlisted value.

