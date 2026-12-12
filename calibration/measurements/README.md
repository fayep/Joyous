# Panel colour measurements

Meter readings of each panel's inks, kept with the code that uses them.
Lab is the source of truth; RGB is derived from it.

| Panel | Folder | Meter | Illuminant/observer | Used by |
|---|---|---|---|---|
| reMarkable Paper Pro | `remarkable-paper-pro/` | Variable ColorMuse 3 (via VT Inspire) | D65 / 10° | `paletteRemarkableDisplay` (joyous-hub/remarkable.go) |

The Samsung, 10", 28.5", 13" and 7" palettes have not been meter-measured
yet: they were read from photos of calibration charts (see the joyous-hub
palette comments).

## reMarkable Paper Pro (9 Dec 2026)

Originals are committed in rm-print (`calibration/`, commit 05b7f9f).

- `paper-pro-inks.csv`: one reading per native ink (the 8 RGB-cube corners,
  shown undithered), with the patch RGB and the meter's L, a, b.
- `grey-readings-2026-12-09.csv`: a grey ramp (white to grey 32) as the
  panel's own dither renders it, for checking predicted mixes.
- `paper-pro-patches.csv`, `paper-pro-chart.png`, `paper-pro-inks.png`: the
  charts that were measured.

ColorMuse exports land in the VT Inspire app's sandbox
(`~/Library/Containers/com.variabletech.app-store-vtinspire/Data/Documents/exports/`),
which other apps can't read: copy or share them out into this folder.
