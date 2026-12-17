# Home

Home automation for the apartment: the Home Assistant setup on the Raspberry
Pi 5, and the devices and automations it runs.

The split flap display lives in its own repo
([wangykev/Splitflap](https://github.com/wangykev/Splitflap)). Home Assistant
only talks to it over its network interface.

## Layout

| Folder | What's in it |
|---|---|
| [`homeassistant/`](homeassistant/) | The Home Assistant config folder (`/config` on the Pi): `configuration.yaml`, automations, packages, the LLM / voice setup |
| [`door/`](door/) | Everything for the lobby door: the ESP32 that presses the intercom's Door button, NFC entry for residents, and the visitor check-in page |
| [`venus-app/`](venus-app/) | Entirety of Venus Core app as well as Venus Voice that handles the voice state machine as well as custom local webserver companion |

## Secrets

Nothing secret is committed. Every file that holds credentials is gitignored
and has a committed template next to it:

| Real file (ignored) | Template (committed) |
|---|---|
| `door/firmware/DoorOpener/secrets.h` | `secrets.example.h` |
| `homeassistant/secrets.yaml` | `secrets.example.yaml` |
| `door/visitor/.dev.vars` (local dev only; production uses `wrangler secret`) | `.dev.vars.example` |

After cloning, copy each template to its real name and fill it in.
