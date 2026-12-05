# Built-in calibration-map XDFs

These 14 TunerPro definitions use the layouts from the files
`tools/gen_calmap_xdf.py` writes into `tuning/` in the
[Tacoma research repository](https://github.com/bachajon/tacoma), at commit
[`63a5e07`](https://github.com/bachajon/tacoma/commit/63a5e07571cd7acd91de570618af663b3df65bf8),
except `89663-04B31-04B33.xdf`, which is from
[`f020195`](https://github.com/bachajon/tacoma/commit/f020195b0fa06764f95849fc9809cc2b20d791a0)
(422 additional stock calibration definitions verified through capture comparison).
The bundled file omits a supplemental code patch and retains the stock item IDs; `tuning/` also holds two older XDFs the generator did not write,
which are not bundled. The generator checks every item against the stock
images before it writes anything; `tuning/CALMAP-XDF.md` there documents the
units, the edit rules and each build's differences. Update addresses, dimensions and equations in the generator. The release copies use neutral display labels and omit private capture paths.

Tune reads the exact calibration ID at `0x100C` and uses the `xdf` field in the
[calibration registry](../../registry/calibrations.json) to select the embedded file.
Multiple calibration IDs can share a definition. An entry without `xdf` has no built-in map.

| File | Calibration IDs | Image | Items |
| --- | --- | --- | ---: |
| `89663-04B31-04B33.xdf` | `89663-04B31-`, `89663-04B33-` | 2 MiB | 756 |
| `89663-04A61.xdf` | `89663-04A61-` | 2 MiB | 334 |
| `89663-04B04.xdf` | `89663-04B04-` | 1.5 MiB | 335 |
| `89663-04B81-04B82-04B83.xdf` | `89663-04B81-`, `89663-04B82-`, `89663-04B83-` | 2 MiB | 338 |
| `89663-04C21.xdf` | `89663-04C21-` | 2 MiB | 338 |
| `89663-04A71-04A72.xdf` | `89663-04A71-`, `89663-04A72-` | 2 MiB | 75 |
| `89663-04B42.xdf` | `89663-04B42-` | 2 MiB | 75 |
| `89663-04B91.xdf` | `89663-04B91-` | 2 MiB | 75 |
| `89663-04B14.xdf` | `89663-04B14-` | 1.5 MiB | 76 |
| `89665-04070.xdf` | `89665-04070-A` | 1.25 MiB | 113 |
| `89665-04072.xdf` | `89665-04072-` | 1.25 MiB | 113 |
| `89665-04014.xdf` | `89665-04014-` | 1.25 MiB | 113 |
| `89665-04041.xdf` | `89665-04041-` | 1.25 MiB | 113 |
| `89665-04101.xdf` | `89665-04101-` | 1.25 MiB | 117 |

The calibration ID only picks the file. `Builtin.Check` decides whether it
applies: the image must be the size of the XDF's region, every item must lie
inside it, and every table whose X axis is stored in 16 bits must have its
Denso dims header just before X. A curve, whose Y is not stored, has its count
two words before X (`[n][sh] X`); a table has its X and Y counts in the slots
of `[nx][ny] X`, `[nx][ny][sh] X` or `[nx][ny][nz][sh] X`. With another
build's image the tables sit elsewhere (8 bytes between 04070 and 04072,
-0x6B0 for most 04A61 tables against 04B31), and the Virtual ECU's synthetic
image carries the real ID `89663-04B82-`, so the ID alone would apply the
wrong layout. Each stock image with its tables moved 2 to 8 bytes either way
fails its own file's check (`TestBuiltinsRefuseDisplacedImages`).

## Refresh

When refreshing, merge upstream definition changes into the bundled XDFs. Review changed descriptions, titles and unit labels for editor names and capture paths. Preserve scaling equations, units and uncertainty notes. After reviewing an update, refresh the complete-file fingerprints in `internal/tune/builtin_test.go` for the changed definitions. From the repository root, with `TACOMA` set to the research checkout, run:

```sh
YOTAFLASH_TACOMA_REPO="$TACOMA" go test -count=1 -run 'TestBuiltin' ./internal/tune/
YOTAFLASH_TUNE_IMAGES=<directory of stock BINs> go test -count=1 -run 'TestBuiltin' ./internal/tune/
```

Then update the commit above. `TestBuiltinsMatchTheTacomaRepo` compares every
bundled file with `tuning/` in `YOTAFLASH_TACOMA_REPO`, and fails on a file the
generator wrote there that is not bundled. To add a mapping, set `xdf` to the
exact filename on the matching registry entry. For a new definition, place the
file in this folder and rebuild YotaFlash. `TestBuiltinIndex` checks that registry
references resolve and every bundled file has an assignment. With `YOTAFLASH_TUNE_IMAGES`, each stock image must pass its
own file's check, fail every other file's, and fail its own when moved a few
bytes.
