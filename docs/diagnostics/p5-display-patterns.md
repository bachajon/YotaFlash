# P5 named-state display

The fourteen-measurement preview adds drive mode and snow/second-start status.
It also resolves the distance unit selector for miles. These are read-only,
synthetic-ECU interoperability results with Techstream 18.00.008 and configuration
12044, not vehicle validation or full Data List parity.

## Reference decoding

The installed `KgpDataCtrl.dll` display-pattern table uses 24-byte records. Its
accessors establish label ID at offset 0, unsigned value at 4, pattern key at 12,
exception ID at 16 and an exception flag at 23. Relevant image addresses are
`0x10040144` (record addressing), `0x1003ff29` (pattern search), `0x10040038`
(value search), `0x1003fd8b` (label resolution), `0x1004017b` and `0x100401b7`
(exception fields). These are research references, not copied implementations.

The independent importer joins table `0x0e` to monitor records and retains
duplicate variants, source rows, raw records and unresolved references. It
resolves 667 Engine rows across 139 keys and 641 ECT rows across 128 keys.
All nonzero pattern references in these two extracts resolve. No linked entry
uses the exception fields; that does not establish exception semantics elsewhere.
The full vendor reference extracts remain outside the application repository.

The Go decoder accepts separately reviewed, unsigned identity-scaled enum fields.
Conflicting labels for the same value are rejected. Unknown values stay explicit
instead of becoming a zero, an OFF state or an invented default. General runtime
selection, exception-dependent labels and special encodings remain unimplemented.

## Native and browser comparison

| Field | Synthetic response body | Native All Data | YotaFlash |
| --- | --- | --- | --- |
| Drive mode, DID `1004` | `02` | Sport | Sport |
| Drive mode, DID `1004` | `FF` | -No Data- | Unknown (255) |
| Snow/second-start, DID `1005` | `01 01` | ON | ON |
| Snow/second-start, DID `1005` | `01 00` | OFF | OFF |
| Distance, DID `0103` | `02 00 30 39` | 12345; separate unit row mile | 12345 mile |
| Distance, DID `0103` | `FF 00 30 39` | 12345; unit -No Data- | 12345 Unknown |

Both fixtures advertise identical DIDs. The first byte of `1005` is its
availability flag, not the status value. The catalog retains the other drive-mode
labels from pattern 204, but only raw values 2 and 255 were exercised through the
native GUI in this increment. Pattern 29's ON and OFF values were both exercised.
The native Primary group omits these rows; All Data was used for comparison.

Both browser cases show nine live values and five not-advertised measurements.
Stop restores the default diagnostic session, disconnects and closes the link.
Neither case produced browser console errors. An unknown enum remains a fresh
received sample with an explicit unknown value; it is not marked as a known state.

## Cached state matters

An initial attempt reused a native vehicle session from the pressure fixture.
Techstream continued requesting a pressure DID not advertised by the replacement
fixture and eventually displayed A1050304. A fresh vehicle connection completed
the same enum scenario successfully. The failed attempt is retained in the trace;
it is not counted as a passing run or attributed to a particular negative reply
without further evidence. Techstream also retained the prior distance unit in its
vehicle sidebar while All Data showed the current unknown selector. Validation
uses the current Data List rows, not that cached sidebar.

## Evidence and validation

Native screenshots, UI snapshots, protocol captures, source snapshots and static
traces are hashed in the separate research manifest under
`tacoma/evidence/2026-12-24-techstream-catalog/data-list/display-patterns/`.
The enclosing manifest records installed source hashes. Application documentation
contains findings and independent code, not vendor binaries or decompiled code.

Validation: 23 Python importer tests, focused Go race tests for patterns, support
rules, preview decoding and live-data APIs, a successful application build, and
the paired native/browser observations above. No real ECU was contacted and the
synthetic fixture had firmware writes disabled throughout.
