#pragma once
#include <WebServer.h>
#include "HomeSpan.h"
#include "config.h"
#include "door_release.h"

/*
 * A minimal, mobile-friendly page with one button, protected by HTTP Basic
 * Auth with one login per person. Exists entirely outside HomeKit -- no
 * pairing, no invite, no home hub, works from any phone's browser.
 *
 * Every open goes through DoorRelease::fire(), the exact same function
 * HomeKit and the presence tracker call, so the rate limit and pulse-length
 * ceiling in door_release.h apply here unchanged -- this file adds a second
 * door to the relay, not a second way the relay behaves.
 *
 * Runs on its own port (WEB_BUTTON_PORT), separate from HomeSpan's own HTTP
 * server on port 80, so the two never conflict.
 */

static const char WEB_BUTTON_PAGE[] = R"HTML(<!DOCTYPE html>
<html><head><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="apple-mobile-web-app-capable" content="yes">
<title>Front Door</title>
<style>
  body{font-family:-apple-system,BlinkMacSystemFont,sans-serif;background:#12181a;
       color:#eee;display:flex;flex-direction:column;align-items:center;
       justify-content:center;height:100vh;margin:0;-webkit-tap-highlight-color:transparent}
  button{font-size:1.4rem;padding:1.4em 3em;border-radius:18px;border:none;
         background:#0e6e5c;color:#fff;font-weight:600;-webkit-user-select:none}
  button:active{background:#0a5847}
  button:disabled{background:#2a3532;color:#789}
  #msg{margin-top:1.4em;min-height:1.4em;color:#9db8b0;font-size:0.95rem}
</style></head><body>
<button id="b">Open Door</button>
<div id="msg"></div>
<script>
var b=document.getElementById('b'), m=document.getElementById('msg');
b.onclick=function(){
  b.disabled=true; m.textContent='Opening...';
  fetch('/open',{method:'POST'})
    .then(function(r){return r.text()})
    .then(function(t){ m.textContent=t; })
    .catch(function(){ m.textContent='Network error -- try again.'; })
    .finally(function(){ setTimeout(function(){ b.disabled=false; }, 2000); });
};
</script></body></html>
)HTML";

class WebButton {
public:
  explicit WebButton(DoorRelease *door) : _door(door), _server(WEB_BUTTON_PORT) {}

  void begin() {
    _server.on("/", HTTP_GET, [this]() { handleRoot(); });
    _server.on("/open", HTTP_POST, [this]() { handleOpen(); });
    _server.onNotFound([this]() { _server.send(404, "text/plain", "Not found"); });
    _server.begin();
    homeSpan.addWebLog(true, "[web] button listening on port %u", WEB_BUTTON_PORT);
  }

  void loop() { _server.handleClient(); }

private:
  DoorRelease *_door;
  WebServer    _server;

  // Tries each configured login against this request's Authorization header.
  // WebServer::authenticate() re-reads that header fresh on every call, so
  // looping candidates against it here is safe and correctly finds whichever
  // one (if any) the browser actually sent.
  const char *authenticatedName() {
    for (size_t i = 0; i < WEB_USER_COUNT; i++) {
      if (_server.authenticate(WEB_USERS[i].user, WEB_USERS[i].pass)) {
        return WEB_USERS[i].name;
      }
    }
    return nullptr;
  }

  void handleRoot() {
    const char *name = authenticatedName();
    if (!name) return _server.requestAuthentication();
    _server.send(200, "text/html", WEB_BUTTON_PAGE);
  }

  void handleOpen() {
    // Re-checked independently of handleRoot(), since a client can call this
    // endpoint directly without ever loading the page first.
    const char *name = authenticatedName();
    if (!name) return _server.requestAuthentication();

    bool opened = _door->fire(OpenSource::Web, name);
    _server.send(200, "text/plain", opened ? "Door opened." : "Just used -- wait a moment and try again.");
  }
};
