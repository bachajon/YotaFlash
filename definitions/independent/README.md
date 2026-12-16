# Independent calibration definitions

This directory contains YotaFlash's independently recovered and image-validated
TunerPro XDF definitions for the third-generation Tacoma 2GR-FKS engine and
AC60 transmission. They are research artifacts, not Toyota or tuner-provided
metadata.

The manifest in this directory groups definitions by vehicle model and records
the calibration IDs, source SHA-256 values, and bin-decode note for each pack.
When Tune opens a Toyota Gen-2 image, YotaFlash now loads the matching reviewed
XDF from this manifest automatically. An unknown calibration still falls back
to structural scanning or an explicitly supplied XDF/A2L/native definition;
YotaFlash never applies a nearby calibration's definition.

## Included builds

Engine definitions are in `engine/`:

- `89663-04A61.xdf`
- `89663-04A71-04A72.xdf`
- `89663-04B04.xdf`
- `89663-04B14.xdf`
- `89663-04B31-04B33.xdf`
- `89663-04B42.xdf`
- `89663-04B81-04B82-04B83.xdf`
- `89663-04B91.xdf`
- `89663-04C21.xdf`

TCM definitions are in `tcm/`:

- `89665-04014.xdf`
- `89665-04041.xdf`
- `89665-04070.xdf`
- `89665-04072.xdf`
- `89665-04101.xdf`

The older `89663-04B33.xdf` and `89663-04B31-candidates.xdf` files are not
included because their mappings were explicitly marked as heuristic or
unverified. Capture-only definitions are not included either. The base
04B31/04B33 file here is generated from the reviewed static catalog with that
import disabled. Its original 311 tables and 23 constants passed the two-image
round-trip checks. The two additional thermistor curves bring this file to
313 tables. The per-build files carry the independently verified
relocations documented by the Tacoma research.

Every engine XDF includes **Coolant thermistor conversion** and **Intake air
thermistor conversion**. Their input is the ADC count after the firmware shifts
it right by two bits. Their signed output is in °C at 5/512 °C per count.
The research traces each diagnostic reading through its RAM writer to its ROM
curve. After regenerating the base XDFs, run
`reports/04B31-temperature/export_xdf.py` in the research checkout with the
engine XDF directory as its argument. Add `--check` to verify the exports.

These definitions intentionally omit unresolved, emissions/protection, and
vendor-specific tables. Their descriptions use neutral functional terminology
for concepts that are also commonly named in public tuning documentation, such
as ignition timing, throttle/airload efficiency, shift points, and
torque-converter lockup. Exact commercial product labels remain in the Tacoma
research workspace as an oracle and are not copied into these shipped
definitions. A public name alone is not evidence that a map has been located;
the underlying table still needs independent image and code validation. Always
bench-test an edit and keep the original image before writing an ECU.

## Provenance and validation

`manifest.json` is the machine-readable registry. Each definition points to a
Markdown decode note under `docs/`, one or more immutable plaintext-image
SHA-256 values, and the SHA-256 of each CUW package available in the source
corpus. Some stock images have no matching CUW package in the corpus; those
entries say so and use the image hash as the provenance anchor. The registry is
model-scoped so another vehicle can add a sibling model entry without changing
the Toyota detector or editor schema.

The source research lives in the separate Tacoma research workspace. The
canonical notes are `tuning/CALMAP-XDF.md`, and the generator is
`tools/gen_calmap_xdf.py`. The files in this directory are checked-in exports of
that research, so the runtime does not depend on the Tacoma checkout or on any
private capture tree.

The definitions were validated against plaintext stock images for their listed
calibration IDs: table dimensions, byte spans, axes, expected values, image
relations, overlap rules, and XDF round trips. A definition is only valid for
the calibration IDs named by its filename and header; a nearby calibration is
not a safe substitute.
