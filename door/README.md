# Door

Everything for the lobby door.

| Piece | Status |
|---|---|
| `firmware/DoorOpener/` -- ESP32 door opener (HomeSpan / HomeKit), documented below | Working, in use |
| Move control into Home Assistant (likely ESPHome) | Planned |
| [NFC tag](NFC.md) for residents -- scan to buzz in, no buttons with gloves on | Built, needs a tag + Shortcut setup |
| [Visitor check-in](visitor/) -- visitors scan the same tag, enter their name, residents at home get a notification to let them in | Built, needs deploying |

The rest of this file documents the current firmware, formerly "Mobile ID".

---

ESP32 that presses the "Door" button on a Pacific Electronics 3404 apartment
intercom station, exposed to iPhones as a native Apple HomeKit accessory.

No Home Assistant, no cloud account, no port forwarding, and no app to
install -- HomeSpan implements Apple's HAP directly on the ESP32, so it pairs
into the Home app the same way a commercial accessory would.

## What you end up with

Three services on one accessory:

| Service | Type | Role |
|---|---|---|
| Front Door | LockMechanism | manual buzz-in, Face ID confirmed |
| Auto Unlock | Switch | the arming window -- what automation flips |
| Someone Home | OccupancySensor | visibility into presence detection |

The split matters. Apple will not let an automation unlock a `LockMechanism`
without a human tap. Rather than fight that, the only thing automation
touches is the **Switch**, which by itself opens nothing -- it arms a window.
The relay still needs the ESP32 to independently confirm you actually
arrived. Automating a harmless thing beats weakening a dangerous one.

### The walk

1. ~150 m out, a Shortcuts automation on your iPhone turns on **Auto Unlock**.
   The ESP32 arms for 15 minutes and switches from a 30 s presence sweep to a
   2 s one.
2. You reach WiFi range. Your phone associates to the Xfinity gateway. Within ~2 s the
   ESP32 sees your reserved IP go from absent to present.
3. Gate chain -- armed? away >= 10 min? cooldown clear? within permitted
   hours? All four pass, GPIO4 goes HIGH for 4 s, the lobby buzzes.
4. Instantly disarms and enters cooldown. It cannot fire again until you
   genuinely leave and come back.
5. Anything fails -- dead phone, no signal, a guest, it just missed -- open
   Home, tap Front Door, Face ID. That path never depends on any of the above.

## Hardware

| | |
|---|---|
| Relay | Teyleten 1-ch optocoupler, ASIN B07XGZSYJV |
| Trigger | **HIGH level** (verified) |
| Optocoupler | EL817 |
| Relay part | SRD-03VDC-SL-C, 3 V coil, ~120 mA |
| Signal pin | GPIO4 |

    ESP32 GPIO4  ->  relay IN
    ESP32 3V3    ->  relay VCC
    ESP32 GND    ->  relay GND
    relay COM    ->  one side of the 3404 "Door" button
    relay NO     ->  other side of the 3404 "Door" button

COM + NO, never NC. NC would hold the door button pressed whenever the ESP32
is unpowered.

Add a **10 kOhm resistor across the relay module's IN and GND pins** -- at the
relay end, not the ESP32 end. It is the same electrical net either way, but the
physical position decides what it protects against: at the relay's IN pin it
holds the trigger low during boot, and if the signal wire comes loose, and
while the ESP32 is unplugged for reflashing. At the ESP32 end it only covers
the first.

Add **470-1000 uF across the relay module's VCC/GND pins**, also at the relay
end. The 3 V coil pulls ~120 mA the instant it closes, WiFi transmit peaks
around 300 mA, and a devkit regulator fed off USB can sag enough to brown out
mid-buzz. Sitting at the relay, the cap supplies that inrush locally and lets
the regulator refill it gently through the wire, instead of the spike being
dragged down the whole run -- decoupling belongs at the load. The module has a
jumper that lets the coil run off a separate supply from the signal side -- if
you have a spare 3.3 V source, use it and pull the jumper.

## Setup

### 1. Flash

Arduino IDE:

1. Boards Manager -> install **esp32** by Espressif.
2. Library Manager -> install **HomeSpan**.
3. Copy `firmware/DoorOpener/secrets.example.h` to `secrets.h` (gitignored --
   every credential lives there, never in `config.h`) and fill it in:
   - `PAIRING_CODE` -- change it. It is the only thing between a neighbour
     and your lobby door.
   - `OTA_PASSWORD`, `WEB_USERS`, `AIO_USERNAME` / `AIO_KEY`, `REMOTE_USERS`.
   - `KNOWN_DEVICES` -- one entry per resident phone (fill IPs in step 3).
