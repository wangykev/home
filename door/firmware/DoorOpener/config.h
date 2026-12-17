#pragma once
#include <Arduino.h>

/*
 * Every tunable in the project lives here. Nothing below this file needs
 * editing to change behaviour.
 */

// ------------------------------------------------------------- hardware ---

constexpr uint8_t RELAY_PIN      = 4;
constexpr int     STATUS_LED_PIN = 2;    // HomeSpan pairing/WiFi status; -1 disables

// ---------------------------------------------------------------- pulse ---

// How long the 3404's Door button is held. The lobby strike buzzes for this
// whole time and is almost certainly intermittent-duty rated -- do not push
// this into the tens of seconds without confirming the strike's rating.
constexpr uint32_t PULSE_MS         = 4000;
constexpr uint32_t PULSE_CEILING_MS = 8000;
static_assert(PULSE_MS <= PULSE_CEILING_MS, "refusing to hold the strike this long");

// Ignore re-triggers inside this window: double-taps, reboot loops, two
// people pressing at once.
constexpr uint32_t MIN_INTERVAL_MS = 3000;

// -------------------------------------------------------------- HomeKit ---

constexpr char DEVICE_NAME[]  = "Front Door";
// (defined in secrets.h)

// Over-the-air updates. Flash this build once over USB and the board then shows
// up under Tools -> Port -> Network ports, so it can be reflashed on permanent
// power without a cable. OTA writes to the spare app partition and only swaps
// on a good image, so a failed upload leaves the running firmware intact.
//
// CHANGE THIS PASSWORD before flashing. Anyone on the WiFi who has it can
// replace the firmware on a device wired to the door release. Only a hash is
// stored on the ESP32; the 'O' serial command changes it later.
//
// Set OTA_ENABLED to false and reflash over USB once the thresholds settle, if
// you would rather not leave the update service running permanently.
constexpr bool OTA_ENABLED  = true;
// (defined in secrets.h)

// Web log. Serves the same [door] / [gate] / [presence] lines you see on the
// serial monitor at http://<device-ip>/status, so the box stays readable once
// it is on permanent power with no USB cable attached. Entries live in a RAM
// ring buffer and do not survive a reboot.
constexpr bool     WEBLOG_ENABLED = true;
constexpr uint16_t WEBLOG_ENTRIES = 150;

// Enabling the web log also starts NTP, which timestamps each entry and is
// what makes the ALLOW_FROM_HOUR / ALLOW_TO_HOUR gate below usable.
constexpr char NTP_SERVER[] = "pool.ntp.org";

// -------------------------------------------------------------residents ---

// One entry per resident phone. The IP must be a *reserved* address --
// Xfinity admin tool at http://10.0.0.1 -> Connected Devices -> Devices ->
// Edit -> Reserved IP. Without a reservation DHCP will eventually hand the
// phone a different address and this silently stops working.
//
// These are placeholders on the right subnet -- replace with the addresses
// you actually reserve.
//
// Also set each iPhone's Private Wi-Fi Address to Off or Fixed for this
// network (Settings -> Wi-Fi -> (i)). "Rotating" changes the MAC, which
// changes the DHCP identity, which breaks the reservation.
struct KnownDevice {
  const char *name;
  uint8_t     ip[4];
};

// (defined in secrets.h)

// ------------------------------------------------------------- presence ---

// Sweep slowly when nobody could plausibly be arriving, fast when someone
// might be, so the network only sees ARP chatter during the minutes that
// matter. "Fast" is chosen whenever the arming switch is on, or -- with
// REQUIRE_ARM false -- whenever at least one known phone is currently away.
// Everyone home means nobody can arrive, so the slow rate is enough.
//
// SWEEP_ARMED_MS is the detection latency for an arrival, so it is also the
// floor on how quickly the door can open after a phone joins WiFi. Do not
// raise it without expecting TOO SLOW verdicts.
constexpr uint32_t SWEEP_IDLE_MS  = 30000;
constexpr uint32_t SWEEP_ARMED_MS = 2000;

// How long after an automatic open we wait to see whether the person also
// pressed a button, before calling the timing PERFECT. Also the window in
// which a manual press *preceding* an auto open marks it TOO SLOW.
constexpr uint32_t VERDICT_WINDOW_MS = 120000;

// ---------------------------------------------------------------- gates ---

// Master switch for the whole automatic path. false = Phase 1 behaviour,
// manual button only. Flip this to false any time you want the automation
// out of the picture without reflashing anything else.
constexpr bool AUTO_UNLOCK_ENABLED = true;

// Require the HomeKit "Auto Unlock" switch to be on before an arrival may
// open the door.
//
// FALSE means a known phone rejoining WiFi after MIN_AWAY_MS opens the door
// on its own, with no second signal. That is the behaviour being tested here,
// and it leans entirely on MIN_AWAY_MS to tell a real arrival apart from a
// phone that merely dropped and rejoined WiFi while sitting at home. Watch
// the overnight log before trusting it -- if presence flaps while everyone is
// asleep, this will buzz the lobby at 3am. ALLOW_FROM_HOUR below is the
// remedy if that happens.
//
// The HomeKit "Auto Unlock" switch still exists when this is false; it simply
// stops being consulted, so flipping back is a one-line change.
constexpr bool REQUIRE_ARM = false;

// A phone must have been gone at least this long for its return to count as
// an arrival. This is what stops a phone dropping and rejoining WiFi on the
// nightstand at 3am from buzzing the lobby.
constexpr uint32_t MIN_AWAY_MS = 10UL * 60 * 1000;

// How long an arm lasts before expiring on its own.
constexpr uint32_t ARM_WINDOW_MS = 15UL * 60 * 1000;

