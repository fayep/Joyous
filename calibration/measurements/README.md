# Panel colour measurements

Meter readings of the inks of our own panels, kept with the code that uses
them. Lab is the source of truth; RGB is derived from it.

These are per-panel measurements, not product constants: another unit of the
same model will differ (batch, age, temperature, lighting). Use them as a
reference and re-measure each panel rather than copying another panel's
values.

| Panel | Folder | Meter | Illuminant/observer | Used by |
|---|---|---|---|---|
| Lounge Samsung (31") | `samsung-lounge/` | Variable ColorMuse 3 (via VT Inspire), 45/0, M2 | D65 / 10° | device colour override `samsung:B0F2F657D5CD` |
| InkJoy 10" | `inkjoy-10/` | same | D65 / 10° | device colour override `D0CF13EF4080` |
| InkJoy 28.5" (8 inks: + goldenrod, orange) | `inkjoy-28/` | same | D65 / 10° | device colour override `3844BE396C90` |
| 13" (Seeed, InkJoy clone) | `seeed-13/` | same | D65 / 10° | device colour override `94A990D08BE0` |
| reMarkable Paper Pro | `remarkable-paper-pro/` | same | D65 / 10° | `paletteRemarkableDisplay` (joyous-hub/remarkable.go) |

The device overrides in the hub's `color_overrides.json` are these Lab
readings converted to sRGB (checked 12 Dec 2026: within ΔE 0.2-1.0, up to
2.2 where an ink lies outside sRGB, e.g. the 13"'s yellow). The 7"
(GooDisplay) has not been meter-measured; it still uses photo-derived
values.

The Samsung, InkJoy and 13" readings were taken on 27-28 Nov 2026; one
`Scanned Color <date>-<ink>.csv` export per ink, unedited. Originals are in
`~/colormuse/<panel>/`.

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
