#include "ota_utils.h"
#include <Arduino.h>
#include <WiFi.h>
#include <WiFiClientSecure.h>
#include <HTTPClient.h>
#include <Update.h>
#include <ArduinoJson.h>
#include <mbedtls/sha256.h>
#include "board_pins.h"

// Rolling release holding the current images and their version file. The
// repository's "latest" release is the server's, so it cannot be used.
static const char* RELEASE_BASE   = "https://github.com/2E0LXY/Advanced-APRS-Go-server/releases/download/firmware-latest/";
static const char* MANIFEST       = "tracker-version.json";
static const char* CURRENT_VER    = FW_VERSION;
static const char* OTA_ASSET      = "2E0LXY-TDeck-Plus-firmware.bin";
static uint32_t   lastCheckMs     = 0;
static bool       firstLoopSeen   = false;   // see OTA_Utils::loop() below
static const uint32_t CHECK_INTERVAL = 6UL * 3600UL * 1000UL; // 6 hours

// TLS: certificate validation is skipped (setInsecure). GitHub asset
// downloads redirect across multiple CDN hosts, each with different
// certificate chains. TLS still encrypts the transfer; binary integrity
// relies on fetching only from this repo over HTTPS. The size and SHA-256 check
// against the version file catches a damaged or mismatched download.

static bool compareVersions(const String& current, const String& latest) {
    // Simple semver compare: returns true if latest > current
    int c1=0,c2=0,c3=0, l1=0,l2=0,l3=0;
    sscanf(current.c_str(), "%d.%d.%d", &c1, &c2, &c3);
    sscanf(latest.c_str(),  "%d.%d.%d", &l1, &l2, &l3);
    if (l1 > c1) return true;
    if (l1 == c1 && l2 > c2) return true;
    if (l1 == c1 && l2 == c2 && l3 > c3) return true;
    return false;
}

// Writes the download to the update partition, hashing it on the way. Stops if
// the connection drops or stalls for 15 s. Returns the bytes written.
static size_t writeAndHash(WiFiClient& stream, size_t size, String& shaHex) {
    static uint8_t buf[1024];
    mbedtls_sha256_context ctx;
    mbedtls_sha256_init(&ctx);
    mbedtls_sha256_starts_ret(&ctx, 0);

    size_t written = 0;
    uint32_t lastData = millis();
    while (written < size) {
        size_t available = stream.available();
        if (available == 0) {
            if (!stream.connected() || millis() - lastData > 15000) break;
            delay(1);
            continue;
        }
        size_t want = min(min(available, sizeof(buf)), size - written);
        size_t n = stream.readBytes(buf, want);
        if (n == 0 || Update.write(buf, n) != n) break;
        mbedtls_sha256_update_ret(&ctx, buf, n);
        written += n;
        lastData = millis();
    }

    uint8_t digest[32];
    mbedtls_sha256_finish_ret(&ctx, digest);
    mbedtls_sha256_free(&ctx);
    char hex[65];
    for (int i = 0; i < 32; i++) sprintf(hex + i * 2, "%02x", digest[i]);
    shaHex = hex;
    return written;
}

void OTA_Utils::checkAndUpdate(bool force) {
    if (!WiFi.isConnected()) return;

    WiFiClientSecure https;
    https.setInsecure();
    https.setTimeout(15000);

    HTTPClient http;
    if (!http.begin(https, String(RELEASE_BASE) + MANIFEST)) return;
    http.setFollowRedirects(HTTPC_STRICT_FOLLOW_REDIRECTS);
    http.addHeader("User-Agent", "2E0LXY-Tracker");
    int code = http.GET();
    if (code != 200) { http.end(); return; }

    String body = http.getString();
    http.end();

    JsonDocument doc;
    if (deserializeJson(doc, body) != DeserializationError::Ok) return;

    String latest = doc["version"] | "";
    if (latest.isEmpty()) return;

    Serial.printf("OTA: running=%s latest=%s\n", CURRENT_VER, latest.c_str());
    if (!force && !compareVersions(CURRENT_VER, latest)) return;

    // Exact name only: the release also carries the merged full-flash image,
    // which must never be written by OTA.
    size_t expectedSize = doc["files"][OTA_ASSET]["size"] | 0;
    String expectedSha  = doc["files"][OTA_ASSET]["sha256"] | "";
    if (expectedSize == 0 || expectedSha.length() != 64) {
        Serial.printf("OTA: %s does not describe %s\n", MANIFEST, OTA_ASSET);
        return;
    }

    String binUrl = String(RELEASE_BASE) + OTA_ASSET;
    Serial.println("OTA: downloading " + binUrl);

    WiFiClientSecure client;
    client.setInsecure();
    HTTPClient dlHttp;
    if (!dlHttp.begin(client, binUrl)) return;
    dlHttp.setFollowRedirects(HTTPC_STRICT_FOLLOW_REDIRECTS);
    int dlCode = dlHttp.GET();
    if (dlCode != 200) { dlHttp.end(); return; }

    int totalSize = dlHttp.getSize();
    if (totalSize < 0 || (size_t)totalSize != expectedSize) {
        Serial.printf("OTA: size %d, expected %u\n", totalSize, (unsigned)expectedSize);
        dlHttp.end();
        return;
    }

    if (!Update.begin(expectedSize)) {
        Serial.println("OTA: not enough space");
        dlHttp.end();
        return;
    }

    String sha;
    size_t written = writeAndHash(*dlHttp.getStreamPtr(), expectedSize, sha);
    dlHttp.end();

    if (written != expectedSize) {
        Serial.printf("OTA: short write %u of %u bytes: %s\n",
                      (unsigned)written, (unsigned)expectedSize, Update.errorString());
        Update.abort();
        return;
    }
    if (!sha.equalsIgnoreCase(expectedSha)) {
        Serial.println("OTA: SHA-256 mismatch, image discarded");
        Update.abort();
        return;
    }

    if (Update.end() && Update.isFinished()) {
        Serial.println("OTA: complete — rebooting");
        delay(500);
        ESP.restart();
    } else {
        Serial.printf("OTA: failed: %s\n", Update.errorString());
    }
}

void OTA_Utils::loop() {
    if (!WiFi.isConnected()) return;
    uint32_t now = millis();
    // lastCheckMs previously started at 0 (a plain static default), which
    // made "now - lastCheckMs >= CHECK_INTERVAL" trivially true on the
    // very first loop() call after every boot — the check fired almost
    // immediately rather than after a genuine 6h wait. Harmless on its
    // own (compareVersions() should skip a same-version reflash), but it
    // meant every boot made an HTTPS round-trip to GitHub within seconds,
    // and if the tagged release ever legitimately lags local main (as it
    // did for a stretch this session — v1.6.0 tagged before the home-
    // screen redesign, later commits never tagged), every single boot
    // would silently reflash back to that stale release. Baselining to
    // the first real loop() call means the first genuine check only
    // happens after a real 6h uptime, matching the documented interval.
    if (!firstLoopSeen) {
        firstLoopSeen = true;
        lastCheckMs = now;
        return;
    }
    if (now - lastCheckMs < CHECK_INTERVAL) return;
    lastCheckMs = now;
    checkAndUpdate(false);
}
