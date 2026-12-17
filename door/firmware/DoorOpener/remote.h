#pragma once
#include <WiFi.h>
#include <WiFiClientSecure.h>
#include <PubSubClient.h>
#include "HomeSpan.h"
#include "config.h"
#include "door_release.h"
#include "presence.h"

/*
 * The cellular path.
 *
 * The ESP32 opens ONE outbound TLS connection to Adafruit IO's MQTT broker
 * and holds it. Your phone publishes to the same feed over plain HTTPS, from
 * anywhere. Nothing listens for inbound connections, nothing is
 * port-forwarded, and the Xfinity gateway is not touched -- so unlike a
 * forwarded port, there is no door-opening endpoint sitting on your public IP
 * for internet scanners to find.
 *
 * Every open still funnels through DoorRelease::fire(), so the rate limit and
 * the pulse-length ceiling apply here exactly as they do to HomeKit, the LAN
 * button, and presence detection. This adds a way in, not a second set of
 * rules.
 *
 * Three things gate an incoming message, in order:
 *   1. TLS to a pinned root CA  -- nobody can impersonate the broker
 *   2. REMOTE_TOKEN in the body -- a feed leak alone is not enough
 *   3. the grace window         -- a replayed retained value cannot fire
 *
 * The same connection also publishes who is home (AIO_PRESENCE_FEED), for the
 * visitor check-in site. That is outbound only and opens nothing.
 */

// DigiCert Global Root G2. Verified as the actual root of io.adafruit.com's
// chain (leaf *.adafruit.com -> GeoTrust TLS RSA CA G1 -> this), valid to
// 2038. Pinning the root rather than calling setInsecure() means a hostile
// network cannot substitute its own broker and open the door.
static const char AIO_ROOT_CA[] = R"CERT(-----BEGIN CERTIFICATE-----
MIIDjjCCAnagAwIBAgIQAzrx5qcRqaC7KGSxHQn65TANBgkqhkiG9w0BAQsFADBh
MQswCQYDVQQGEwJVUzEVMBMGA1UEChMMRGlnaUNlcnQgSW5jMRkwFwYDVQQLExB3
d3cuZGlnaWNlcnQuY29tMSAwHgYDVQQDExdEaWdpQ2VydCBHbG9iYWwgUm9vdCBH
MjAeFw0xMzA4MDExMjAwMDBaFw0zODAxMTUxMjAwMDBaMGExCzAJBgNVBAYTAlVT
MRUwEwYDVQQKEwxEaWdpQ2VydCBJbmMxGTAXBgNVBAsTEHd3dy5kaWdpY2VydC5j
b20xIDAeBgNVBAMTF0RpZ2lDZXJ0IEdsb2JhbCBSb290IEcyMIIBIjANBgkqhkiG
9w0BAQEFAAOCAQ8AMIIBCgKCAQEAuzfNNNx7a8myaJCtSnX/RrohCgiN9RlUyfuI
2/Ou8jqJkTx65qsGGmvPrC3oXgkkRLpimn7Wo6h+4FR1IAWsULecYxpsMNzaHxmx
1x7e/dfgy5SDN67sH0NO3Xss0r0upS/kqbitOtSZpLYl6ZtrAGCSYP9PIUkY92eQ
q2EGnI/yuum06ZIya7XzV+hdG82MHauVBJVJ8zUtluNJbd134/tJS7SsVQepj5Wz
tCO7TG1F8PapspUwtP1MVYwnSlcUfIKdzXOS0xZKBgyMUNGPHgm+F6HmIcr9g+UQ
vIOlCsRnKPZzFBQ9RnbDhxSJITRNrw9FDKZJobq7nMWxM4MphQIDAQABo0IwQDAP
BgNVHRMBAf8EBTADAQH/MA4GA1UdDwEB/wQEAwIBhjAdBgNVHQ4EFgQUTiJUIBiV
5uNu5g/6+rkS7QYXjzkwDQYJKoZIhvcNAQELBQADggEBAGBnKJRvDkhj6zHd6mcY
1Yl9PMWLSn/pvtsrF9+wX3N3KjITOYFnQoQj8kVnNeyIv/iPsGEMNKSuIEyExtv4
NeF22d+mQrvHRAiGfzZ0JFrabA0UWTW98kndth/Jsw1HKj2ZL7tcu7XUIOGZX1NG
Fdtom/DzMNU+MeKNhJ7jitralj41E6Vf8PlwUHBHQRFXGU7Aj64GxJUTFy8bJZ91
8rGOmaFvE7FBcf6IKshPECBV1/MUReXgRPTqh5Uykw7+U0b6LJ3/iyK5S9kJRaTe
pLiaWN0bfVKfjllDiIGknibVb63dDcY3fe0Dkhvld1927jyNxF1WW6LZZm6zNTfl
MrY=
-----END CERTIFICATE-----
)CERT";

class RemoteButton {
public:
  // presence may be null, which simply disables the who's-home feed.
  RemoteButton(DoorRelease *door, const PresenceTracker *presence)
      : _door(door), _presence(presence), _mqtt(_tls) {}

