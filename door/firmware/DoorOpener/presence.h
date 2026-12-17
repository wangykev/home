#pragma once
#include <WiFi.h>
#include <time.h>
#include <lwip/netif.h>
#include <lwip/etharp.h>
#include <lwip/tcpip.h>
#include "HomeSpan.h"
#include "config.h"
#include "door_release.h"
#include "arming.h"

/*
 * Presence detection, and the gate chain that decides whether an arrival is
 * allowed to open the door.
 *
 * Detection is by ARP, not ping. A sleeping iPhone ignores ICMP but its WiFi
 * chip answers ARP in hardware without waking the CPU, which is why ARP is
 * what everyone who does this successfully uses.
 *
 * We never clear the ARP cache. lwIP ages entries out on its own after a few
 * minutes, and letting it do that gives us hysteresis for free: a stale entry
 * can only delay noticing that someone left, never invent an arrival. That is
 * the safe direction to be wrong in.
 *
 * The read is one sweep behind the request -- we check the answer to last
 * sweep's request, then send a fresh one. etharp_find_addr() only reports
 * entries that reached STABLE, so an unanswered request never reads as
 * present.
 */

#if LWIP_TCPIP_CORE_LOCKING
  #define ARP_LOCK()   LOCK_TCPIP_CORE()
  #define ARP_UNLOCK() UNLOCK_TCPIP_CORE()
#else
  #define ARP_LOCK()
  #define ARP_UNLOCK()
#endif

struct PresenceTracker : Service::OccupancySensor {
  Characteristic::OccupancyDetected occupied{0};

  DoorRelease  *door = nullptr;
  ArmingSwitch *arm  = nullptr;

  struct DeviceState {
    bool     present   = false;
    uint32_t awaySince = 0;
  };
  DeviceState states[KNOWN_DEVICE_COUNT];

  uint32_t lastSweep    = 0;
  uint32_t lastAutoFire = 0;
  bool     firedAuto    = false;

  PresenceTracker(DoorRelease *d, ArmingSwitch *a)
      : Service::OccupancySensor(), door(d), arm(a) {
    const uint32_t now = millis();
    for (size_t i = 0; i < KNOWN_DEVICE_COUNT; i++) states[i].awaySince = now;
  }

  void loop() override {
    if (WiFi.status() != WL_CONNECTED) return;

    const uint32_t interval = needFastSweep() ? SWEEP_ARMED_MS : SWEEP_IDLE_MS;
    const uint32_t now = millis();
    if (now - lastSweep < interval) return;
    lastSweep = now;

    sweep();
  }

  // Bumped on every arrival and departure, so the remote module can tell the
  // set of people at home changed without presence having to know about it.
  uint32_t changes = 0;

  // Writes {"home":["Kevin","Jace"]} -- residents whose phones are on WiFi.
  // Returns false, leaving buf unusable, if it does not fit.
  bool homeJson(char *buf, size_t n) const {
    int len = snprintf(buf, n, "{\"home\":[");
    bool first = true;
    for (size_t i = 0; i < KNOWN_DEVICE_COUNT; i++) {
      if (len < 0 || len >= (int)n) return false;
      if (!states[i].present) continue;
      len += snprintf(buf + len, n - len, "%s\"%s\"", first ? "" : ",",
                      KNOWN_DEVICES[i].name);
      first = false;
    }
    if (len < 0 || len >= (int)n) return false;
    len += snprintf(buf + len, n - len, "]}");
    return len >= 0 && len < (int)n;
  }

private:
  // Sweep rate is the detection latency for an arrival, so it decides how
  // fast the door can open after a phone joins WiFi.
  //
  // With REQUIRE_ARM, the arming switch says when to watch closely. Without
  // it there is no such signal, so watch closely whenever anyone is away --
  // they are the only people who can arrive. Everyone home means nobody can,
  // and the slow rate is enough.
  bool needFastSweep() {
    if (!AUTO_UNLOCK_ENABLED) return false;
    if (REQUIRE_ARM) return arm->isArmed();
    for (size_t i = 0; i < KNOWN_DEVICE_COUNT; i++) {
      if (!states[i].present) return true;
    }
    return false;
  }

