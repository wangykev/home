#pragma once
#include "HomeSpan.h"
#include "config.h"

/*
 * The "Auto Unlock" switch.
 *
 * This exists because Apple will not let an automation unlock a
 * LockMechanism without a human tap -- and rightly so. Rather than fight
 * that, the only thing automation is allowed to touch is this switch, which
 * by itself opens nothing. It arms a window; the presence tracker still has
 * to independently confirm an arrival before the relay moves.
 *
 * A Switch carries no confirmation requirement, so an iPhone Shortcuts
 * "when I arrive" automation can flip it hands-free.
 */

struct ArmingSwitch : Service::Switch {
  // Not NVS-backed: a reboot must come up disarmed.
  Characteristic::On on{false};

  uint32_t armedAt = 0;

  ArmingSwitch() : Service::Switch() {}

  // Not const: HomeSpan's getVal() is a non-const member.
  bool isArmed() { return on.getVal<bool>(); }

  void disarm(const char *reason) {
    if (!on.getVal<bool>()) return;
    on.setVal(false);
    homeSpan.addWebLog(true, "[arm] disarmed (%s)", reason);
  }

  boolean update() override {
    if (on.getNewVal<bool>()) {
      armedAt = millis();
      homeSpan.addWebLog(true, "[arm] ARMED for %lus",
                    (unsigned long)(ARM_WINDOW_MS / 1000));
    } else {
      homeSpan.addWebLog(true, "[arm] disarmed (home app)");
    }
    return true;
  }

  void loop() override {
    // Expire on its own. If the geofence fires and then you turn around and
    // drive away, the window closes without anyone having to remember.
    if (on.getVal<bool>() && millis() - armedAt >= ARM_WINDOW_MS) {
      disarm("window expired");
    }
  }
};
