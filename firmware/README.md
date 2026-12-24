# LoRa APRS firmware

Two ESP32 firmware projects that work with [aprsnet.uk](https://aprsnet.uk). Both were imported here, with their history, from separate repositories.

| Folder | Firmware | Hardware | Build environments | Licence |
|--------|----------|----------|--------------------|---------|
| [`tracker/`](tracker/README.md) | 2E0LXY LoRa APRS Tracker | LilyGO T-Deck Plus (ESP32-S3, SX1262) | `t-deck-plus` | GNU GPL v3 ([LICENCE](../LICENCE)); vendored `lib/WebSockets` keeps its own [LGPL licence](tracker/lib/WebSockets/LICENSE) |
| [`igate/`](igate/README.md) | 2E0LXY LoRa APRS iGate and Digipeater | Heltec WiFi LoRa 32 V3.2 and V4, LilyGO TTGO LoRa32 V2.1 | `heltec_wifi_lora_32_V3_2`, `heltec_wifi_lora_32_V4`, `ttgo-lora32-v21` | [GNU GPL v3](igate/LICENSE); based on LoRa APRS iGate by Ricardo Guzman CA2RXU |

The radio is LoRa. It is not the 1200 baud FM APRS used on 144 MHz, and the two cannot hear each other. UK default: 439.9125 MHz, SF12, 125 kHz, CR 4/5.

## Build

Needs [PlatformIO](https://platformio.org/).

```bash
cd firmware/tracker
pio run -e t-deck-plus                      # add -t upload to flash over USB

cd firmware/igate
pio run -e heltec_wifi_lora_32_V3_2         # or heltec_wifi_lora_32_V4, ttgo-lora32-v21
pio run -e heltec_wifi_lora_32_V3_2 -t buildfs
```

The iGate build compresses `data_embed/` first (`tools/compress.py`). The `.gz` files are build output and are not committed. The iGate source also carries many upstream board variants under `igate/variants/`; only the three above are released.

## Releases

| Release tag | Contents | Changes after publishing |
|-------------|----------|--------------------------|
| `tracker-vX.Y.Z` | `2E0LXY-TDeck-Plus-firmware.bin`, `-full-flash.bin` | No |
| `igate-vX.Y.Z` | `-firmware.bin` and `-full-flash.bin` for each of the three boards | No |
| `firmware-latest` | All of the above images, current versions, plus `tracker-version.json` and `igate-version.json` | Replaced by each release, one firmware at a time |

To release, push a tag from `main`:

```bash
git tag tracker-v1.7.1 && git push origin tracker-v1.7.1
git tag igate-v1.4.0  && git push origin igate-v1.4.0
```

The workflow stamps the version (`FW_VERSION` for the tracker, `versionDate` for the iGate), builds, and publishes both releases. No firmware release is marked "latest": that is the server's own release.

Version file:

```json
{"version":"1.7.1","files":{"2E0LXY-TDeck-Plus-firmware.bin":{"size":1,"sha256":"..."}}}
```

Workflows, all in [`.github/workflows`](../.github/workflows):

| File | Does |
|------|------|
| `firmware-tracker.yml`, `firmware-igate.yml` | Build on push and pull request; publish on a release tag |
| `firmware-minisign.yml` | Signs firmware release assets if the `MINISIGN_KEY` and `MINISIGN_PASSWORD` secrets are set |

## Updating devices

| Route | Detail |
|-------|--------|
| Tracker over the air | Every 6 hours, or from the Setup view: reads `tracker-version.json`, and if newer downloads the app image and checks its size and SHA-256 |
| iGate web page `/firmware-update` | Reads the version and image through `aprsnet.uk/api/firmware-proxy` (browsers cannot fetch GitHub assets directly) |
| iGate from the member dashboard | The `update` command downloads the board's image from `firmware-latest` |
| iGate manual upload | `/update` (ElegantOTA) with a `-firmware.bin` |
| USB, browser | Firmware Flasher on [aprsnet.uk](https://aprsnet.uk) writes a `-full-flash.bin` at `0x0` |
| USB, command line | `esptool.py write_flash 0x0 <board>-full-flash.bin` |

Device download address: `https://github.com/2E0LXY/Advanced-APRS-Go-server/releases/download/firmware-latest/<asset>`.

Never write a `-firmware.bin` at `0x0`, and never cross-flash boards.

**Devices running firmware built before the move** still look in the former repositories. They need one release built from this folder published there, or a USB flash, before those repositories are removed.

## Feature inventory

### Tracker

| Area | Features |
|------|----------|
| Radio | SX1262 LoRa APRS transmit and receive; regional presets with transmit off until confirmed; Bluetooth LE KISS TNC for phone apps |
| Beaconing | SmartBeaconing with corner pegging; operating profiles (car, walking, bicycle, stationary); LoRa and APRS-IS routes; manual beacon |
| Messaging | Two-way APRS messages with acknowledgement; message sound; choice of LoRa, APRS-IS or server route |
| Screens | Home icon grid, status, station list, messages, offline map from SD card tiles, satellite sky plot, setup; touch, keyboard and trackball; boot splash |
| Position | L76K or u-blox M10Q GPS, auto-detected |
| Network | Wi-Fi, APRS-IS, aprsnet.uk MQTT telemetry and remote commands, web setup portal with Wi-Fi scan |
| Extras | Optional BME280 weather beacons; official APRS symbol icons with overlays (`tools/gen_aprs_icons.py`, host test in `test/host`) |
| Updates | Over the air with size and SHA-256 check |

### iGate and digipeater

| Area | Features |
|------|----------|
| Radio | LoRa receive iGate and WIDE1/WIDE2 digipeater; UK, IARU Region 1 and custom profiles with band validation; transmit off on new installs |
| Network | APRS-IS gating; multiple Wi-Fi networks and scanner; MQTT; syslog; KISS/TNC over serial and network; APRS query replies |
| Position and power | Fixed or GPS position (Heltec); battery and external voltage; weather sensors and APRS telemetry; sleep and power saving; OLED timeout |
| Web interface | Configuration, backup and restore, received packets, RF map, diagnostics, GPS dashboard, firmware update, authentication |
| aprsnet.uk | Telemetry every 60 seconds, 24-hour heard history, remote restart, beacon, status and update |
| Updates | Board-specific over the air, web upload, browser and USB install |
| Documents | [Manual](igate/docs/MANUAL.md) ([PDF](igate/docs/2E0LXY-LoRa-APRS-iGate-Manual.pdf)), [regional profiles](igate/docs/REGIONAL-PROFILES.md), [feature audit](igate/docs/FEATURE-AUDIT.md); `tools/build_manual_pdf.py` rebuilds the PDF |

`igate/docs/index.html` and its manifests are the former stand-alone web installer. They are not published from this repository; the aprsnet.uk Firmware Flasher covers the same three boards.
