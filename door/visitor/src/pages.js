// HTML for every page. No external assets: one request per page, nothing to
// load from a CDN, and a strict Content-Security-Policy.
//
// Nothing here may reveal who lives here or whether anyone is home -- the
// visitor page is reachable by anyone who scans the tag.

export function escapeHtml(s) {
  return String(s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);
}

const STYLE = `
  :root { color-scheme: light dark; --bg:#f6f4ef; --fg:#1d1d1f; --muted:#6b6b70; --accent:#1f6f5c; --card:#fff; --err:#b3261e; }
  @media (prefers-color-scheme: dark) { :root { --bg:#151515; --fg:#f2f2f2; --muted:#a0a0a6; --accent:#4fb39a; --card:#222; --err:#f2b8b5; } }
  * { box-sizing: border-box; }
  body { margin:0; min-height:100dvh; display:grid; place-items:center; background:var(--bg); color:var(--fg);
         font: 18px/1.45 system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; padding: 24px; }
  main { width:100%; max-width:420px; background:var(--card); border-radius:20px; padding:32px 28px;
         box-shadow: 0 1px 2px rgba(0,0,0,.06), 0 8px 32px rgba(0,0,0,.08); }
  h1 { font-size:28px; line-height:1.2; margin:0 0 8px; }
  h2 { font-size:22px; line-height:1.25; margin:0 0 8px; }
  p { margin:0 0 20px; color:var(--muted); }
  label { display:block; font-weight:600; margin-bottom:8px; }
  input { width:100%; font:inherit; font-size:20px; padding:14px 16px; border-radius:12px;
          border:1.5px solid color-mix(in srgb, var(--fg) 20%, transparent); background:transparent; color:inherit; }
  input:focus { outline:none; border-color:var(--accent); }
  button { width:100%; margin-top:16px; font:inherit; font-weight:600; font-size:20px; padding:16px; border:0;
           border-radius:12px; background:var(--accent); color:#fff; cursor:pointer; }
  button:disabled { opacity:.6; }
  button.secondary { background:transparent; color:var(--fg); border:1.5px solid color-mix(in srgb, var(--fg) 25%, transparent); }
  .row { display:flex; gap:10px; } .row button { margin-top:12px; }
  .badge { display:inline-block; font-size:15px; font-weight:600; padding:4px 10px; border-radius:999px; margin-bottom:12px;
           background:color-mix(in srgb, var(--accent) 15%, transparent); color:var(--accent); }
  .badge.off { background:color-mix(in srgb, var(--fg) 8%, transparent); color:var(--muted); }
  .small { font-size:15px; } .small a { color:var(--accent); word-break:break-all; }
  hr { border:0; border-top:1px solid color-mix(in srgb, var(--fg) 12%, transparent); margin:28px 0 20px; }
  .guests { list-style:none; margin:0 0 8px; padding:0; }
  .guests li { display:flex; align-items:center; justify-content:space-between; gap:12px; padding:10px 0;
               border-bottom:1px solid color-mix(in srgb, var(--fg) 10%, transparent); }
  .guests li span { min-width:0; overflow-wrap:anywhere; } .guests .small { color:var(--muted); }
  button.x { width:auto; margin:0; padding:8px 14px; font-size:16px; flex:none; }
  .err { color:var(--err); margin:12px 0 0; min-height:1.45em; }
  .hp { position:absolute; left:-10000px; width:1px; height:1px; overflow:hidden; }
  .dots { display:flex; gap:8px; margin-top:4px; }
  .dots i { width:10px; height:10px; border-radius:50%; background:var(--accent); animation: b 1.2s infinite ease-in-out; }
  .dots i:nth-child(2) { animation-delay:.15s } .dots i:nth-child(3) { animation-delay:.3s }
  @keyframes b { 0%,80%,100% { opacity:.25; transform:scale(.8) } 40% { opacity:1; transform:scale(1) } }
  [hidden] { display:none !important; }
`;