// After an automatic open, refuse to fire again for this long.
constexpr uint32_t AUTO_COOLDOWN_MS = 60UL * 1000;

// Hours during which automatic opening is permitted, local time, [from, to).
// 0 and 24 disables the check entirely and skips NTP. If you narrow this,
// the gate fails CLOSED when the clock has not synced yet.
constexpr uint8_t ALLOW_FROM_HOUR = 0;
constexpr uint8_t ALLOW_TO_HOUR   = 24;

// POSIX TZ string. Sets web log timestamps and the hour window above.
// CHECK THIS -- the default is US Pacific and wrong timestamps are worse than
// no timestamps when you are trying to work out what fired at 3am.
constexpr char TIMEZONE[] = "EST5EDT,M3.2.0,M11.1.0";

// ---------------------------------------------------------- web button ---

// A plain web page with one button, entirely independent of HomeKit -- no
// pairing, no invite, no home hub. Exists for anyone who cannot get a
// HomeKit invite (Apple gates that behind owning a home hub). Reuses
// DoorRelease::fire(), the exact same function HomeKit and presence
// detection call, so the same rate limit and pulse-length ceiling apply
// here too -- there is no second, separately-behaving path to the relay.
//
// LAN-only. NEVER port-forward this port. It is plain HTTP with Basic
// Auth -- fine sniffed-resistant only in the sense that your home WiFi is
// encrypted; a base64 header is not a secret against anyone already on the
// LAN, the same trust level as the OTA password and pairing code already
// living on this network. Do not expose it further than that.
constexpr bool     WEB_BUTTON_ENABLED = true;
constexpr uint16_t WEB_BUTTON_PORT    = 8080;

struct WebUser {
  const char *name;
  const char *user;
  const char *pass;
};

// One login per person, independent of KNOWN_DEVICES and of HomeKit pairing
// entirely. Change any one person's password here and reflash (over OTA is
// fine) to revoke or rotate just theirs, without touching anyone else's.
// (defined in secrets.h)

// ------------------------------------------------------- remote button ---

// Opens the door from cellular, with no port forwarding and no inbound
// connection to your network at all. The ESP32 makes ONE outbound TLS
// connection to Adafruit IO and holds it open; your phone publishes to that
// feed over HTTPS. Nothing on the Xfinity gateway changes.
//
// READ THIS BEFORE ENABLING. This makes the door openable from anywhere on
// earth by anyone holding AIO_KEY. On the LAN-only web button, an attacker
// first has to be on your WiFi; here they do not. Treat AIO_KEY like the
// key to the building, because that is what it is. If a phone carrying it
// is lost, regenerate the key in the Adafruit IO dashboard and reflash --
// that instantly invalidates every copy.
//
// Set false to remove the cellular path entirely; the LAN web button and
// HomeKit both keep working.
constexpr bool REMOTE_ENABLED = true;

// From io.adafruit.com -> your profile -> "My Key". The feed is created
// automatically the first time something publishes to it.
// (defined in secrets.h)
constexpr char AIO_FEED[]     = "door";

// Who's home, for the visitor check-in site (door/visitor/). Over the same
// connection, the ESP32 publishes {"home":["Name",...]} -- the residents whose
// phones are on WiFi -- whenever that changes, and at least every heartbeat so
// a reader can tell a fresh answer from a stale one. The site notifies only
// the people at home, and everyone if this is stale or says nobody is.
//
// The minimum interval matters: Adafruit IO's free tier allows 30 messages a
// minute and throttles the whole connection past that, which would take the
// remote button down with it. A phone flapping on and off WiFi must not be
// able to cause that.
constexpr char     AIO_PRESENCE_FEED[]       = "door-presence";
constexpr uint32_t PRESENCE_HEARTBEAT_MS     = 10UL * 60 * 1000;
constexpr uint32_t PRESENCE_MIN_INTERVAL_MS  = 10UL * 1000;

// Second secret, checked in the message body -- one per person. You invent
// these; they are not issued by Adafruit and mean nothing outside this
// project. Everyone shares the single AIO_KEY above (that authorises
// publishing to your Adafruit account); the token is what tells the ESP32
// *who* is asking and whether they may open the door.
//
// Delete someone's line and reflash over OTA to revoke exactly that person,
// leaving everyone else's shortcut working. Opens are logged per person, so
// the web log shows [door] OPEN (remote/Alex) rather than just "remote".
//
// Tokens must not contain a colon -- see the payload note in remote.h.
struct RemoteUser {
  const char *name;
  const char *token;
};

// (defined in secrets.h)

// Adafruit IO may re-deliver the feed's last value when we subscribe. Without
// this, every reconnect -- after any WiFi blip, at 3am -- would replay the
// last "open" and buzz the door with nobody there. Messages arriving within
// this window of connecting are ignored.
constexpr uint32_t REMOTE_GRACE_MS = 5000;

// Reconnect backoff, so a broker outage does not spin the CPU or hammer them.
constexpr uint32_t REMOTE_RETRY_MIN_MS = 5000;
constexpr uint32_t REMOTE_RETRY_MAX_MS = 60000;

// ------------------------------------------------------------- secrets ---

// Credentials, per-person logins and phone IPs live in secrets.h, which git
// ignores. Copy secrets.example.h to secrets.h and fill it in before building.
#include "secrets.h"

constexpr size_t KNOWN_DEVICE_COUNT =
    sizeof(KNOWN_DEVICES) / sizeof(KNOWN_DEVICES[0]);
constexpr size_t WEB_USER_COUNT = sizeof(WEB_USERS) / sizeof(WEB_USERS[0]);
constexpr size_t REMOTE_USER_COUNT = sizeof(REMOTE_USERS) / sizeof(REMOTE_USERS[0]);
