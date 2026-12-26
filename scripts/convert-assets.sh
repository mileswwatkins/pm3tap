#!/bin/sh
# Convert an accepted screen and/or chime into the formats pm3tap expects.
#   scripts/convert-assets.sh <agency-id> <file> [<file>]
# <agency-id> is an id from agencies.json (a place, e.g. chicago or bay_area).
# Each file is treated as the accepted screen if it is an image, otherwise as
# a chime:
#   image (png/jpg/gif/webp/...) -> assets/<id>/accepted.png, fit within 1440x840
#   audio (mp3/m4a/wav/...)      -> assets/<id>/chime.wav (44.1 kHz mono 16-bit)
set -eu
[ $# -ge 2 ] || { sed -n '2,8p' "$0"; exit 2; }
id=$1
shift
dir="$(cd "$(dirname "$0")/.." && pwd)/assets/$id"
mkdir -p "$dir"
for f in "$@"; do
	case "$(printf %s "$f" | tr '[:upper:]' '[:lower:]')" in
	*.png | *.jpg | *.jpeg | *.gif | *.webp | *.bmp | *.tif | *.tiff)
		# Keep transparency; only shrink (pm3tap scales to the screen itself).
		ffmpeg -loglevel error -y -i "$f" -frames:v 1 \
			-vf "scale=w='min(iw,1440)':h='min(ih,840)':force_original_aspect_ratio=decrease" \
			-pix_fmt rgba "$dir/accepted.png"
		echo "wrote $dir/accepted.png"
		;;
	*.svg)
		echo "$f: export SVGs to PNG first (e.g. rsvg-convert -w 1440 in.svg > out.png)" >&2
		exit 1
		;;
	*)
		ffmpeg -loglevel error -y -i "$f" -ac 1 -ar 44100 -sample_fmt s16 "$dir/chime.wav"
		echo "wrote $dir/chime.wav"
		;;
	esac
done
