# FrameTidy

FrameTidy organizes photo and video archives by capture date and orientation. The `plan` command previews where files will go. The `apply` command copies files from a saved plan, verifies them with SHA-256, and leaves the originals in place.

## Quick start on Windows

Building FrameTidy requires Go 1.23 or later. Video requires `ffprobe.exe` from FFmpeg. Pass its path with `--ffprobe`, place it next to `frametidy.exe`, or add its directory to `PATH`. FrameTidy reads JPEG metadata on its own. [Download Go](https://go.dev/dl/) · [FFmpeg builds for Windows](https://ffmpeg.org/download.html#build-windows)

Build the program and create a plan from the project root. Substitute your own paths and choose a destination outside the source folder.

```powershell
go build -o frametidy.exe .
.\frametidy.exe plan --src 'D:\Media' --dst 'D:\Archive' --out .\plan.json
```

Open `plan.json` and review `entries`, `summary`, and `scan_errors` if present. Then run the copy.

```powershell
.\frametidy.exe apply --plan .\plan.json
```

`plan` prints a human-readable report by default. Use `--json` to write JSON to stdout or `--out` to save a new UTF-8 file outside the source folder in any version of PowerShell. Choose a new filename each time you save a plan. Run `plan --help` or `apply --help` to see all options.

## Sorting and copying rules

- FrameTidy recursively scans for JPEGs and supported video files. Destination paths follow `YYYY\MM\category\filename` or `unknown-date\category\filename`. Categories are `photos`, `horizontal`, `vertical`, `square`, and `review`.
- JPEG dates come from the EXIF `DateTimeOriginal` tag. For video, FrameTidy checks `com.apple.quicktime.creationdate`, `date_recorded`, and `creation_time` in that order. Video orientation accounts for rotation and pixel aspect ratio. Files with metadata errors go into `review`.
- `apply` checks the temporary copy's size and SHA-256 before giving it the final name. On reruns, it verifies existing copies and skips matches. An existing file with different content or multiple entries sharing a destination produce a conflict. Other entries continue to be processed.
- `plan` can exit with code 0 even if the report contains errors or conflicts. Review the report before copying. `apply` returns exit code 1 if it encounters a conflict or error.

Supported photo extensions are `.jpg` and `.jpeg`. Video extensions are `.mp4`, `.m4v`, `.mov`, `.avi`, `.mkv`, `.webm`, `.3gp`, `.3g2`, `.mts`, `.m2ts`, `.ts`, `.mpg`, `.mpeg`, `.wmv`, `.flv`, and `.mxf`. Video support depends on the `ffprobe` build.

## Checks before committing

```powershell
go build ./...
go test ./...
go vet ./...
git status --short
```

Keep local tools, sample media, and reports in `.frametidy-dev/`. Saved plans contain absolute paths to archive files.
