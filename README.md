# photocurator

Find the best photo of every burst and the blurry or duplicate shots you can let go.
A single local binary: it scans a folder tree, measures focus, groups near-identical
shots taken seconds apart, and shows each group as thumbnails so you decide before
anything moves. Nothing is uploaded and nothing is ever deleted: rejected photos are
moved to a `.photocurator-quarantine/` folder inside the scanned folder.

Reads JPEG, HEIC (iPhone), and camera RAW (through the JPEG preview embedded in the file).

## Install

Download the archive for your system from the Releases page and put `photocurator`
somewhere on your `PATH`. Two Linux flavours exist:

| Archive | HEIC | Needs |
|---|---|---|
| `photocurator_<version>_<os>_<arch>` | no (HEIC files are skipped) | nothing |
| `photocurator_<version>_linux_amd64_heic` | yes | `libheif` (`sudo apt install libheif1`) |

Build from source: `go build ./cmd/photocurator` (portable), or `./build.sh` (HEIC,
needs a C compiler and `libheif-dev`).

## Use

    photocurator scan    <dir>      # classify files by real format, fill the cache
    photocurator analyze <dir>      # measure focus, find bursts, print the biggest groups
    photocurator serve   <dir>      # review groups in the browser at http://127.0.0.1:5015

The first pass over a large library is slow (it reads every photo); results are cached
in your user cache directory, so later runs only look at files that changed.

### Over SSH (no browser on the machine)

`serve` only listens on loopback. Forward the port to the computer you are sitting at:

    ssh -L 5015:127.0.0.1:5015 user@host      # then run `photocurator serve <dir>` on the host

and open <http://127.0.0.1:5015> in your local browser.

## Notes

* Sharpness is a relative score, not a calibrated threshold; judge groups by eye.
* Memory: roughly 0.5 GB while analysing HEIC with 8 workers; see the budget comment in
  `internal/heic/heic.go`. `analyze -workers N` lowers it.
* RAW support has only been tested on synthetic files so far.
* RAW+JPG pairs are treated as separate photos, and `.xmp` sidecars are not moved with them.
