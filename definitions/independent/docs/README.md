# Bin-decode evidence

Each note in this directory backs one checked-in XDF. The XDF is not a guess
based on a label: its addresses, dimensions, byte order, and conversions were
derived from native instruction traces and then checked against the plaintext
stock image whose SHA-256 is recorded in `../manifest.json`.

The source research is maintained in the Tacoma analysis workspace. The
reproduction index for the engine is `reports/all-stock-readers/README.md`,
with the per-build instruction and consumer tables referenced below. The TCM
notes use the corresponding `tcm-*.tsv` and `tcm-*.json` native traces. The
checked-in notes preserve the reasoning and source filenames so a reviewer can
audit each definition without treating a commercial product name as evidence.

Only the calibration IDs listed in a note are supported. A nearby ID must not
inherit a definition merely because its image size is the same.