4. **Tools -> Partition Scheme -> "Minimal SPIFFS (1.9MB APP with OTA/128KB
   SPIFFS)".** The default 1.2MB app partition is too small -- the build is
   ~1.42MB and fails with "Sketch too big". Pick this now rather than later:
   changing partition schemes after pairing can move NVS and force you to
   re-pair every phone.
5. Pick your board, Upload.

Verified to build clean (no warnings) against esp32 core 3.3.11 and HomeSpan
2.1.7: 1416056 bytes flash (72%), 61720 bytes RAM (18%).

    arduino-cli compile --warnings all       --fqbn esp32:esp32:esp32:PartitionScheme=min_spiffs       firmware/DoorOpener

The five files show up as tabs in the IDE. `config.h` holds every tunable;
nothing else needs editing to change behaviour.

### 2. Pair

1. Serial monitor at 115200 baud.
2. Type `W` to enter WiFi credentials, or join the `HomeSpan-Setup` AP.
3. Home app -> Add Accessory -> More options -> **Front Door** -> pairing code.
4. Home app -> invite the other residents. Each gets their own revocable
   access; nobody shares a password.

At this point the manual button works. Test it before going further.

### 3. Reserve each phone's IP

Presence detection is by ARP, not ping -- a sleeping iPhone ignores ICMP but
its WiFi chip answers ARP in hardware. That needs a stable address per phone.

On each iPhone: **Settings -> Wi-Fi -> (i) -> Private Wi-Fi Address -> Off**
(or Fixed). "Rotating" changes the MAC, which changes the DHCP identity, which
breaks the reservation.

Then in the **Xfinity admin tool** at http://10.0.0.1 (or the Xfinity app):
Connected Devices -> Devices -> find each phone -> Edit -> Reserved IP. Put
those addresses in `KNOWN_DEVICES` and reflash. The LAN is 10.0.0.x, not the
192.168.x default you may be used to.

### 4. The arrival automation

On each resident's iPhone, in **Shortcuts**:

1. Automation tab -> **+** -> **Arrive**
2. Choose home as the location. A larger radius gives the ESP32 more warning.
3. Next -> add action -> search **Home** -> Control Home -> pick
   **Auto Unlock** -> Turn On
4. **Run Immediately**, and turn **Notify When Run** off.

Optionally add a matching **Leave** automation that turns it off -- though the
window expires on its own after 15 minutes.

Shortcuts automations run on the phone itself, so this needs no hub.

## Tuning

Watch the serial log. Every refusal says which gate caught it:

    [presence] Kevin arrived (away 1840s)
    [gate] Kevin: not armed -- geofence never fired
    [door] OPEN (auto/Kevin)  holding 4000ms  uptime 51204s

Run it for a week with `AUTO_UNLOCK_ENABLED = true` and watch which gate is
the one actually catching you out before changing any thresholds.

`AUTO_UNLOCK_ENABLED = false` in `config.h` reverts to manual-button-only
without touching anything else.

## Notes

**Don't hold the button for 30 seconds.** Holding the 3404's Door button
energizes the lobby strike the whole time, buzzing loudly. Strikes on 4-wire
intercom systems are usually intermittent-duty rated; 30 s of continuous
energizing can cook the coil, and that is the building's hardware. `PULSE_MS`
is 4 s with an 8 s compile-time ceiling. The walk-up delay is solved by the
arming window, not by a longer press.

**No hub means LAN only.** Without an Apple TV or HomePod, the Home app
button works at home but not remotely. The Shortcuts automation runs
on-device and does not care. A HomePod mini gets you remote access and Home
app automations.

**Xfinity gateway.** The router and the AP are the same box, gateway 10.0.0.1.
The ESP32 is 2.4 GHz only and the gateway merges both bands under one SSID --
fine, it associates on 2.4. ARP is bridged between bands, so presence
detection still sees phones steered to 5 GHz. Everything must be on the main
network, not guest, which isolates clients.

If presence detection behaves oddly and everything else checks out, try
toggling **xFi Advanced Security** -- it can interfere with unusual local
traffic.

**Shared entrance.** This is a building door your neighbours also depend on.
The gate chain is deliberately conservative for that reason -- `REQUIRE_ARM`
in particular is what stops a WiFi blip from opening it.

**The one residual failure mode.** A sleeping iPhone can stop answering ARP
for hours, which reads as "away". If the arrive geofence then re-fires
spuriously while you are home, and the phone wakes inside the 15 minute arm
window, the door opens with nobody at it. Both halves are unlikely and both
have to happen together, but the way to find out is empirical: watch **Someone
Home** in the Home app overnight. If it flaps while everyone is asleep, the
first half is real for your phones, and the fix is already built -- narrow
`ALLOW_FROM_HOUR` / `ALLOW_TO_HOUR` to waking hours. That is what that gate is
for.