  void begin() {
    _tls.setCACert(AIO_ROOT_CA);
    _mqtt.setServer("io.adafruit.com", 8883);
    _mqtt.setCallback([this](char *topic, uint8_t *payload, unsigned int len) {
      onMessage(topic, payload, len);
    });

    snprintf(_topic, sizeof(_topic), "%s/feeds/%s", AIO_USERNAME, AIO_FEED);
    snprintf(_presenceTopic, sizeof(_presenceTopic), "%s/feeds/%s",
             AIO_USERNAME, AIO_PRESENCE_FEED);
    snprintf(_clientId, sizeof(_clientId), "mobileid-%08lX",
             (unsigned long)(uint32_t)ESP.getEfuseMac());

    homeSpan.addWebLog(true, "[remote] enabled, feed %s", _topic);
    _nextRetryAt = millis();          // attempt the first connect immediately
  }

  void loop() {
    if (WiFi.status() != WL_CONNECTED) return;

    if (!_mqtt.connected()) {
      // Signed difference, so this stays correct across the millis() rollover.
      if ((int32_t)(millis() - _nextRetryAt) >= 0) reconnect();
      return;
    }
    _mqtt.loop();
    publishPresence();
  }

private:
  DoorRelease           *_door;
  const PresenceTracker *_presence;
  WiFiClientSecure    _tls;
  PubSubClient        _mqtt;

  char     _topic[96]    = {0};
  char     _clientId[32] = {0};
  uint32_t _nextRetryAt  = 0;
  uint32_t _backoffMs    = REMOTE_RETRY_MIN_MS;
  uint32_t _graceUntil   = 0;

  char     _presenceTopic[96] = {0};
  bool     _presenceForce     = true;    // publish at the next chance
  bool     _presenceTried     = false;
  uint32_t _presenceTriedAt   = 0;
  uint32_t _presenceSeen      = 0;       // PresenceTracker::changes last sent

  // Publishes on change, and on the heartbeat so readers can spot a stale
  // value -- but never more often than PRESENCE_MIN_INTERVAL_MS, whatever
  // presence is doing. A failed publish waits out the same interval.
  void publishPresence() {
    if (!_presence) return;

    const uint32_t now = millis();
    const uint32_t since = now - _presenceTriedAt;
    if (_presenceTried && since < PRESENCE_MIN_INTERVAL_MS) return;

    const bool changed = _presenceForce || _presence->changes != _presenceSeen;
    if (_presenceTried && !changed && since < PRESENCE_HEARTBEAT_MS) return;

    _presenceTried   = true;
    _presenceTriedAt = now;
    const uint32_t seen = _presence->changes;

    char json[160];
    if (!_presence->homeJson(json, sizeof(json))) {
      // Names too long for the buffer. Retrying cannot help; log once per
      // heartbeat rather than every interval.
      homeSpan.addWebLog(true, "[remote] presence JSON too long, not published");
      _presenceForce = false;
      _presenceSeen  = seen;
      return;
    }

    if (_mqtt.publish(_presenceTopic, json)) {
      _presenceForce = false;
      _presenceSeen  = seen;
    } else {
      homeSpan.addWebLog(true, "[remote] presence publish failed, will retry");
      _presenceForce = true;
    }
  }

  void reconnect() {
    // Blocks for the TLS handshake, typically 1-3 s. Only reached on a real
    // disconnect, and the backoff keeps it from stalling the main loop
    // repeatedly if the broker is down.
    if (_mqtt.connect(_clientId, AIO_USERNAME, AIO_KEY) && _mqtt.subscribe(_topic)) {
      _graceUntil = millis() + REMOTE_GRACE_MS;
      _backoffMs  = REMOTE_RETRY_MIN_MS;
      _presenceForce = true;               // republish now that we are back
      homeSpan.addWebLog(true, "[remote] connected");
      return;
    }

    homeSpan.addWebLog(true, "[remote] connect failed (state %d), retry in %lus",
                       _mqtt.state(), (unsigned long)(_backoffMs / 1000));
    _mqtt.disconnect();                     // drop any half-open socket
    _nextRetryAt = millis() + _backoffMs;
    _backoffMs = (_backoffMs * 2 > REMOTE_RETRY_MAX_MS) ? REMOTE_RETRY_MAX_MS : _backoffMs * 2;
  }

  void onMessage(char *, uint8_t *payload, unsigned int len) {
    // The broker may hand us the feed's last value the moment we subscribe.
    // Firing on that would mean every reconnect opens the door.
    if ((int32_t)(millis() - _graceUntil) < 0) {
      homeSpan.addWebLog(true, "[remote] ignored message inside connect grace window");
      return;
    }

    // Oversized payloads truncate rather than overflow, and a truncated token
    // will not match any entry -- so this fails closed.
    char body[128];
    const unsigned int n = (len < sizeof(body) - 1) ? len : sizeof(body) - 1;
    memcpy(body, payload, n);
    body[n] = '\0';

    // Accept "TOKEN" or "TOKEN:anything", so a Shortcut may append a nonce
    // for readability in the Adafruit IO feed history without changing this.
    // This is why tokens themselves must not contain a colon.
    char *sep = strchr(body, ':');
    if (sep) *sep = '\0';

    const char *who = nullptr;
    for (size_t i = 0; i < REMOTE_USER_COUNT; i++) {
      if (strcmp(body, REMOTE_USERS[i].token) == 0) {
        who = REMOTE_USERS[i].name;
        break;
      }
    }

    if (!who) {
      // Deliberately does not echo the token -- the web log is readable by
      // anyone on the LAN.
      homeSpan.addWebLog(true, "[remote] REFUSED -- unrecognised token");
      return;
    }

    _door->fire(OpenSource::Remote, who);
  }
};
