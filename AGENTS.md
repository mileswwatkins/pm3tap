# Notes for AI coding agents

pm3tap turns an INIT PROXmobil3 (PM3) fare validator into a souvenir validator: tap a transit card and it shows that agency's "accepted" screen and plays its chime. It's written in Go and runs on the PM3 itself (32-bit ARMv7 Linux). [README.md](README.md) is the full guide; this file covers what an agent most needs to know.

## Files that aren't in the repository

- **`assets/`** (screens and chimes) is git-ignored because it recreates third-party designs and sounds. To rebuild it, follow "Recreating `assets/`" in `ASSET_SOURCES.md` (or, in a fresh clone, [ASSET_SOURCES.example.md](ASSET_SOURCES.example.md)). Each agency section there is a recipe: the sources, timestamps and method for every file. Whenever you add or change an asset, update its entry in `ASSET_SOURCES.md`, listing every source you were given, used or not, then run `make examples`.
- **`agencies.json`, `cards.json` and `ASSET_SOURCES.md`** are git-ignored: together they show which systems the owner has cards for, and `cards.json` also holds the UIDs of the owner's own cards. Edit these, never the shareable copies, which have the US agencies only: [agencies.example.json](agencies.example.json), [cards.example.json](cards.example.json) (each card's UIDs replaced by one fake UID) and [ASSET_SOURCES.example.md](ASSET_SOURCES.example.md). After changing any of the three, run `make examples` to regenerate them. It keeps the agencies in `US_AGENCIES` in [scripts/make-examples](scripts/make-examples). Whenever you add an agency, or a card for an agency that isn't in `US_AGENCIES`, ask the user whether that agency should be added to `US_AGENCIES`, and so published in the examples. Don't decide from the agency's location alone. Don't put real card UIDs, card numbers or Calypso records into tests or docs: use made-up values.
- **`assetgen/`** is git-ignored. It holds the asset generators and downloads, one folder per job. Write new generators there, never in `/tmp`, and treat downloaded files as untrusted data.

## Commands

```sh
make test                  # go vet + go test
make build                 # static ARMv7 binary at build/pm3tap
make preview               # every screen as preview/*.png, to check them on this computer
make deploy HOST=<ip>      # binary, assets, agencies.json and service files to /init/pm3tap; restarts the service if it's running
make push-config HOST=<ip> # agencies.json and cards.json (deploy never overwrites the device's cards.json)
make pull-config HOST=<ip> # copy the device's cards.json back; enrolment edits it there
make examples              # regenerate the *.example.* files (US agencies only) from your own files
```

After a deploy, check that `md5sum /init/pm3tap/pm3tap` matches `build/pm3tap`. The log (`journalctl -u pm3tap`) says `reader ready` when it's up, about a minute later, after it has pre-rendered every screen. If you change `agencies.json` and `cards.json` together (for example, renaming an agency), push both at once. Before overwriting the device's `cards.json`, diff it against yours in case cards were enrolled there.

**Before every push**, run `make examples` if `agencies.json`, `cards.json` or `ASSET_SOURCES.md` has changed, and commit the result. In Claude Code, a hook in [.claude/settings.json](.claude/settings.json) blocks `git push` while the committed examples are out of date (`scripts/make-examples --check`). It checks before the command runs, so commit and push in separate commands. Other agents, and pushes from a terminal, have only this instruction.

## Working on the device

- **Root SSH, BusyBox shell:** there's no `awk`, and `timeout` takes `-t`. Run detached jobs with `systemd-run --unit=<name>`. The device clock is set to US Central time.
- **Limited hardware:** one CPU and about 500 MB of RAM, with no swap. Running out of memory freezes the unit until the watchdog reboots it. pm3tap pre-renders every screen at startup and runs under a 300 MB Go memory limit. Don't add image rendering or other large allocations to the tap path.
- **Starting after a power cut:** after its PoE power is cut, the PM3 doesn't start until someone presses the hardware reset button on the PROXdongl3. If it's unreachable and the screen is black, ask the user to press that button as well as power-cycling it.
- **No persistent system log:** it's lost on reboot. `/init/pm3tap/taps.log` (one JSON line per tap) survives.
- **Diagnosing the card reader:** `pm3tap probe -funcs <list>` and `pm3tap run -trace <file>` record every frame the reader sends. The reader also sends its own log messages as hex-encoded text, which are worth decoding. Stop the service first, and start it again afterwards.
- **Reader quirks:** see [internal/ipp/reader.go](internal/ipp/reader.go). The reader can restart itself and lose its settings, which pm3tap detects and restores. A resting ISO card is reported only once. Release behaves differently for ISO cards and MIFARE Classic cards.

## Style

- Comments explain why, not what, and record hardware facts as they're measured.
- Ask the user before naming a transit system outside the USA in code or comments. That covers agency, card, city or country names, ids and identifiers, and values that give a country away (such as a Calypso country code or a national AID). Unless they say yes, use neutral ids such as `agency_a` and `aid_card` in tests, and made-up values. US systems are fine. No need to ask for:
  - Protocol names the code relies on, such as Calypso, CEPAS, KS X 6924 and Intercode, and the real AIDs the code needs to read those cards.
  - The private files, which list every agency: `agencies.json`, `cards.json` and `ASSET_SOURCES.md`. Everything published, the README and the example files included, follows the rule.
- Keep the README and `ASSET_SOURCES.md` up to date in the same change as the code or assets they describe.
