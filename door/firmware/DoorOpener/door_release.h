#pragma once
#include "HomeSpan.h"
#include "esp_timer.h"
#include "config.h"
#include "timing_log.h"

/*
 * The relay, and the HomeKit lock that fronts it.
 *
 * Safety invariant, preserved by everything in this file: the relay module
 * triggers on a HIGH input, so a floating, low, or unpowered pin leaves the
 * contacts open. GPIO4 floats through boot, reset, and brownout -- so the
 * door stays shut through all three.
 */

// HomeKit LockCurrentState / LockTargetState values (HAP-R2).
constexpr uint8_t UNSECURED = 0;
constexpr uint8_t SECURED   = 1;

// The relay is dropped by a timer callback on its own task rather than from
// loop(), so that a stalled main loop cannot leave the lobby door buzzing.
static esp_timer_handle_t g_pulseTimer = nullptr;
static volatile bool      g_relayEnergized = false;

static void dropRelay(void *) {
  digitalWrite(RELAY_PIN, LOW);
  g_relayEnergized = false;
}

struct DoorRelease : Service::LockMechanism {
  // Deliberately NOT NVS-backed: a reboot must always come up Secured, never
  // replay a stored "Unsecured".
  Characteristic::LockCurrentState current{SECURED};
  Characteristic::LockTargetState  target{SECURED};

  uint32_t lastFiredAt = 0;
  bool     everFired   = false;

  // Set in setup(); null is fine and simply disables the timing verdicts.
  TimingLog *timing = nullptr;

  DoorRelease() : Service::LockMechanism() {
    pinMode(RELAY_PIN, OUTPUT);
    digitalWrite(RELAY_PIN, LOW);

    const esp_timer_create_args_t args = {
      .callback = &dropRelay,
      .arg = nullptr,
      .dispatch_method = ESP_TIMER_TASK,
      .name = "relay_drop",
      .skip_unhandled_events = false,
    };
    ESP_ERROR_CHECK(esp_timer_create(&args, &g_pulseTimer));
  }

  // The single path to the relay. The Home app, the LAN button, the remote
  // button and the presence tracker all come through here, so the rate limit,
  // the logging and the timing verdicts cannot be bypassed by adding another
  // caller later.
  //
  // `who` is the resident's name where it is known, or nullptr for HomeKit,
  // which carries no identity -- those opens are logged but never given a
  // timing verdict.
  bool fire(OpenSource src, const char *who = nullptr) {
    char reason[48];
    if (who) snprintf(reason, sizeof(reason), "%s/%s", openSourceName(src), who);
    else     snprintf(reason, sizeof(reason), "%s", openSourceName(src));

    const uint32_t now = millis();
    if (g_relayEnergized || (everFired && now - lastFiredAt < MIN_INTERVAL_MS)) {
      homeSpan.addWebLog(true, "[door] REFUSED (%s) -- rate limited", reason);
      return false;
    }

    lastFiredAt = now;
    everFired = true;

    esp_timer_stop(g_pulseTimer);          // no-op if not running
    g_relayEnergized = true;
    digitalWrite(RELAY_PIN, HIGH);
    ESP_ERROR_CHECK(esp_timer_start_once(g_pulseTimer, (uint64_t)PULSE_MS * 1000));

    current.setVal(UNSECURED);
    homeSpan.addWebLog(true, "[door] OPEN (%s)  holding %lums  uptime %lus",
                  reason, (unsigned long)PULSE_MS, (unsigned long)(now / 1000));

    // Recorded only for opens that actually happened, so a rate-limited press
    // does not skew the verdicts.
    if (timing) timing->record(src, who);
    return true;
  }

  boolean update() override {
    if (target.getNewVal() == SECURED) {
      // Someone tapped "Lock". The relay is momentary so there is nothing to
      // undo -- just acknowledge and let the UI settle.
      current.setVal(SECURED);
      return true;
    }

    if (!fire(OpenSource::HomeKit)) {
      target.setVal(SECURED);
      return false;
    }
    return true;
  }

  void loop() override {
    // The timer callback already opened the contacts; this only catches the
    // HomeKit characteristics up so the Home app shows it re-locked.
    if (!g_relayEnergized && current.getVal() == UNSECURED) {
      current.setVal(SECURED);
      target.setVal(SECURED);
      homeSpan.addWebLog(true, "[door] released, relay open");
    }
  }
};
