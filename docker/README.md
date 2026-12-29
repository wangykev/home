# Containers on the Pi (draft)

`compose.yaml` lists the containers: Home Assistant, Mosquitto (MQTT),
Zigbee2MQTT (the door sensor) and the split-flap Companion. **It hasn't been run
yet, and was written without seeing what's already running.**

## Before using it: compare with the Pi

```sh
docker ps --format 'table {{.Names}}\t{{.Image}}\t{{.Ports}}'
docker inspect homeassistant --format '{{.HostConfig.NetworkMode}} {{json .Mounts}}'
```

- **Home Assistant and MQTT already run there.** Either point `HA_CONFIG_DIR`
  and the Mosquitto folders at the existing data, or keep those containers and
  copy only `zigbee2mqtt` and `companion` into the existing Compose file. A
  wrong folder starts Home Assistant empty; the old data is still in the old folder.
- **Back up** the Home Assistant config folder first, and stop the old
  containers before starting these: two can't use the same port or name.
- If Home Assistant turns out not to use host networking, it can't use
  `localhost` below. Use the Pi's address instead.

## First start

```sh
cp .env.example .env    # then fill it in
set -a; . ./.env; set +a
mkdir -p "$DATA_DIR"/mosquitto/{config,data} "$DATA_DIR"/{zigbee2mqtt,companion}
cp mosquitto/mosquitto.conf "$DATA_DIR/mosquitto/config/"
cp zigbee2mqtt/configuration.yaml "$DATA_DIR/zigbee2mqtt/"

# Skip if the existing broker and its login are kept. Asks for the password.
docker compose run --rm mosquitto mosquitto_passwd -c /mosquitto/config/passwd "$MQTT_USER"

docker compose config --quiet    # checks the file
docker compose up -d
docker compose ps
```

Without the dongle plugged in, Zigbee2MQTT can't start. Until it arrives, start
the others by name: `docker compose up -d companion`.

## Then, in Home Assistant

1. Add the **MQTT** integration: broker `localhost`, port 1883, the login from
   `.env`. If it offers **ZHA** for the dongle, ignore it.
2. In `secrets.yaml`:
   `splitflap_message_url: http://localhost:8000/api/message?display=default`
3. Open Zigbee2MQTT's page (see `compose.yaml`), choose **Permit join**, hold the
   sensor's button until it blinks, then rename it to `apartment_door`.
4. Check the name of its contact entity in Home Assistant and put that in
   `packages/welcome.yaml`. It is probably `binary_sensor.apartment_door_contact`.

## Everyday commands

| Task | Command (from this folder) |
|---|---|
| See what's running | `docker compose ps` |
| Read logs | `docker compose logs -f companion` |
| Restart one | `docker compose restart zigbee2mqtt` |
| Update everything but the Companion | `docker compose pull --ignore-buildable && docker compose up -d` |
| Update the Companion from GitHub | `docker compose build --pull companion && docker compose up -d companion` |
