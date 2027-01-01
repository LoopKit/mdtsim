package main

// indexHTML is the page served at /. It is self-contained (no external
// assets, so it works on a Pi with no internet) and drives the JSON API in
// api.go, which it polls.
const indexHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Medtronic pump simulator</title>
<style>
  :root { color-scheme: dark; --bg:#14161a; --card:#1d2026; --line:#2b2f37; --fg:#e8eaed; --mut:#9aa0aa; --accent:#4f9cf8; --ok:#43c06d; --warn:#e0a53b; --bad:#e2574c; }
  * { box-sizing:border-box; }
  body { margin:0; font:15px/1.4 -apple-system,Segoe UI,Roboto,sans-serif; background:var(--bg); color:var(--fg); }
  header { padding:16px; border-bottom:1px solid var(--line); display:flex; flex-wrap:wrap; gap:4px 20px; align-items:baseline; }
  header h1 { font-size:18px; margin:0; }
  header .meta { color:var(--mut); font-size:13px; }
  main { max-width:760px; margin:0 auto; padding:16px; display:grid; gap:16px; }
  .card { background:var(--card); border:1px solid var(--line); border-radius:10px; padding:16px; }
  .card h2 { font-size:13px; text-transform:uppercase; letter-spacing:.05em; color:var(--mut); margin:0 0 12px; }
  .big { display:flex; align-items:baseline; gap:12px; flex-wrap:wrap; }
  .big .val { font-size:36px; font-weight:600; }
  .big .unit { color:var(--mut); }
  .pill { margin-left:auto; padding:3px 10px; border-radius:20px; font-size:13px; background:#2b2f37; }
  .pill.ok { background:rgba(67,192,109,.18); color:var(--ok); }
  .pill.warn { background:rgba(224,165,59,.18); color:var(--warn); }
  .pill.bad { background:rgba(226,87,76,.18); color:var(--bad); }
  label { display:block; font-size:13px; color:var(--mut); margin:10px 0 4px; }
  input[type=number], select { width:100%; padding:8px; background:#14161a; border:1px solid var(--line); border-radius:7px; color:var(--fg); font-size:15px; }
  .row { display:flex; gap:12px; flex-wrap:wrap; align-items:flex-end; }
  .row > div { flex:1; min-width:120px; }
  .seg { display:flex; gap:8px; flex-wrap:wrap; }
  .seg button { flex:1; min-width:110px; }
  button { padding:9px 14px; background:#2b2f37; color:var(--fg); border:1px solid var(--line); border-radius:7px; font-size:14px; cursor:pointer; }
  button:hover { border-color:var(--accent); }
  button.active { background:var(--accent); border-color:var(--accent); color:#0b0d10; font-weight:600; }
  button.active.bad { background:var(--bad); border-color:var(--bad); }
  table { width:100%; border-collapse:collapse; font-size:14px; }
  th, td { text-align:left; padding:6px 8px; border-bottom:1px solid var(--line); }
  th { color:var(--mut); font-weight:500; }
  td:first-child { white-space:nowrap; }
  .muted { color:var(--mut); font-size:13px; }
  .err { color:var(--bad); font-size:13px; min-height:18px; }
  footer { max-width:760px; margin:0 auto; padding:4px 16px 24px; color:var(--mut); font-size:12px; }
</style>
</head>
<body>
<header>
  <h1>Medtronic pump simulator</h1>
  <span class="meta" id="model"></span>
  <span class="meta" id="serial"></span>
  <span class="meta" id="rl"></span>
</header>
<main>
  <div class="card">
    <h2>Pump</h2>
    <div class="big">
      <span class="val" id="reservoir">–</span><span class="unit">U left</span>
      <span class="unit" id="battery"></span>
      <span class="pill" id="state">–</span>
    </div>
    <p class="muted" id="asked"></p>
  </div>

  <div class="card">
    <h2>The next bolus</h2>
    <div class="seg" id="silence">
      <button data-mode="none">Acknowledged</button>
      <button data-mode="command">First packet unacknowledged</button>
      <button data-mode="arguments">No ack, delivered</button>
      <button data-mode="lost">No ack, not delivered</button>
    </div>
    <p class="muted" id="silenceMeans"></p>
    <p class="muted">A Medtronic bolus is two packets from the phone: a first one that says a bolus is coming, with no amount in it, and a second that carries the amount. The pump acknowledges each. Uncertain delivery is the phone sending the amount and getting no acknowledgement: the pump may have received it and be delivering, or may never have received it. If the first packet goes unacknowledged the phone never sends the amount, so it knows nothing was delivered. The choice stays until it is changed.</p>
  </div>

  <div class="card">
    <h2>Range between the RileyLink and the pump</h2>
    <div class="seg">
      <button id="inRange">In range</button>
      <button id="outRange">Out of range</button>
    </div>
    <div class="row">
      <div><label for="outMin">Out of range for (minutes)</label><input type="number" id="outMin" min="0.5" step="0.5" value="5"></div>
      <div><button id="outFor">Start</button></div>
    </div>
    <p class="muted" id="rangeNote"></p>
  </div>

  <div class="card">
    <h2>Pump settings</h2>
    <div class="row">
      <div><label for="modelSel">Model</label><select id="modelSel"></select></div>
      <div><label for="resIn">Reservoir (U)</label><input type="number" id="resIn" min="0" max="300" step="1"></div>
      <div><label for="batIn">Battery (V)</label><input type="number" id="batIn" min="0" max="2" step="0.05"></div>
      <div><button id="applyPump">Apply</button></div>
    </div>
    <div class="seg" style="margin-top:12px">
      <button id="suspend">Suspend at the pump</button>
      <button id="esc">Press ESC</button>
      <button id="act">Press ACT</button>
      <button id="message">Show a message</button>
      <button id="empty">Empty reservoir alarm</button>
    </div>
    <p class="muted" id="screen"></p>
    <p class="muted">Loop reads the model when the pump is added and keeps it: after changing the model, delete the pump in Loop and add it again.</p>
    <p class="err" id="err"></p>
  </div>

  <div class="card">
    <h2>Boluses the pump took</h2>
    <table><thead><tr><th>Time</th><th>Units</th></tr></thead><tbody id="boluses"></tbody></table>
    <p class="muted">This is what the pump's history hands to Loop, whether or not Loop heard the bolus go in.</p>
  </div>

  <div class="card">
    <h2>What happened</h2>
    <table><tbody id="events"></tbody></table>
  </div>
</main>
<footer>The page reads <code>/status</code> every two seconds. The same things can be done with <code>curl</code>: see the README.</footer>
<script>
const $ = id => document.getElementById(id);
const time = t => new Date(t).toLocaleTimeString();
let filled = false;

function text(el, s) { el.textContent = s; }
function rows(body, list, cells) {
  body.replaceChildren(...list.map(item => {
    const tr = document.createElement('tr');
    for (const c of cells(item)) { const td = document.createElement('td'); td.textContent = c; tr.appendChild(td); }
    return tr;
  }));
}

function show(s) {
  text($('model'), 'Model ' + s.model);
  text($('serial'), 'Pump ID ' + s.serial);
  text($('rl'), s.rileyLink);
  text($('reservoir'), s.reservoir.toFixed(1));
  text($('battery'), s.battery.toFixed(2) + ' V');
  const st = $('state');
  if (s.outOfRange) { text(st, 'Out of range'); st.className = 'pill bad'; }
  else if (s.suspended) { text(st, 'Suspended'); st.className = 'pill warn'; }
  else { text(st, 'Delivering'); st.className = 'pill ok'; }
  if (s.lastAsked) {
    const ago = Math.max(0, Math.round((new Date(s.now) - new Date(s.lastAsked)) / 1000));
    text($('asked'), 'The phone last asked the pump for something ' + ago + ' s ago.');
  } else text($('asked'), 'The phone has not asked the pump for anything yet.');

  for (const b of document.querySelectorAll('#silence button')) {
    b.className = b.dataset.mode === s.silence ? (s.silence === 'none' ? 'active' : 'active bad') : '';
  }
  text($('silenceMeans'), 'Now: ' + s.silenceMeans + '.');

  $('inRange').className = s.outOfRange ? '' : 'active';
  $('outRange').className = s.outOfRange && !s.outageEnds ? 'active bad' : '';
  $('outFor').className = s.outOfRange && s.outageEnds ? 'active bad' : '';
  let note = s.unheard ? s.unheard + ' packets have gone unheard. ' : '';
  if (s.outageEnds) note = 'Back in range at ' + time(s.outageEnds) + '. ' + note;
  text($('rangeNote'), note);

  text($('suspend'), s.suspended ? 'Resume at the pump' : 'Suspend at the pump');
  $('suspend').dataset.next = s.suspended ? '0' : '1';
  text($('screen'), 'On the screen: ' + s.screen + '.' + (s.message ? ' A message waits to be cleared.' : ''));
  text($('empty'), s.emptyReservoir ? 'Clear the alarm' : 'Empty reservoir alarm');
  $('empty').dataset.next = s.emptyReservoir ? '0' : '1';

  if (!filled) {
    $('modelSel').replaceChildren(...s.models.map(m => { const o = document.createElement('option'); o.textContent = m; return o; }));
    $('modelSel').value = s.model; $('resIn').value = s.reservoir; $('batIn').value = s.battery;
    filled = true;
  }
  rows($('boluses'), s.delivered.slice().reverse(), b => [time(b.at), b.units.toFixed(2)]);
  if (!s.delivered.length) rows($('boluses'), [0], () => ['None yet', '']);
  rows($('events'), s.events.slice().reverse(), e => [time(e.at), e.text]);
}

async function send(path, body) {
  text($('err'), '');
  try {
    const r = await fetch(path, { method: 'POST', body: JSON.stringify(body) });
    if (!r.ok) { text($('err'), (await r.text()).trim()); return; }
    show(await r.json());
  } catch (e) { text($('err'), 'The simulator did not answer.'); }
}
async function poll() {
  try { const r = await fetch('/status'); if (r.ok) show(await r.json()); } catch (e) {}
}

for (const b of document.querySelectorAll('#silence button')) b.onclick = () => send('/silence', { mode: b.dataset.mode });
$('inRange').onclick = () => send('/outage', { on: false });
$('outRange').onclick = () => send('/outage', { on: true });
$('outFor').onclick = () => send('/outage', { seconds: Number($('outMin').value) * 60 });
$('suspend').onclick = () => send('/pump', { suspended: $('suspend').dataset.next === '1' });
$('esc').onclick = () => send('/press', { button: 'esc' });
$('act').onclick = () => send('/press', { button: 'act' });
$('message').onclick = () => send('/pump', { message: true });
$('empty').onclick = () => send('/pump', { emptyReservoir: $('empty').dataset.next === '1' });
$('applyPump').onclick = () => send('/pump', { model: $('modelSel').value, reservoir: Number($('resIn').value), battery: Number($('batIn').value) });
poll(); setInterval(poll, 2000);
</script>
</body>
</html>
`