function layout(title, body) {
  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="robots" content="noindex, nofollow">
<title>${escapeHtml(title)}</title>
<style>${STYLE}</style>
</head>
<body>
<main>
${body}
</main>
</body>
</html>`;
}

// --------------------------------------------------------------- visitor ---

// Identical in party mode on purpose: guests always go through "Hang tight"
// and get let in, so it feels like the host buzzed them in.
export function visitorPage({ basePath, session, sessionMs, windowMs, nonce }) {
  const body = `
<section id="ask">
  <h1>Hi there</h1>
  <p>Let us know who's here and someone will buzz you in. With friends? Add their names too.</p>
  <form id="f" novalidate>
    <label for="name">Your name(s)</label>
    <input id="name" name="name" autocomplete="name" maxlength="80" required enterkeyhint="send">
    <div class="hp" aria-hidden="true"><input name="website" tabindex="-1" autocomplete="off"></div>
    <button id="send">Let them know</button>
    <p class="err" id="err" role="alert"></p>
  </form>
</section>
<section id="wait" hidden aria-live="polite">
  <h1>Hang tight</h1>
  <p>We've let them know you're here. Keep this page open.</p>
  <div class="dots"><i></i><i></i><i></i></div>
</section>
<section id="in" hidden aria-live="polite">
  <h1>Walk up the stairs and come in</h1>
  <p id="inmsg">The door is unlocked.</p>
  <div id="rebuzz" hidden>
    <p>Missed it? You can buzz the door again for the next couple of minutes.</p>
    <button id="rb">Buzz again</button>
    <p class="err" id="rberr" role="alert"></p>
  </div>
</section>
<section id="nope" hidden aria-live="polite">
  <h1>No answer</h1>
  <p>Nobody responded. Try calling or texting the person you're visiting, or tap your phone on the tag at the door to try again.</p>
</section>
<section id="rescan" hidden aria-live="polite">${RESCAN}
</section>
<script nonce="${nonce}">
(() => {
  const base = ${JSON.stringify(basePath)};
  const session = ${JSON.stringify(session)};
  const windowMs = ${Number(windowMs)};
  const $ = (id) => document.getElementById(id);
  const show = (id) => { for (const s of ['ask', 'wait', 'in', 'nope', 'rescan']) $(s).hidden = s !== id; };

  // The page retires itself: 5 minutes after the scan if nobody checked in,
  // or once a visit is over. The server enforces the same limits; this just
  // says so instead of letting a stale tab fail. A deadline rather than a
  // timer, because phones pause timers in background tabs.
  let deadline = Date.now() + ${Number(sessionMs)};
  let dead = false;
  function expire() {
    dead = true; deadline = null;
    show('rescan');
  }
  function check() { if (!dead && deadline && Date.now() >= deadline) expire(); }
  setInterval(check, 1000);
  document.addEventListener('visibilitychange', check);
  window.addEventListener('pageshow', check);   // back/forward cache restores

  $('f').addEventListener('submit', async (e) => {
    e.preventDefault();
    if (dead) return;
    const name = $('name').value.trim();
    if (!name) { $('err').textContent = 'Please enter your name(s).'; return; }
    $('send').disabled = true; $('err').textContent = '';
    try {
      const res = await fetch(base + '/visit', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name, session, website: e.target.website.value }),
      });
      const data = await res.json().catch(() => ({}));
      if (data.expired) return expire();
      if (!res.ok) throw new Error(data.error || 'Something went wrong. Please try again.');
      deadline = null;                            // the visit sets the limits now
      show('wait');
      poll(data.id, Date.now());
    } catch (err) {
      $('err').textContent = err.message;
    } finally {
      $('send').disabled = false;
    }
  });

  // Each request is held open by the server and answered the moment a
  // resident lets us in, then we ask again straight away. Only a failed
  // request waits before retrying.
  async function poll(id, startedAt) {
    while (!dead) {
      let status = 'waiting', rebuzzMs = 0, failed = false;
      try {
        const res = await fetch(base + '/status/' + id + '?wait=1', { cache: 'no-store' });
        if (res.ok) ({ status, rebuzzMs = 0 } = await res.json());
        else failed = true;
      } catch { failed = true; }
      if (status === 'approved') return letIn(id, rebuzzMs);
      if (status === 'expired' || Date.now() - startedAt > windowMs + 15000) {
        dead = true;
        return show('nope');
      }
      if (failed) await new Promise((r) => setTimeout(r, 1000));
    }
  }

  // Let in: offer "Buzz again" until the server's window closes, then retire
  // the page. With no window left, keep the let-in message up briefly first.
  let visitId = null;
  function letIn(id, rebuzzMs) {
    visitId = id;
    show('in');
    $('rebuzz').hidden = !(rebuzzMs > 0);
    deadline = Date.now() + Math.max(rebuzzMs || 0, 30000);
  }
  $('rb').addEventListener('click', async () => {
    if (dead) return;
    $('rb').disabled = true; $('rberr').textContent = '';
    try {
      const res = await fetch(base + '/rebuzz/' + visitId, { method: 'POST' });
      const data = await res.json().catch(() => ({}));
      if (res.status === 410) return expire();
      if (!res.ok) { $('rberr').textContent = data.error || 'Something went wrong.'; return; }
      $('inmsg').textContent = 'Buzzing again. Push the door now.';
      if (!(data.rebuzzMs > 0)) { $('rebuzz').hidden = true; deadline = Date.now() + 30000; }
      else deadline = Date.now() + data.rebuzzMs;
    } catch {
      $('rberr').textContent = 'No connection. Try again.';
    } finally {
      // Matches the server's gap, so a second tap can't land mid-buzz.
      setTimeout(() => { $('rb').disabled = false; }, 6000);
    }
  });
})();
</script>`;
  return layout('Front door', body);
}

// -------------------------------------------------------------- resident ---

export function approvePage({ name, alreadyIn = false }) {
  return layout(
    `Let ${name} in?`,
    `
