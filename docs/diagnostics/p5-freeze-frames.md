# P5 engine freeze-frame preview

The Diagnostics page can discover and read DTC-linked P5 snapshots from the
engine route, with a separate base-record lookup preview. It decodes 27 reviewed measurements, checks snapshot-specific availability, and
preserves other captured fields as raw values. This is a synthetic-ECU interoperability result, not full
freeze-frame parity or hardware validation. The implementation was informed by
installed-library traces; it is not a strict clean-room result.

## Sequence and format

The bounded read sends `10 01`, `10 03`, then `19 03`. For each distinct DTC in
the advertisement it sends `19 04 <DTC, three bytes> FF`. An explicit NRC 31
triggers one request per advertised record. Other refusals, timeouts and malformed
responses stop that path. Earlier complete records remain visible on failure.

It also reads `19 05 FF`, even when `19 03` is empty or unsupported. NRC 12/31
triggers a bounded `19 05 01` through `19 05 0E` sweep, as observed in Techstream.
An individual NRC 31 means that numbered record is unavailable. All fourteen
returning NRC 12 means unsupported. Mixed unsupported/supported records produce
an incomplete-read error rather than claiming complete coverage. A service-level
NRC 11 stops this path as unsupported. Cleanup sends `10 01`
with its own two-second context, including after cancellation or failure.
Each exchange has a two-second bound; the whole operation has a 30-second bound
and at most 64 advertised records. It never sends clear, write, routine, or
security-access services. The existing authenticated API and adapter lease apply.

The observed identification response is `59 03` followed by four-byte entries:
three-byte DTC and snapshot number. The observed P5 read response is `59 04`,
three-byte DTC, status, then one or more records. Each record has a snapshot
number, item count, and items containing a big-endian two-byte identifier, a
one-byte body length, and that many data bytes. This length-delimited format is
P5-specific; it must not be applied blindly to generic UDS snapshots.

Duplicate/missing records, unadvertised record numbers, bad echoes, impossible
lengths and trailing fragments fail the read. A valid unknown item remains raw
and cannot desynchronize the next item. A supported known item with an unreviewed body length
is shown as undecodable; fields beyond the returned body are unsupported. Returned timestamps are read times, not event times.
Snapshot numbers are retained without inventing an event chronology.

A DID may produce several rows with distinct signal keys. All length-delimited
bodies in one record are collected before support predicates are evaluated, so
field order cannot change availability. Prerequisites never come from another
snapshot or a live response. A clear support flag produces **Not supported in
this snapshot**, with the captured bytes retained and no numeric value or unit.
A missing prerequisite produces **Availability unknown**. Current reviewed
conversions still require exact body lengths; unreviewed layout variants do not
silently reuse a conversion.

`59 03` alone means this discovery path advertised no snapshots. NRC 11/12 is
shown as unsupported. Other refusals and malformed replies are failures, never
successful empty results. Previously displayed rows are cleared before a fresh
read. The two paths have separate outcomes and record namespaces. Empty discovery does
not suppress the numbered lookup; equal DTC/record numbers from the two paths
are not merged. OBD and extended numbered groups are explicitly not claimed checked.

## Database joins and native trace

Shared source: Techstream 18.00.008 `NA/DB/Engine_P5.ddb`, SHA-256
`82b8e6faab24dffd2fc9c910f0193f98d22a70355186a46ddb8e183e8dfcbc81`.
The readable, embedded `internal/diagnostics/data/p5-freeze-preview.json` records
both source hashes, source row, signal key, independently selected snapshot ID,
support mode and snapshot-condition provenance.
The existing reviewed measurement catalog provides names, units and conversions.

In the 64-byte table `0x3E` record, offset 54 is the live ID and offset 56 is
the snapshot ID. Bit 1 of byte 32 enables freeze-frame use. Offset 40 is a
separate snapshot support-condition reference; offsets 44/46 describe the field
bit range. Table `0x3D` supplies support modes 0/1/2. Mode 1 uses a bit in the
byte preceding the final field byte. The snapshot-specific condition table
`0x50` has 12-byte rows: condition key at 0, shared variable reference at 2,
first/last bits at 6/8 and protocol kind at 11. Only kind 7, a two-byte DID
variable, and the traced nonzero-bit predicate are accepted.

