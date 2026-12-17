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
  p { margin:0 0 20px; color:var(--muted); }
  label { display:block; font-weight:600; margin-bottom:8px; }
  input { width:100%; font:inherit; font-size:20px; padding:14px 16px; border-radius:12px;
          border:1.5px solid color-mix(in srgb, var(--fg) 20%, transparent); background:transparent; color:inherit; }
  input:focus { outline:none; border-color:var(--accent); }
  button { width:100%; margin-top:16px; font:inherit; font-weight:600; font-size:20px; padding:16px; border:0;
           border-radius:12px; background:var(--accent); color:#fff; cursor:pointer; }
  button:disabled { opacity:.6; }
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

export function visitorPage({ basePath, windowMs, nonce }) {
  const body = `
<section id="ask">
  <h1>Hi there</h1>
  <p>Let us know you're at the door and someone will buzz you in.</p>
  <form id="f" novalidate>
    <label for="name">Your name</label>
    <input id="name" name="name" autocomplete="name" maxlength="40" required enterkeyhint="send">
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
  <h1>Come on in</h1>
  <p>The door is buzzing. Push it open now.</p>
</section>
<section id="nope" hidden aria-live="polite">
  <h1>No answer yet</h1>
  <p>Nobody has responded. Try calling or texting the person you're visiting.</p>
  <button id="again">Try again</button>
</section>
<script nonce="${nonce}">
(() => {
  const base = ${JSON.stringify(basePath)};
  const windowMs = ${Number(windowMs)};
  const $ = (id) => document.getElementById(id);
  const show = (id) => { for (const s of ['ask', 'wait', 'in', 'nope']) $(s).hidden = s !== id; };
  let timer = null;

  $('f').addEventListener('submit', async (e) => {
    e.preventDefault();
    const name = $('name').value.trim();
    if (!name) { $('err').textContent = 'Please enter your name.'; return; }
    $('send').disabled = true; $('err').textContent = '';
    try {
      const res = await fetch(base + '/visit', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name, website: e.target.website.value }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || 'Something went wrong. Please try again.');
      show('wait');
      poll(data.id, Date.now());
    } catch (err) {
      $('err').textContent = err.message;
    } finally {
      $('send').disabled = false;
    }
  });

  function poll(id, startedAt) {
    clearTimeout(timer);
    timer = setTimeout(async () => {
      let status = 'waiting';
      try {
        const res = await fetch(base + '/status/' + id, { cache: 'no-store' });
        if (res.ok) status = (await res.json()).status;
      } catch {}
      if (status === 'approved') return show('in');
      if (status === 'expired' || Date.now() - startedAt > windowMs + 15000) return show('nope');
      poll(id, startedAt);
    }, 2500);
  }

  $('again').addEventListener('click', () => { show('ask'); $('name').focus(); });
})();
</script>`;
  return layout('Front door', body);
}

// -------------------------------------------------------------- resident ---

export function approvePage({ name }) {
  return layout(
    `Let ${name} in?`,
    `
<h1>Let ${escapeHtml(name)} in?</h1>
<p>They're at the front door now.</p>
<form method="post">
  <button>Buzz them in</button>
</form>`,
  );
}

export function approvedPage({ name }) {
  return layout(
    'Door buzzing',
    `
<h1>Buzzing now</h1>
<p>The front door is open for ${escapeHtml(name)}. Everyone else was told you've got it.</p>`,
  );
}

export function alreadyPage({ name, by }) {
  return layout(
    'Already handled',
    `
<h1>Already handled</h1>
<p>${escapeHtml(by)} already let ${escapeHtml(name)} in.</p>`,
  );
}

export function expiredPage() {
  return layout(
    'Link expired',
    `
<h1>This request expired</h1>
<p>Visitor requests last 10 minutes. If they're still there, they can scan the tag again.</p>`,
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

export function notFoundPage() {
  return layout('Not found', `<h1>Nothing here</h1>`);
}

export function errorPage() {
  return layout('Error', `<h1>Something went wrong</h1><p>Please try again in a moment.</p>`);
}