  static struct netif *stationNetif() {
    struct netif *found = nullptr;
    ARP_LOCK();
    for (struct netif *n = netif_list; n != nullptr; n = n->next) {
      if (n->name[0] == 's' && n->name[1] == 't') { found = n; break; }
    }
    if (!found) found = netif_default;
    ARP_UNLOCK();
    return found;
  }

  void sweep() {
    struct netif *nif = stationNetif();
    if (!nif) return;

    for (size_t i = 0; i < KNOWN_DEVICE_COUNT; i++) {
      ip4_addr_t target;
      IP4_ADDR(&target, KNOWN_DEVICES[i].ip[0], KNOWN_DEVICES[i].ip[1],
                        KNOWN_DEVICES[i].ip[2], KNOWN_DEVICES[i].ip[3]);

      struct eth_addr  *ethRet = nullptr;
      const ip4_addr_t *ipRet  = nullptr;

      ARP_LOCK();
      const bool seen = etharp_find_addr(nif, &target, &ethRet, &ipRet) >= 0;
      etharp_request(nif, &target);
      ARP_UNLOCK();

      applyReading(i, seen);
    }

    publishOccupancy();
  }

  void applyReading(size_t i, bool seen) {
    DeviceState &s = states[i];
    const uint32_t now = millis();

    if (seen && !s.present) {
      const uint32_t awayFor = now - s.awaySince;
      s.present = true;
      changes++;
      homeSpan.addWebLog(true, "[presence] %s arrived (away %lus)",
                    KNOWN_DEVICES[i].name, (unsigned long)(awayFor / 1000));
      considerArrival(i, awayFor);
    } else if (!seen && s.present) {
      s.present = false;
      s.awaySince = now;
      changes++;
      homeSpan.addWebLog(true, "[presence] %s left", KNOWN_DEVICES[i].name);
    }
  }

  // Every refusal logs its reason. This is the only practical way to tune the
  // thresholds -- watch the serial log for a week and see which gate is the
  // one actually catching you out.
  void considerArrival(size_t i, uint32_t awayFor) {
    const char *who = KNOWN_DEVICES[i].name;

    if (!AUTO_UNLOCK_ENABLED) return;

    if (awayFor < MIN_AWAY_MS) {
      homeSpan.addWebLog(true, "[gate] %s: only away %lus, need %lus -- likely a WiFi blip",
                    who, (unsigned long)(awayFor / 1000),
                    (unsigned long)(MIN_AWAY_MS / 1000));
      return;
    }

    if (REQUIRE_ARM && !arm->isArmed()) {
      homeSpan.addWebLog(true, "[gate] %s: not armed -- geofence never fired", who);
      return;
    }

    if (firedAuto && millis() - lastAutoFire < AUTO_COOLDOWN_MS) {
      homeSpan.addWebLog(true, "[gate] %s: in cooldown", who);
      return;
    }

    if (!withinAllowedHours()) {
      homeSpan.addWebLog(true, "[gate] %s: outside permitted hours", who);
      return;
    }

    if (door->fire(OpenSource::Auto, who)) {
      lastAutoFire = millis();
      firedAuto = true;
      // One open per arrival. Coming back in needs a genuine leave-and-return.
      arm->disarm("auto unlock fired");
    }
  }

  static bool withinAllowedHours() {
    if (ALLOW_FROM_HOUR == 0 && ALLOW_TO_HOUR == 24) return true;

    struct tm t;
    if (!getLocalTime(&t, 0)) {
      // Fail closed. An unsynced clock must not be a way past the gate.
      homeSpan.addWebLog(true, "[gate] clock not synced");
      return false;
    }
    const int h = t.tm_hour;
    return (ALLOW_FROM_HOUR <= ALLOW_TO_HOUR)
             ? (h >= ALLOW_FROM_HOUR && h < ALLOW_TO_HOUR)
             : (h >= ALLOW_FROM_HOUR || h < ALLOW_TO_HOUR);   // window wraps midnight
  }

  void publishOccupancy() {
    uint8_t anyone = 0;
    for (size_t i = 0; i < KNOWN_DEVICE_COUNT; i++) {
      if (states[i].present) { anyone = 1; break; }
    }
    if (occupied.getVal() != anyone) occupied.setVal(anyone);
  }
};