Fuel-pressure conditions 4–7 resolve shared variable 1292 to `3F6D`, with
bits 7, 6, 4 and 3 respectively. Their live counterparts use `1F6D`; the live
condition object is explicitly replaced. The manufacturer database SHA-256 is
`63ee18391421a7b02996eef282bc8ea3251889981d9cf9e1722e89f4952cb19e`.
The distance-unit selector is independently checked to share snapshot `0403`
and the reviewed bit layout. The importer rejects unresolved predicates,
duplicate variants/signals, mismatched unit selectors, source rows or hashes.
Shared DIDs remain separate signals, rather than being collapsed into one row.

Reviewed library locations:

- `GetDiagCodeP5_DT.dll` `10007FA0`: function-frame `0xCE` identification request;
  `10008150`: four-byte snapshot advertisements.
- `GetDiagCodeP5_DT.dll` `100041B0`: function-frame `0xCF`, per-DTC all-record read;
  `10004E30`: record count and per-item length parsing; `10004940`: individual
  advertised-record fallback.
- `GetDiagCodeP5_DT.dll` `10006230`: function-frame `0xD0`, all numbered records;
  `100065C0`: base records `01`–`0E` fallback; `10006A60`: numbered response parser.
  The main dispatcher calls this the predictive-code path. Its response places
  the record number before the three-byte DTC, status and item count. Items use
  the same length-delimited parser and shared physical-conversion routine.
- `CommandCommon.dll` `10082EE0` / `10082F60`: DTC/record placement;
  `10082FD0`: snapshot category classification.
- `CommandCommon.dll` `10083200`: snapshot ID lookup using offset `0x38`;
  `10083380`: snapshot-specific availability checks; `100873B0`: field extraction;
  `100842A0`: label, unit and physical conversion lookup; `10087D90`: nonzero
  support-bit extraction from the same snapshot record.

These are private research references. Vendor binaries/decompiled code are not
bundled with YotaFlash. Wire captures establish the actual request bytes.

## Native and browser comparison

The fixture uses generated memory, a synthetic VIN, no real BIN and firmware
writes disabled. Techstream was operated through the user-authorized SSH/Windows
UI helper. No real ECU or vehicle was contacted.

| Measurement | Live ID | Snapshot ID | Stored bytes | Native display | YotaFlash SI display |
| --- | --- | --- | --- | --- | --- |
| Coolant temperature | 1F05 | 3F05 | 7D | 185 F | 85 °C |
| Engine speed | 1F0C | 3F0C | 2EE0 | 3000 rpm | 3000 rpm |
| Vehicle speed | 1F0D | 3F0D | 48 | 45 MPH | 72 km/h |
| Intake air temperature | 1F0F | 3F0F | 46 | 86 F | 30 °C |
| Mass airflow | 1F10 | 3F10 | 04D2 | 12.34 gm/sec | 12.34 g/s |
| Battery voltage | 1F42 | 3F42 | 38A4 | 14.5 V | 14.5 V |

The initial fixture deliberately retained live IDs and produced a recognized
DTC-linked snapshot with no displayed parameters. The corrected IDs displayed
all six values. This guards against assuming that live IDs are valid snapshot
IDs or deriving snapshot IDs by an unverified arithmetic rule. All six stored
values differ from the fixture's live measurements.

The YotaFlash browser displayed the six stored values with raw bytes and a
separate read timestamp. A subsequent empty fixture removed all prior rows and
reported no advertised P5 DTC-linked snapshots. Browser controls were released,
with no console errors. The capture logger now distinguishes DTC lists from
snapshot references/data; older traces retain their original misleading generic
code-count annotation.

