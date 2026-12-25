# P5 transmission live-data preview

The live-data view now selects Engine or Transmission. The existing engine
catalog remains separate; the transmission catalog contains eight reviewed
standalone DID layouts from ECT_P5. Selection is fixed during a running read.
Changing modules clears previous rows. The backend rejects unreviewed targets
before opening an adapter.

Both readers share the bounded support-discovery, sampling and session-cleanup
implementation. Transmission requests use `701/709`, never the engine route.
The reader starts default then extended session, reads `22 01 01` and relevant
support pages, and polls only advertised reviewed measurements. Stop restores
default session before releasing the adapter. No active test, write, clear or
security-access command is part of this operation.

## Native comparison

Techstream 18.00.008 Transmission → Data List, Tacoma configuration 12044,
was exercised against the `transmission-live` synthetic fixture. All eight
measurements appeared with the expected values:

| Measurement | DID | Synthetic body | Native display | YotaFlash SI display |
| --- | --- | --- | --- | --- |
| Engine speed | 1F0C | 2710 | 2500 rpm | 2500 rpm |
| Vehicle speed | 1F0D | 40 | 40 MPH | 64 km/h |
| Oil temperature No.1 | 1627 | 7800 | 176.0°F | 80.0°C |
| Oil temperature No.2 | 1628 | 8000 | 190.4°F | 88.0°C |
| NT sensor speed | 161A | 0929 | 2345 rpm | 2345 rpm |
| Output axis speed | 161B | 04D2 | 1234 rpm | 1234 rpm |
| Lock-up status | 1620 | 01 | ON | ON |
| Shift status | 1621 | 04 | 4th | 4th |

Native speed is rounded to whole MPH. The preview retains the catalog's metric
units. Oil temperatures use the database integer conversion, then one decimal
place. Shift and lock-up labels come from unconditional display patterns 225
and 224. Unknown enum values remain explicit; the catalog's `Invalid Value`
entry is not interpreted as a valid gear.

These are synthetic interoperability results, not hardware validation. The
broader shared ECT database includes other transmissions; its higher-gear labels
do not establish that a particular Tacoma has those gears. An advertised DID
must still have the exact reviewed length. Runtime scaling, dynamic layouts,
other measurements and additional diagnostic families remain unimplemented.

## Reproduction and evidence

`export_transmission_preview.py` selects eight explicit signal keys from the
independently decoded monitor reference. It refuses changed source hashes,
ambiguous joins, changed layouts/support modes and conditional display entries.
The embedded JSON retains row IDs, signal keys and source hashes. ECT_P5 SHA-256:
`3ccede15a89f13d08378ae56ff8518ad570e4b3521073d48ff67324a22223fbb`.

Native UI evidence and the wire capture are retained at
`tacoma/evidence/2026-12-24-techstream-catalog/transmission-live/`.
Go integration tests verify the eight decoded values, transmission-only routing,
Stop and cleanup. JavaScript unit tests exercise module selection and stale-row
clearing. The live-browser check of this UI increment was not completed because
the browser origin permission gate declined access; no alternate browser path
was used.
