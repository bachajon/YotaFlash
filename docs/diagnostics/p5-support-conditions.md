# P5 data-list availability

This increment implements an independent, read-only evaluator for the reviewed
P5 availability rules. It does not treat every static database row as a supported
vehicle measurement. The native oracle is Techstream 18.00.008, synthetic Tacoma
configuration 12044, using the installed WiCAN J2534 driver over TCP.

## Database joins

`DatamonitorP5` (`0x23e`) identifies the data ID, inclusive field bit range,
physical conversion and optional support-condition key. `DataIdForDm` (`0x23d`)
provides the support mode. `DataIdBitForDm` (`0x23f`) references a variable in
the **manufacturer-wide** variable table in `Toyota.ddb`. It does not reference
table zero of `Engine_P5.ddb` or `ECT_P5.ddb`.

The shared variable supplies a two-byte data ID. For the reviewed predicate,
the referenced response body is tested over an inclusive MSB-first bit range;
any nonzero result satisfies the prerequisite. A prerequisite can reference the
same DID as the measurement or a separate DID.

The inspected NA Engine and ECT reference exports have 239 and 235 signal rows
with conditions, respectively. Each set uses 104 distinct referenced condition
records, all resolved by this join. The Engine condition table contains 124
records in total. These are shared database counts, not vehicle capability counts.

## Rules implemented

1. The measurement DID must have a known positive advertisement. An incomplete
   capability mask leaves unrepresented IDs unknown.
2. The actual data response must contain the field's final bit. The live preview
   additionally requires the exact body length reviewed for that descriptor.
3. Modes 0 and 2 use that length check. Mode 1 also tests the corresponding bit
   in the byte immediately preceding the field's final byte. The evaluator does
   not invent semantics for mode-1 fields ending in the first body byte.
4. A resolved conditional bit test must pass before displaying the measurement.
   Missing, rejected or truncated prerequisite responses do not become zero-filled
   successful responses.

The native traces used are `CommandCommon.dll` support selection at `0x10063070`
and conditional bit evaluation at `0x10064920`, plus `KgpDataCtrl.dll` variable
accessors at `0x1002556a` and `0x100256aa`. The native code also contains value
comparison/inversion, recursive support lookup and force-visible paths. They are
not enabled by this evaluator. No seed/key or access-control logic is involved.

## Native test inputs and displayed values

The paired fixtures advertise the same DIDs and contain identical measurement
bytes. Only the first body byte of each added DID changes between scenarios.

| Measurement | DID | Body with flags on | Native displayed value | YotaFlash metric value |
| --- | --- | --- | --- | --- |
| Total distance traveled | `0103` | `01 00 30 39` | 12345, separate unit row km | 12345 km |
| Starter start judgment signal | `165F` | `01 01` | 1 | 1 |
| Target fuel pressure (high) | `1F6D` | `1B 00 64 00 5A 00 00 1E 00 19` | 145 psig | 1000 kPa |
| Fuel pressure (high) | same | same | 131 psig | 900 kPa |
| Target fuel pressure (low) / pressure 2 | same | same | 44 psig | 300 kPa |
| Fuel pressure (low) / pressure 2 | same | same | 36 psig | 250 kPa |

The native All Data group shows all six additions. The Primary group excludes
distance and starter status. YotaFlash currently presents the reviewed subset
without reproducing the native group filters. Native pressure values use the
installed user's imperial unit preference; YotaFlash uses the source metric
conversion. A single observed value per field does not validate every boundary,
imperial formatting rule or real vehicle's runtime layout.

With the flags cleared and a fresh native connection, the four pressure values
and starter-status value disappear. The pressure support rows show `Unsupp`.
Distance is an important exception: native raw signal 744 (source row 728) stays
at 12345 while the separate unit signal 743 (row 727, pattern 118) shows
`-No Data-`. YotaFlash therefore retains the raw value with unit `Unknown`.
At this increment, only selector byte 1 → km was reviewed in the preview's unit
lookup. The later [display-pattern validation](p5-display-patterns.md) adds
selector 2 → mile; other selectors remain unknown. The older conditionally converted distance rows
are not substituted for this raw native display path.

The final browser comparison reproduced twelve live values with flags enabled
and seven live values plus five unsupported rows with flags disabled. Both Stop
actions restored the default session and closed the link; no browser console
warnings or errors were observed. The paired captures and observations are
hashed in the private evidence manifest. Focused Go race tests, seven importer
tests and eight diagnostic JavaScript tests passed.

## Runtime behavior

The twelve-entry preview keeps each signal distinct even when multiple fields
share one DID. It reads that DID only once per polling round. Every round obtains
fresh values, rechecks the prerequisites and clears an unavailable measurement
instead of labeling its old value live. Initialization data is not reused as the
first displayed sample. Reconnects and adapter changes discard prior state.

Stop/cancellation still holds the exclusive adapter lock through bounded default
session restoration and link cleanup. Only the reviewed diagnostic session and
read-data requests are sent. This work adds no actuator, routine, clear or write
request. Tests cover shared reads, availability transitions, incomplete masks,
short replies, cancellation and cleanup failures. Hardware validation is pending.

Source hashes:

- Engine: `82b8e6faab24dffd2fc9c910f0193f98d22a70355186a46ddb8e183e8dfcbc81`
- ECT: `3ccede15a89f13d08378ae56ff8518ad570e4b3521073d48ff67324a22223fbb`
- Manufacturer: `63ee18391421a7b02996eef282bc8ea3251889981d9cf9e1722e89f4952cb19e`
- CommandCommon: `07547a9e47378d37c3ef7d96c2f33f6c62c4151626d98d3f3ff03b7c74909de7`
- KgpDataCtrl: `e5235bc0c241c6a450fe461031eed0915675032b1db994bd54d98818fac88aa9`

Private oracle screenshots, captures and decompiled traces are retained under
`tacoma/evidence/2026-12-24-techstream-catalog/data-list/support-flags/`; vendor
executables and decompiled implementations are not bundled with YotaFlash.