Evidence is under `tacoma/evidence/2026-12-24-techstream-catalog/freeze/`.
Tests cover malformed/truncated messages, unknown IDs, separate live/snapshot
identifiers, duplicate and omitted records, operation bounds, cancellation,
cleanup failures, authorization, Origin checks, adapter exclusion, and simulator
module isolation. Importer and existing diagnostic UI tests are also run.

## Additional native captures

The `freeze-fallback` fixture returns NRC 31 for `19 04 ... FF`, while record 1
answers normally. Techstream retries the combined request once, then requests
record 1 and displays the six measurements above. YotaFlash skips the redundant
retry after an explicit refusal and reads the advertised records once each.

The `freeze-numbered` fixture returns empty `59 03` and supplies the six fields
through `19 05 FF`. Techstream requests the payload. Its confirmed/pending tabs
remain empty for this engine configuration, even after selecting the DTC and
opening the enabled freeze-frame button. **This is wire/parser evidence, not
native display parity for the numbered path.** The traced common conversion
routine is shared, but native presentation of these predictive-code records
needs further investigation. YotaFlash labels them “Record-number lookup”.

The `freeze-numbered-fallback` fixture refuses `19 05 FF` with NRC 31 and
answers `19 05 01`; the other thirteen base records return NRC 31. Native
Techstream requests all fourteen base records, retrying each refusal once.
YotaFlash makes one request per number and retains explicit path outcomes.
Captures and UI observations are under
`tacoma/evidence/2026-12-24-techstream-catalog/freeze-paths/`.

## Remaining work

Native display rules for the predictive/numbered path, zero-count combined
response fallback, extended record groups `10`–`EF`, dynamic layout/unit
overrides, conditional snapshot support, event ordering/timestamps, additional
measurements, OBD freeze frames and other modules need separate implementation
and oracle validation. The current numbered parser deliberately rejects records
outside `01`–`0E` instead of silently discarding them. Native classification of
DTC-linked records 1/2 and higher ranges has been traced but is not yet advertised
as full event semantics in the UI.

## Extended snapshot validation

`freeze-extended-on` supplies 27 reviewed measurements in fourteen snapshot
DIDs. Native Techstream displayed all 27, plus separate distance-unit and
fuel-pressure support rows. The implementation combines those support/unit
facts with the associated measurement instead of duplicating auxiliary rows.
Snapshot-only bytes were used; the ordinary live list remained the earlier
six-value fixture.

| Snapshot DID | Measurements | Synthetic expected values |
| --- | --- | --- |
| 0403 | Distance, with unit selector | 12345 mile |
| 365F | Starter judgment | 1 |
| 3F6D | Four fuel pressures | 1000, 900, 300, 250 kPa |
| 3004 / 3005 | Drive / snow modes | Sport / ON |
| 3057 | Six throttle fields | 0.625, 1.250, 1.875, 2.500, 3.125, 3.750 V |
| 3059 | Six accelerator/start fields | 0.937 V, 1.562 V, 7.8 deg, 11.7 deg, 50.0%, 7 |
| 3F0E | Ignition timing | -14.0 deg |

Techstream's configured units show the four pressures as 145, 131, 44 and 36
psig; YotaFlash keeps the source conversion's kPa values. Existing temperature
and speed unit differences are documented above. This does not claim runtime
unit overrides or a general unit-preference implementation.

In `freeze-extended-off`, only the starter, snow-mode and four pressure support
flags change. Techstream removes those six numeric/status measurements and
shows the four pressure support rows as `Unsupp`. The remaining 21 measurements
are unchanged. YotaFlash retains all 27 rows but marks those six as unsupported,
with no value/unit and the original bytes available. This presentation difference
is intentional: it makes missing availability explicit without inventing zeros.


The local browser was tested against both extended fixtures. Availability-off
showed 21 values and six explicit unsupported rows; availability-on then showed
all 27 values without stale unsupported states. The read button was released
and the browser reported no console errors. Tests cover shared DIDs, source-hash
mismatches, predicate provenance, missing prerequisites, field order and
isolation between events. Evidence is retained under
`tacoma/evidence/2026-12-24-techstream-catalog/freeze-extended/`.
