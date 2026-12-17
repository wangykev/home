#pragma once
// TEMPLATE. Copy to secrets.h (gitignored) and fill in. Every credential
// for the door lives here. config.h includes
// this file after defining the KnownDevice / WebUser / RemoteUser structs.

constexpr char PAIRING_CODE[] = "00000000";   // 8 digits, no dashes.
constexpr char OTA_PASSWORD[] = "change-me";

constexpr KnownDevice KNOWN_DEVICES[] = {
  {"Resident", {10, 0, 0, 100}},
  {"Resident", {10, 0, 0, 100}},
  {"Resident", {10, 0, 0, 100}},
  {"Resident", {10, 0, 0, 100}},
};

constexpr WebUser WEB_USERS[] = {
  {"Resident", "resident", "change-me"},
  {"Resident", "resident", "change-me"},
  {"Resident", "resident", "change-me"},
  {"Resident", "resident", "change-me"}
};

constexpr char AIO_USERNAME[] = "your-adafruit-username";
constexpr char AIO_KEY[]      = "aio_xxxxxxxxxxxxxxxxxxxxxxxxxxxx";

constexpr RemoteUser REMOTE_USERS[] = {
  {"Resident", "change-me"},
  {"Resident", "change-me"},
  {"Resident", "change-me"},
  {"Resident", "change-me"},
  // The visitor check-in site (door/visitor/). Same value as its VISITOR_TOKEN secret.
  {"Visitor", "long-random-token-no-colons"},
};
