/*
 * Mobile ID -- ESP32 door release for a Pacific Electronics 3404 apartment
 * intercom, exposed to iPhones as a native Apple HomeKit accessory.
 *
 * Hardware
 *   ESP32 dev board (2.4 GHz only).
 *   Teyleten 1-channel optocoupler relay, ASIN B07XGZSYJV.
 *     HIGH-level trigger, EL817 optocoupler, SRD-03VDC-SL-C (3 V coil).
 *   Relay COM + NO across the "Door" button contacts of the 3404.
 *
 * Three HomeKit services on one accessory:
 *   Front Door      LockMechanism   manual buzz-in, Face ID confirmed
 *   Auto Unlock     Switch          the arming window, what automation flips
 *   Someone Home    OccupancySensor visibility into presence detection
 *
 * The split exists because Apple will not let an automation unlock a lock
 * without a human tap. So automation only ever touches the Switch, which by
 * itself opens nothing -- the relay still needs the presence tracker to
 * independently confirm an arrival.
 *
 * See config.h for every tunable, and README.md for wiring and setup.
 */

#include "HomeSpan.h"
#include "config.h"
#include "door_release.h"
#include "arming.h"
#include "presence.h"
#include "web_button.h"
#include "remote.h"

// Set in setup() once the door accessory exists, polled from loop(). Kept as
// pointers rather than values so their lifetime does not depend on setup()'s
// stack, and left null when the matching config flag is false.
WebButton    *webButton = nullptr;
RemoteButton *remote    = nullptr;
TimingLog    *timingLog = nullptr;

void setup() {
  // FIRST. Before WiFi, before HomeSpan, before anything that can block.
  // GPIO4 comes up out of reset as a floating input; this nails it low so a
  // reset can never buzz the lobby.
  pinMode(RELAY_PIN, OUTPUT);
  digitalWrite(RELAY_PIN, LOW);

  Serial.begin(115200);

  homeSpan.setPairingCode(PAIRING_CODE);
  if (STATUS_LED_PIN >= 0) homeSpan.setStatusPin(STATUS_LED_PIN);
  homeSpan.setLogLevel(1);

  // Must precede begin(). Logs a loud warning if the partition table cannot
  // support OTA, which is a useful tripwire if the scheme ever reverts.
  if (OTA_ENABLED) homeSpan.enableOTA(OTA_PASSWORD);

  // Every addWebLog() line below goes to both the serial monitor and this
  // page, so nothing is lost either way. Enabling it also starts NTP.
  if (WEBLOG_ENABLED) {
    homeSpan.enableWebLog(WEBLOG_ENTRIES, NTP_SERVER, TIMEZONE, "status");
  } else if (ALLOW_FROM_HOUR != 0 || ALLOW_TO_HOUR != 24) {
    configTzTime(TIMEZONE, NTP_SERVER);      // hour gate still needs a clock
  }

  homeSpan.begin(Category::Locks, DEVICE_NAME);

  new SpanAccessory();
    new Service::AccessoryInformation();
      new Characteristic::Identify();
      new Characteristic::Name(DEVICE_NAME);
      new Characteristic::Manufacturer("Mobile ID");
      new Characteristic::Model("Pacific 3404 bridge");

    auto *door = new DoorRelease();
      new Characteristic::Name("Front Door");

    // Judges whether each automatic open was well-timed for that person.
    timingLog = new TimingLog();
    door->timing = timingLog;

    auto *arm = new ArmingSwitch();
      new Characteristic::Name("Auto Unlock");

    auto *presence = new PresenceTracker(door, arm);
      new Characteristic::Name("Someone Home");

  // Independent of the HomeKit tree above -- does not need a home hub, an
  // invite, or Apple's Home app at all. See config.h for per-person logins.
  if (WEB_BUTTON_ENABLED) {
    webButton = new WebButton(door);
    webButton->begin();
  }

  // Outbound-only connection to Adafruit IO -- works from cellular with no
  // port forwarding. See the warning above REMOTE_ENABLED in config.h.
  if (REMOTE_ENABLED) {
    remote = new RemoteButton(door, presence);
    remote->begin();
  }

  homeSpan.addWebLog(true, "[boot] auto unlock %s, arm required %s, %u residents, web button %s",
                AUTO_UNLOCK_ENABLED ? "enabled" : "DISABLED",
                REQUIRE_ARM ? "yes" : "NO",
                (unsigned)KNOWN_DEVICE_COUNT,
                WEB_BUTTON_ENABLED ? "enabled" : "disabled");
}

void loop() {
  homeSpan.poll();
  if (webButton) webButton->loop();
  if (remote) remote->loop();
  if (timingLog) timingLog->loop();
}
