#pragma once
#include "HomeSpan.h"
#include "config.h"

/*
 * Was the automatic open well-timed for this person?
 *
 * Every phone joins WiFi at a slightly different point on the walk up, so the
 * only honest way to tune MIN_AWAY_MS and the sweep rate is to watch real
 * behaviour per person. This correlates each automatic open against whatever
 * manual presses happen around it and prints a verdict:
 *
 *   TOO SOON  auto fired, then they pressed anyway -- the door had already
 *             re-locked by the time they reached it
 *   PERFECT   auto fired, no manual press followed -- it worked
 *   TOO SLOW  they pressed manually, then the auto fired afterwards -- their
 *             phone had not reached WiFi yet when they got to the door
 *
 * Read these after a couple of days. A person who is consistently TOO SLOW
 * has a phone that associates late; consistently TOO SOON means the door
 * relocks before they physically arrive.
 *
 * One known false positive: if someone arrives (auto fires) and then buzzes a
 * friend in a minute later, that reads as TOO SOON. The elapsed time is
 * printed in every verdict so you can tell the two apart -- a real TOO SOON
 * is a few seconds, a buzz-in is usually much longer.
 */

enum class OpenSource : uint8_t { HomeKit, Web, Remote, Auto };

inline const char *openSourceName(OpenSource s) {
  switch (s) {
    case OpenSource::HomeKit: return "homekit";
    case OpenSource::Web:     return "web";
    case OpenSource::Remote:  return "remote";
    case OpenSource::Auto:    return "auto";
  }
  return "?";
}

// Canonical person index, keyed off KNOWN_DEVICES so that a name used by the
// web button, the remote button, and presence detection all resolve to the
// same slot. Returns -1 for anyone not in that list -- notably HomeKit opens,
// which carry no identity, and so are never given a verdict.
inline int personIndex(const char *name) {
  if (!name) return -1;
  for (size_t i = 0; i < KNOWN_DEVICE_COUNT; i++) {
    if (strcmp(name, KNOWN_DEVICES[i].name) == 0) return (int)i;
  }
  return -1;
}

class TimingLog {
public:
  void record(OpenSource src, const char *who) {
    const int idx = personIndex(who);
    if (idx < 0) return;                  // unattributable, nothing to judge
    if (src == OpenSource::Auto) recordAuto(idx);
    else                         recordManual(idx);
  }

  // Emits the PERFECT verdict, which can only be known once the window has
  // passed with no manual press.
  void loop() {
    const uint32_t now = millis();
    for (size_t i = 0; i < KNOWN_DEVICE_COUNT; i++) {
      State &s = _s[i];

      if (s.autoPending && now - s.autoAt > VERDICT_WINDOW_MS) {
        homeSpan.addWebLog(true, "[verdict] %s: PERFECT -- auto open, no manual press in %lus",
                           KNOWN_DEVICES[i].name,
                           (unsigned long)(VERDICT_WINDOW_MS / 1000));
        s.autoPending = false;
      }

      // A manual press this old is no longer evidence about a later auto.
      if (s.hasManual && now - s.manualAt > VERDICT_WINDOW_MS) s.hasManual = false;
    }
  }

private:
  struct State {
    uint32_t autoAt      = 0;
    bool     autoPending = false;
    uint32_t manualAt    = 0;
    bool     hasManual   = false;
  };
  State _s[KNOWN_DEVICE_COUNT];

  void recordManual(int idx) {
    State &s = _s[idx];
    const uint32_t now = millis();

    if (s.autoPending && now - s.autoAt <= VERDICT_WINDOW_MS) {
      homeSpan.addWebLog(true, "[verdict] %s: TOO SOON -- manual press %lus after auto open",
                         KNOWN_DEVICES[idx].name,
                         (unsigned long)((now - s.autoAt) / 1000));
      s.autoPending = false;
      return;
    }

    // Remember it: if an auto follows shortly, the auto was late.
    s.manualAt  = now;
    s.hasManual = true;
  }

  void recordAuto(int idx) {
    State &s = _s[idx];
    const uint32_t now = millis();

    if (s.hasManual && now - s.manualAt <= VERDICT_WINDOW_MS) {
      homeSpan.addWebLog(true, "[verdict] %s: TOO SLOW -- auto open %lus after a manual press",
                         KNOWN_DEVICES[idx].name,
                         (unsigned long)((now - s.manualAt) / 1000));
      s.hasManual   = false;
      s.autoPending = false;         // already judged; do not also call it PERFECT
      return;
    }

    s.autoAt      = now;
    s.autoPending = true;
  }
};