<h1>Let ${escapeHtml(name)} in?</h1>
<p>${alreadyIn ? "They've been let in. Tap again if they missed the buzz." : "They're at the front door now."}</p>
<form method="post">
  <button>Buzz them in</button>
</form>`,
  );
}

// Shown for every tap that leads to the door buzzing -- including a second
// resident tapping at the same moment, where the door is already buzzing.
export function approvedPage({ name, first = true }) {
  return layout(
    'Door buzzing',
    `
<h1>Buzzing now</h1>
<p>The front door is open for ${escapeHtml(name)}.${first ? " Everyone else was told you've got it." : ''}</p>`,
  );
}

export function expiredPage() {
  return layout(
    'Link expired',
    `
<h1>This request expired</h1>
<p>Visitor requests last 5 minutes. If they're still there, they can scan the tag again.</p>`,
  );
}

export function failedPage() {
  return layout(
    'Could not open',
    `
<h1>Couldn't reach the door</h1>
<p>The request didn't go through. Try again, or use the Home app.</p>
<form method="post"><button>Try again</button></form>`,
  );
}

// Each resident's own page, at /r/<their key>. Bookmark it or add it to the
// home screen.
export function controlPage({ name, party, hours, guests = [], guestHours = [], guestUrl }) {
  const status = party
    ? `<span class="badge">On until ${escapeHtml(party.until)}</span>
<p>${party.by ? `Turned on by ${escapeHtml(party.by)}. ` : ''}Guests who check in at the door tag are let in automatically a few seconds later, as if someone tapped the notification. It switches itself off at ${escapeHtml(party.until)}.</p>`
    : `<span class="badge off">Off</span>
<p>Visitors who scan the door tag send a notification, and someone home has to let them in.</p>`;
  const verb = party ? 'Change to' : 'Turn on for';
  return layout(
    'Door',
    `
<h1>Party mode</h1>
${status}
<form method="post">
  <input type="hidden" name="action" value="on">
  <label>${verb}</label>
  <div class="row">
    ${hours.map((h) => `<button name="hours" value="${h}">${h} hours</button>`).join('')}
  </div>
</form>
${party ? '<form method="post"><input type="hidden" name="action" value="off"><button class="secondary">Turn off now</button></form>' : ''}
<hr>
${guestList(guests, guestHours)}
<hr>
<p class="small">Guest link, for invites or a QR code:<br><a href="${escapeHtml(guestUrl)}">${escapeHtml(guestUrl)}</a></p>
<p class="small">Signed in as ${escapeHtml(name)}. Everyone else gets a notification when party mode changes.</p>`,
  );
}

function guestList(guests, guestHours) {
  const rows = guests
    .map((g) => {
      const notes = [`until ${g.until}`, g.by && `added by ${g.by}`, g.arrived && `arrived ${g.arrived}`].filter(Boolean);
      return `<li><span>${escapeHtml(g.name)}<br><span class="small">${escapeHtml(notes.join(' · '))}</span></span>
  <form method="post"><input type="hidden" name="action" value="guest-remove"><input type="hidden" name="id" value="${escapeHtml(g.id)}"><button class="secondary x">Remove</button></form></li>`;
    })
    .join('\n');
  return `<h2>Guest list</h2>
<p>Expecting someone? Add their name and they're let in automatically when they check in at the door tag, even with different caps or a small typo. Whoever added them gets a notification when they arrive.</p>
${rows ? `<ul class="guests">\n${rows}\n</ul>` : ''}
<form method="post">
  <input type="hidden" name="action" value="guest-add">
  <label for="names">Names</label>
  <input id="names" name="names" maxlength="200" autocomplete="off" required>
  <label style="margin-top:16px">Let them in for the next</label>
  <div class="row">
    ${guestHours.map((h) => `<button name="hours" value="${h}">${h}h</button>`).join('')}
  </div>
</form>
<p class="small">Separate names with commas. Short names (3 letters or fewer) have to be typed exactly, and if you list a full name, they need to type the full name.</p>`;
}

// What an old visitor page turns into, and what an expired page address shows.
const RESCAN = `
  <h1>Scan the tag again</h1>
  <p>This page has expired. Tap your phone on the tag at the door again to check in.</p>`;

export function rescanPage() {
  return layout('Scan the tag again', RESCAN);
}

export function notFoundPage() {
  return layout('Not found', `<h1>Nothing here</h1>`);
}

export function errorPage() {
  return layout('Error', `<h1>Something went wrong</h1><p>Please try again in a moment.</p>`);
}
