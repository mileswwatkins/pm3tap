# pm3tap

Turns a PROXmobil3 validator into a souvenir validator for transit cards from many agencies. Tap a card, and the screen shows that agency's "payment accepted" screen while the speaker plays its chime.

> **Who made what.** The code in this repository was written by an AI coding agent, directed and tested on real hardware by a human. Finding the source material for `assets/` (the photos, videos and logos behind each agency's screen and chime) was easier for a human to do.

Hardware facts come from https://wiki.pm3.dev and https://kevin.wallace.seattle.wa.us/pm3/. The protocol for the cVEND card reader is our own implementation, written from the wiki's description of it, and it is tested against the wiki's captured frames.

> **Disclaimer.** This is an unofficial hobby project. It is not affiliated with, endorsed by or sponsored by INIT, FEIG or any transit agency or operator named here. Agency names, card names, logos and trademarks belong to their owners and are used only to identify the systems involved. pm3tap is a souvenir display. It reads only enough from a card to tell which system it belongs to. It never charges a fare or writes to a card, and it must not be used to imitate a working fare validator. The screens and chimes it plays are not part of this repository (see [Step 2](#step-2-add-accepted-screens-and-chimes)).

The code is under the [MIT License](LICENSE). That covers this repository only, not the transit agencies' designs, names or sounds.

## How it works

| Part | Device | Notes |
|---|---|---|
| Card reader | FEIG cVEND on `/dev/ttymxc3` | IPP serial protocol (`internal/ipp`) |
| Screen | `/dev/fb0`, 800×480 BGRX | PNG/JPEG accepted screens are scaled and centered on `bg_color` |
| Sound | ALSA `aplay` | turns on the amplifier first (`NxExe pic32 valuewrite 0x07e0 1`) |
| Watchdog | writes `W` to `/dev/ttymxc2` every 20 s | the stock app normally does this; without it the unit reboots |

The configuration is split in two:

- **`agencies.json`**: the agencies whose validators are recreated, plus global settings. An entry can also be an area whose operators share one card system, such as `bay_area` for Clipper. Each agency id is a place, such as `chicago`, `new_york` or `puget_sound`. Its screen and chime are `assets/<agency-id>/accepted.png` and `assets/<agency-id>/chime.wav`.
- **`cards.json`**: the fare cards, the rules that recognise each one, and the `agency` it is shown as. Several cards can share an agency, for example two generations of one system's card.

Your own `agencies.json`, `cards.json` and `ASSET_SOURCES.md` are not in the repository (they are in `.gitignore`): `cards.json` holds the IDs of your physical cards, and the three together show which systems you have cards for. The repository has shareable copies instead, with **US agencies only**:

- **`agencies.example.json`**: the US agencies and the global settings.
- **`cards.example.json`**: the US cards and their rules, with each card's UIDs replaced by a single fake one such as `00000000000001`. Its other rules (application IDs, DESFire AIDs, Calypso environments, families) match anyone's card, so they work as they are.
- **`ASSET_SOURCES.example.md`**: the asset sources for the US agencies (see [Step 2](#step-2-add-accepted-screens-and-chimes)).

In a fresh clone, `make preview`, `make deploy` and `make push-config` copy `agencies.example.json` and `cards.example.json` to `agencies.json` and `cards.json` if they are missing. Add any other agencies and cards you have to those. After you change your own files, run `make examples` to refresh the three examples before committing. It keeps only the agencies listed in `US_AGENCIES` in [scripts/make-examples](scripts/make-examples), so add a new US agency there.

Each tap produces a **fingerprint**: the chip family, the UID, the DESFire application IDs, and which ISO application IDs answer a SELECT command. `cards.json` maps fingerprints to cards. It tries these rules in order:

1. `uids`: specific cards you enrolled
2. `desfire_aids`: any DESFire card that holds one of these applications
3. `select_aids`: any smartcard that answers one of these application IDs (for example a transit application's AID)
4. `families`: the chip family alone (last resort, e.g. `"mifare_classic"` if only one of your cards uses it)

## Step 0: Get root SSH

> **Security warning.** These steps enable root login over SSH, by key only (no password), on a device whose software dates from 2019 and doesn't get security updates. Anyone who gets your key, or finds a hole in that old SSH server, has full control of the PM3 and can reach your network from it. Use it only on a network you trust, never a public or shared one, and keep your private key safe. When you're not developing on it or adding new cards or assets, take the PM3 off your network: pm3tap doesn't need a network to run. The PM3 gets its power over Ethernet (PoE), so don't just unplug its cable. Instead, power it from a PoE injector or switch that isn't connected to your router, or unplug the injector's uplink cable.

### With a PROXdongl3 (no disassembly)

Follows https://wiki.pm3.dev/ssh. The dongle needs its `[TestMode]` EEPROM payload.

1. Format a USB stick as **FAT32, MBR, label `MP_SD`**. Find the stick's disk number first with `diskutil list`, because this erases it:
   `diskutil eraseDisk FAT32 MP_SD MBRFormat /dev/diskN`
2. Run `make usb-kit`, then `cp build/usb-kit/* /Volumes/MP_SD/ && diskutil eject MP_SD`. Optional: `make usb-kit PM3_PING_IP=<your computer's IP>` also makes the stick's `pm3-heartbeat.log` check that the PM3 can reach your computer, which helps if SSH won't connect.
3. Plug the stick into the **dongle's USB-A port** and power-cycle the unit over PoE. Then press the **hardware reset button on the dongle**: after a power cycle, the PM3 doesn't start until you do. Wait about 30–60 s.
4. Plug the stick back into your Mac and open `pm3-autorun.log`. It ends with `DONE` and lists the unit's IP addresses. (If the stick couldn't be written, the log is `/init/pm3-autorun.log` on the PM3 instead.)
5. Run `ssh root@<ip>`. Remove the stick and reboot to get the stock app back. SSH stays enabled.

## Step 1: Probe your cards

```sh
make deploy HOST=<ip>   # copies the binary, assets and service files to /init/pm3tap (and restarts pm3tap if it's running)
make probe  HOST=<ip>   # stops the stock app (and pm3tap), enables every card family, logs every frame
```

Tap each card 2–3 times. Each tap prints a `FINGERPRINT {...}` line, logs the raw frames, and appends both to `/init/pm3tap/probe.log`. This shows how the reader reports each card. FeliCa cards, such as Octopus and Japan's transit cards (Suica, PASMO, ICOCA), will produce nothing at all: the cVEND does not support FeliCa. Use the log to add `desfire_aids`, `select_aids`, or `families` rules that work for any card of that type.

## Step 2: Add accepted screens and chimes

```sh
scripts/convert-assets.sh chicago ~/Downloads/ventra-accepted.png ~/Downloads/ventra-chime.mp3   # agency id; either file, or both
make preview          # renders every screen to preview/*.png so you can check them on your Mac
make deploy HOST=<ip>
```

`assets/` is not in the repository (it is in `.gitignore`): the screens and chimes recreate other organisations' designs and sounds. A fresh clone has no assets. Each agency then shows its name in text and gets a buzzer beep until you add its files.

Your own `ASSET_SOURCES.md` records where every file in `assets/` came from (videos and timestamps, photos, logos), plus links that were tried and not used. Update it whenever an asset changes, then run `make examples`. It isn't in the repository: [ASSET_SOURCES.example.md](ASSET_SOURCES.example.md) is the shareable copy, with the US agencies only.

For anyone who clones the repository, `ASSET_SOURCES.example.md` has everything needed to rebuild `assets/` for those agencies: for each file, it names the sources, the frames or timestamps and the method. That is detailed enough for a generative AI coding agent to recreate the directory. Point the agent at the file: its "Recreating `assets/`" section is written for agents.

An agency with no accepted screen shows its name in text instead. One with no chime gets a buzzer beep.

### Settings in `agencies.json`

Besides the `agencies` list, `agencies.json` takes these optional top-level keys. A missing key, or an empty string, means the default. File paths are relative to `agencies.json`.

| Key | Example | Default | What it does |
|---|---|---|---|
| `volume` | `"103"` or `"59%"` | `"65%"` | Speaker level, passed to `amixer sset PCM`. Use either a step from 0 to 175 (each step is 0.5 dB) or a percentage of that range. |
| `audio_rate_hz` | `49434` | none (no correction) | Your unit's measured real audio sample rate. See below. |
| `idle_rotate` | `"10m"` | `"3h"` | How long each idle screen stays up before another is picked, as a Go duration (`"90s"`, `"10m"`, `"3h"`). It must be a positive duration: pm3tap refuses to start with an invalid or zero value. See [Idle screens](#idle-awaiting-tap-screens). |
| `idle_image` | `"idle.png"` | none ("TAP CARD") | Idle screen to show when no agency has an `idle.png`. It is ignored if any agency does. |
| `unknown_chime` | `"unknown.wav"` | none (the reader's low buzz) | WAV to play when a card isn't recognised. |

#### `audio_rate_hz`

The PM3's audio port can't produce exactly 48 kHz, the rate pm3tap asks for. The development unit really runs at about 49,434 Hz, roughly 3% fast. That causes two problems:
- **Sounds play sharp:** every sound comes out about half a semitone high and slightly short.
- **Pure tones sound rough:** the codec is clocked separately at a true 48 kHz, so it drops about 1,400 samples a second.

Setting `audio_rate_hz` to your unit's real rate fixes both:
- **Pitch:** pm3tap tells the audio system that each chime's sample rate is lower by the same ratio (48000 ÷ `audio_rate_hz`), so it plays at the right speed and pitch. This works for chimes at any sample rate.
- **Roughness:** it re-clocks the codec from the audio port's own bit clock, so the codec runs at the port's real rate and stops dropping samples.

The right value depends on the unit, so **measure it rather than copying `49434`**. A wrong value makes every sound flat or sharp by the difference. Leave the key out until you've measured, to play sounds uncorrected.

To measure it, time how long the hardware takes to play a known number of samples:

1. Stop pm3tap: `systemctl stop pm3tap`. It holds the audio device open.
2. Play 5 seconds' worth of silence (960,000 bytes of 48 kHz 16-bit stereo) straight to the hardware, and read `/proc/uptime` before and after:
   ```sh
   cat /proc/uptime; head -c 960000 /dev/zero | aplay -D hw:0,0 -t raw -f S16_LE -r 48000 -c 2; cat /proc/uptime
   ```
3. Do the same with 65 seconds' worth (12,480,000 bytes). Call the two elapsed times t5 and t65. Subtracting one from the other cancels out the time aplay takes to start and stop.
4. The real rate is 48000 × 60 ÷ (t65 − t5). For example, 60 s of audio played in 58.26 s gives 49,434 Hz.
5. Put it in `agencies.json` as `"audio_rate_hz": <rate>`, then run `make push-config` and `systemctl start pm3tap`.

#### Per-agency keys

Each entry in `agencies` has:
- **`id`:** the place, which is also the `assets/<id>/` folder name and what cards' `agency` refers to.
- **`name`:** shown in logs, and on screen when the agency has no `accepted.png`.
- **`bg_color`** (optional): fills the screen around an image that isn't 5:3.
- **`silent`** (optional, `true`): the real validators make no sound, so no chime or beep plays. An agency marked `silent` must not have a `chime.wav`; pm3tap refuses to start if it does.

### Idle ("awaiting tap") screens

An agency can also have `assets/<agency-id>/idle.png`, a 1500×900 full-bleed "awaiting tap" screen. While waiting for a tap, the PM3 shows one of these at random. It picks one at start-up, then a different one every `idle_rotate` (a Go duration, default `3h`), never the same agency twice in a row. After a card's accepted screen, it switches to that agency's idle screen if it has one, or else to another random one, and the `idle_rotate` timer restarts. If no agency has an `idle.png`, it shows `idle_image`, or else "TAP CARD".

`pm3tap show idle` draws a random idle screen; `pm3tap show idle:<agency-id>` draws a specific one. `preview` writes `idle-<agency-id>.png` for each.

## Step 3: Enroll and test

```sh
ssh root@<ip>
/init/pm3tap/pm3tap-pre.sh                 # stop the stock app (it comes back on reboot)
cd /init/pm3tap
./pm3tap show chicago                      # check the screen (an agency id, or a card id such as ventra)
./pm3tap play ventra                       # check the speaker (see "No sound" below)
./pm3tap enroll ventra                     # tap the Ventra card; its UID is saved to cards.json
./pm3tap run                               # tap cards; Ctrl-C to stop
```

Enrolling writes to the **device's** `cards.json`. Run `make pull-config` to copy it back to your Mac before you edit it locally, then `make push-config` to send both files back. `make deploy` always updates `agencies.json` and the assets (if you have a local `assets/` folder), but it never overwrites the device's `cards.json`.

**Once the service is installed** ([Step 4](#step-4-start-on-boot)), stop it before running any of these commands, for example to enroll a new card later. Otherwise two copies of pm3tap compete for the card reader and the screen. Start it again when you're done:

```sh
systemctl stop pm3tap
./pm3tap enroll ventra
systemctl start pm3tap
```

`make probe` does this for you.

## Step 4: Start on boot

```sh
make install-service HOST=<ip>   # masks the stock app (nx) and enables pm3tap.service
make logs HOST=<ip>
make uninstall-service HOST=<ip> # restore stock behaviour
```

Each tap is logged to `/init/pm3tap/taps.log` as a JSON line, with the card, its agency and the rule that matched.

## Troubleshooting

- **No sound:** some units need the stock app to set up audio once. Uncomment the three warm-up lines in `deploy/pm3tap-pre.sh`.
- **Black screen and no network after a power cut or power cycle:** the PM3 doesn't start again on its own when power returns. Press the **hardware reset button on the PROXdongl3**. Do this every time its PoE power is cut, including when you unplug it, a PoE switch or injector restarts, or there's a power outage.
- **Reboots after ~60 s:** the watchdog isn't being fed. Check that `/dev/ttymxc2` exists and that you didn't pass `-no-watchdog`.
- **Holding a card:** the accepted screen stays up for at least 2 seconds (`-hold`), and for an ISO card as long as it rests on the reader. MIFARE Classic cards always get 2 seconds, because the reader can't tell when they are lifted. A different card tapped while the screen is up is shown (and chimes) straight away.
- **Debug screen:** leave a card resting on the reader for 10 seconds. It has to be an ISO card (most cards; not MIFARE Classic ones such as People Mover or CharlieCard), because the reader only reports a resting card once, and pm3tap checks that it is still there by sending it commands (or, for a card that refuses them, such as Miami EASY, Clipper, older ORCA cards and Valley Metro, by releasing it and watching for the reader to report it again). The PM3 then shows its IP address, uptime and when pm3tap was last deployed, until a different card is tapped. `pm3tap show debug` draws it off-device. The reader sometimes stops reporting such a card after a release even though it is still there (on this PM3, nearly always the Valley Metro card), and then it gets only the 2 seconds.
- **Same card shown twice:** a card left on the reader stays quiet until you lift it and tap again, and the same card tapped again while its screen is still up is ignored; a different card is accepted at once. If a resting card repeats anyway, check the log's "still on the reader" lines and raise `stillOn` in `cmdRun`. Phone wallets use a new random UID on every read, so a phone left on the reader repeats every couple of seconds.
- **Card shows "UNKNOWN":** its UID and family are on screen and in `taps.log`. Enroll it, or add a rule.
- **Loud pop at the start of each chime:** by default, Linux's audio layer powers the codec's outputs down 5 seconds after a sound ends. Powering them back up for the next sound makes the speaker pop. pm3tap prevents this at startup in two ways:
  - It keeps the codec powered permanently, by setting every `/sys/devices/*/sound/*/pmdown_time` to its maximum.
  - It plays a continuous silent stream through the ALSA `dmix` device for as long as it runs. Every chime then mixes into an already-running stream, and the speaker never powers down or up.

  If the pops come back, look in pm3tap's log for `audio init: .../pmdown_time` errors, or for `audio: silence stream ended` repeating. Also check that nothing else plays straight to `hw:0,0`: that bypasses `dmix` and can't share the running stream. The `audio_rate_hz` measurement does this deliberately, which is why it starts with stopping pm3tap.
- **Sounds play sharp, or pure tones sound rough:** the PM3's audio hardware runs slightly faster than 48 kHz. Measure your unit's real rate and set `audio_rate_hz`; see [`audio_rate_hz`](#audio_rate_hz).

## Development

```sh
make test    # protocol codec tests (wiki frames), a simulated reader, rules, rendering
make build   # static ARMv7 binary at build/pm3tap
```

Without cloning the repository, you can build the PM3 binary with `go install`. The settings cross-compile it for the PM3's ARMv7 processor: without them, Go builds for the computer you run it on.

```sh
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go install github.com/mileswwatkins/pm3tap/cmd/pm3tap@latest
```

Go puts the result in `$(go env GOPATH)/bin/linux_arm/pm3tap`. You still need an `agencies.json` and a `cards.json` (start from the examples in the repository), the `deploy/` service files and your own `assets/`.
