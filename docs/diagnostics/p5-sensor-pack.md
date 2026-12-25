# P5 shared sensor replies

This increment expands the reviewed engine preview from 14 to 27 measurements.
Thirteen fields in three data replies were checked in native Techstream
18.00.008, Engine Data List, configuration 12044, then in YotaFlash. The fixture
contains synthetic data only and disables firmware writes. No physical ECU was
contacted.

## Native observations

| DID | Synthetic body | Measurement | Native value | Unit |
| --- | --- | --- | --- | --- |
| `1057` | `20 40 60 80 A0 C0` | Throttle position sensor 1 | 0.625 | V |
| same | same | Throttle position sensor 2 | 1.250 | V |
| same | same | Throttle fully closed learned value | 1.875 | V |
| same | same | Throttle open position 1 | 2.500 | V |
| same | same | Throttle open position 2 | 3.125 | V |
| same | same | Throttle request position | 3.750 | V |
| `1059` | `30 50 10 18 20 00 07` | Accelerator sensor 1 | 0.937 | V |
| same | same | Accelerator sensor 2 | 1.562 | V |
| same | same | Accelerator sensor 1 fully closed learned value | 7.8 | deg |
| same | same | Accelerator sensor 2 fully closed learned value | 11.7 | deg |
| same | same | Accelerator position | 50.0 | % |
| same | same | Engine starting torque control count | 7 | none |
| `1F0E` | `64` | Ignition timing cylinder 1 | -14.0 | deg |

Source monitor rows are 73–78, 85–90 and 203 in the inspected Engine_P5 database.
Their signal keys are 75–80, 87–92 and 213. Physical records 87, 91, 81, 31 and
125 supply the conversions and units. Each join has one conversion variant and
support mode 0, with no conditional support or display pattern. The catalog
retains those source identities. The source database hash is
`82b8e6faab24dffd2fc9c910f0193f98d22a70355186a46ddb8e183e8dfcbc81`.

The accelerator voltages exercise truncation before decimal formatting: native
displays 0.937 and 1.562, rather than rounding them to 0.938 and 1.563. The negative
ignition value exercises the conversion offset and sign formatting. Adjacent
fields have different values to reveal misplaced bit ranges. The reviewed
standalone body sizes are 6, 7 and 1 bytes; another size is rejected rather than
silently treated as the same layout. This does not validate every numeric
boundary or an ECU-reported scaling/layout override.

Native Primary displays five of the new fields; All Data displays all thirteen.
The current preview does not reproduce native group membership. It supplies a
text filter and an availability filter instead; they do not change ECU reads.

## Verification

The browser displayed all nineteen advertised values (six earlier measurements
plus these thirteen) and eight not-advertised rows. Availability filtering showed
19/27 rows; searching for throttle showed 6/27; an unmatched search showed 0/27.
Clearing the search restored the rows. Stop restored the default session and
closed the transport. Displayed values then became Last sample rather than Live.
No browser console errors were observed.

Focused diagnostic and live-API Go race tests passed, including all 27 native
value fixtures, short/unexpected response layouts, cancellation and adapter
exclusion. The eight diagnostic JavaScript tests and application build passed.
The fixture's new scenario is `sensor-pack`. Native screenshots, the paired
native/browser protocol capture, source snapshots and observations are retained
in the separate research evidence directory and covered by its SHA-256 manifest.

The live server still polls each shared DID once per round and decodes its fields
from that correlated reply. It sends no actuator, clear, routine or write command.
The old fourteen-measurement evidence remains intact; the new evidence extends it
rather than retroactively claiming the older runs validated these fields.

## Remaining work

This is still an explicitly reviewed engine subset. Broad catalog execution needs
runtime conversion/layout validation, additional condition semantics, native
group membership, other ECU protocols and hardware checks. Reference extraction
counts must not be presented as executable or vehicle-supported coverage.
