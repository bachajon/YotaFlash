# Body-module diagnostic evidence

The reviewed P5 databases now include reference DTC catalogs for ABS, brake
booster, EPB, A/B CAN, A/C, Central Gateway, JB Unity, Meter and PSC. Their
status-mask tables consistently expose three native mask records with values
`01`, `08` and `10`, producing a reference mask set of `0x19`.

This differs from the independently traced engine and transmission sequence,
which requests `19 02 0D` and has the reviewed failed, pending and confirmed
categories. YotaFlash therefore keeps the body profiles as parser/reference
data and does not reuse the powertrain request mask or status labels.

## What is still unproven

The current Tacoma evidence set contains native `19 02` traffic for the engine
and transmission routes, but no complete body-module trace that proves all of:

1. the ECU-specific route and addressing;
2. session entry and initialization order;
3. the body-module DTC subfunction and requested mask;
4. status-category labels in Techstream's UI; and
5. default-session restoration and error cleanup.

The current evidence inventory was rechecked while adding the body catalogs:
the Techstream-catalog capture contains management, DTC and data-list database
extracts, but no body-module request/response capture. The existing CAN and
virtual-gateway captures concern engine/TCM programming and gateway handoff,
not body-module data-list or fault-read lifecycles. Database presence therefore
remains the only evidence for these body rows.

During the current synthetic Techstream session, selecting `ABS/VSC/TRAC` from
the 2019 Tacoma all-ECU screen and entering it produced wizard `S303-33`,
“Selected system is not responding or not available,” and changed the label to
`*ABS/VSC/TRAC`. This is useful discovery/status evidence, but it contains no
accepted body request or response and therefore does not authorize a body live
read implementation.

Database rows alone do not establish those runtime semantics. Until a native
trace or isolated virtual-ECU oracle supplies them, body-module live reads stay
disabled. The catalogs can be searched and the generic P5 parser can validate
captured replies, but no guessed request is sent.
