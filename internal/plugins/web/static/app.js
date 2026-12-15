// The panel: the voice's preferences, state and conversation, from fsttm-live's web plugin.
import { toggleSwitch, keyMatch } from './vendor/switch.js';

const $ = id => document.getElementById(id);
// the voice's name, as the web plugin's title gives it
const voiceName = document.querySelector('meta[name="voice-name"]')?.content || 'the voice';
const api = async (path, body) => {
  const r = await fetch(path, body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (!r.ok) { const t = await r.text(); let m = t; try { m = JSON.parse(t).error || t; } catch {} throw new Error(m); }
  return r.json();
};
const act = (action, arg = '') => api('/api/do', { action, arg }).catch(e => event_('error: ' + e.message, true));
const setPref = patch => api('/api/prefs', patch).then(showPrefs).catch(e => event_('error: ' + e.message, true));

// ── the voice card: [● mic ⟦switch⟧ ● voice ⟦switch⟧], F9 the mic, Shift+8 the voice ──
const mic = toggleSwitch({ label: 'mic', title: `the microphone: ${voiceName} listens while on (F9)`, onChange: on => setPref({ mic: on }) });
const voice = toggleSwitch({ label: 'voice', title: 'her sound: off shows her replies without playing them (Shift+8)', onChange: on => setPref({ voice: on }) });
$('voicebar').append(mic.el, voice.el);
const typing = t => /^(INPUT|TEXTAREA|SELECT)$/.test(t?.tagName ?? '');
document.addEventListener('keydown', e => {
  if (e.repeat || typing(e.target)) return;
  if (e.key === 'F9') { e.preventDefault(); setPref({ mic: !mic.on }); }
  else if (keyMatch('Shift+8', e)) { e.preventDefault(); setPref({ voice: !voice.on }); }
});

$('talk').onclick = () => act('talk');
$('stop').onclick = () => act('stop');
$('sleep').onclick = () => act('sleep');
$('voice_name').onchange = e => setPref({ voice_name: e.target.value });
$('local').onchange = e => setPref({ local: e.target.value });
$('rhvoice').onchange = e => setPref({ rhvoice: e.target.value });
$('paradee').onchange = e => setPref({ paradee: e.target.value });
$('say').onsubmit = e => {
  e.preventDefault();
  const t = $('text').value.trim();
  if (!t) return;
  $('text').value = '';
  const m = t.match(/^\/note\s+(\S+)\s+(.+)$/);
  if (m) act('note', `${m[1]} ${m[2]}`);
  else if (t.startsWith('/say ')) act('say', t.slice(5));
  else act('type', t);
};

let prefs = {};
function options(sel, values, label = v => v || '(the model\'s)') {
  sel.replaceChildren(...values.map(v => Object.assign(document.createElement('option'), { value: v, textContent: label(v) })));
}
function knob(levels) {
  $('narration').replaceChildren(...levels.map(l => {
    const b = Object.assign(document.createElement('button'), { type: 'button', textContent: l });
    b.setAttribute('role', 'radio');
    b.title = l === 'off' ? 'no notes spoken' : l === 'urgent' ? 'only urgent notes (also when asleep)' : `${l} and above`;
    b.onclick = () => setPref({ narration: l });
    return b;
  }));
}
function showPrefs(p) {
  prefs = p;
  mic.set(p.mic ? 'on' : 'off');
  voice.set(p.voice ? 'on' : 'off');
  $('voice_name').value = p.voice_name;
  $('local').value = p.local;
  $('rhvoice').value = p.rhvoice;
  $('paradee').value = p.paradee;
  $('rhbox').hidden = p.local !== 'rhvoice';
  $('pdbox').hidden = p.local !== 'paradee';
  for (const b of $('narration').children) b.setAttribute('aria-checked', String(b.textContent === p.narration));
}
function showStatus(s) {
  $('att').textContent = s.awake ? 'awake' : 'asleep';
  $('att').className = 'chip' + (s.awake ? ' on' : '');
  $('floor').textContent = s.floor + (s.pending ? ` · ${s.pending} note${s.pending > 1 ? 's' : ''}` : '');
  $('floor').className = 'chip' + (/SYSTEM|BOTHs/.test(s.floor) ? ' sys' : /USER|BOTHu/.test(s.floor) ? ' usr' : '');
  $('mind').textContent = s.mind ? 'session open' : 'session closed';
  $('mind').className = 'chip' + (s.mind ? ' on' : '');
  $('talk').textContent = s.replying ? 'Stop her' : s.awake ? 'Talk' : 'Wake';
  $('talk').classList.toggle('live', s.hearing || s.speaking);
  if (s.hearing && mic.on) mic.ping(400);
}

// ── the conversation ──
const log = $('log');
const atBottom = () => log.scrollHeight - log.scrollTop - log.clientHeight < 40;
function add(el) {
  const stick = atBottom();
  log.append(el);
  while (log.children.length > 300) log.firstChild.remove();
  if (stick) log.scrollTop = log.scrollHeight;
  return el;
}
const msg = (cls, text) => add(Object.assign(document.createElement('div'), { className: 'msg ' + cls, textContent: text }));
function event_(text, err = false) {
  add(Object.assign(document.createElement('div'), { className: 'ev' + (err ? ' err' : ''), textContent: text }));
}
let voiceMsg = null, said = '';
// her words stream one by one: the bubble is painted once per frame, not per word (the Fire 7's
// WebView dropped a quarter of its frames, 2026-11-27)
let saidFrame = 0;
function paintSaid() {
  if (saidFrame) return;
  saidFrame = requestAnimationFrame(() => {
    saidFrame = 0;
    if (!voiceMsg) return;
    const stick = atBottom();
    voiceMsg.textContent = said.trim();
    if (stick) log.scrollTop = log.scrollHeight;
  });
}
const handlers = {
  interim: e => { $('interim').textContent = e.text ? `hearing: ${e.text}` : ''; },
  heard: e => { $('interim').textContent = ''; if (e.tentative && !e.text) return; },
  typed: e => msg('user', e.text),
  turn: e => {
    if (e.note) msg('note', e.text.replace(/^NOTE \((\w+)\): /, 'note ($1): '));
    else if (/^SAY: /.test(e.text)) { /* her own words handed to her voice (a narration): shown as her reply */ }
    else if (!e.typed_shown && e.text.trim()) msg('user', e.text.replace(/^\(You were interrupted[^)]*\)\n/, '')); // empty: only her note (words not made out)
    voiceMsg = null; said = '';
  },
  said: e => { said += e.text; if (!voiceMsg) voiceMsg = msg('voice', ''); paintSaid(); },
  reply_done: e => { cancelAnimationFrame(saidFrame); saidFrame = 0; if (!voiceMsg && e.said) voiceMsg = msg('voice', e.said); else if (voiceMsg) voiceMsg.textContent = e.said || said.trim(); voiceMsg = null; },
  cut: () => { voiceMsg?.classList.add('cut'); voiceMsg = null; },
  echo: e => event_(`her own voice, ignored: “${e.text}”`),
  aside: e => event_(`not for her (no “${voiceName}”, ${Math.round(e.since_spoke_s)} s after she spoke): “${e.text}”`),
  outlasted: e => event_(`said over her: “${e.kept}”`),
  phantom_name: e => event_(`“${e.text}” from ${e.voiced_s.toFixed(2)} s of sound (${e.pitched_s.toFixed(2)} s with a voice's pitch): not someone calling her, ignored`),
  late_echo: e => event_(`her own voice, late: “${e.text}”`),
  kws: e => event_(`local wake word heard: ${e.keyword}${e.held ? ' (sending her the utterance)' : ''}`),
  asleep_local: () => event_('asleep: no name heard, kept on the machine'),
  kws_error: e => event_(`local wake word: ${e.err}`, true),
  vocab_echo: e => event_(`the transcriber's word list, ignored: “${e.text}”`),
  asleep_ignored: e => event_(`asleep, ignored: “${e.text}”`),
  attention: e => event_(e.awake ? 'awake' : 'asleep'),
  barge_in: e => event_(`interrupted (${(e.novel || []).join(' ')})`),
  note_filtered: e => event_(`note (${e.level}) not spoken: ${e.text}`),
  note_queued: e => event_(`note (${e.level}) waiting for the floor`),
  tool: e => event_(`${e.name}(${Object.values(e.args || {}).join(', ')}) → ${e.result?.state ?? e.result?.error ?? JSON.stringify(e.result)}`),
  prefs: e => showPrefs(e.prefs),
  mind_error: e => event_(`voice session: ${e.err}`, true),
  no_reply: () => event_('no reply', true),
  plugin_error: e => event_(`${e.name}: ${e.err}`, true),
};
// a typed line shows as typed; its turn would show it twice
let lastTyped = '';
const typedH = handlers.typed, turnH = handlers.turn;
handlers.typed = e => { lastTyped = e.text; typedH(e); };
handlers.turn = e => { if (e.text === lastTyped) { e.typed_shown = true; lastTyped = ''; } turnH(e); };

async function start() {
  const s = await api('/api/state');
  options($('voice_name'), s.choices.voice_name);
  options($('rhvoice'), s.choices.rhvoice, v => v);
  options($('paradee'), s.choices.paradee, v => v);
  knob(s.choices.narration);
  showPrefs(s.prefs);
  showStatus(s.status);
  const es = new EventSource('/api/events');
  es.addEventListener('status', m => showStatus(JSON.parse(m.data)));
  es.addEventListener('ev', m => { const e = JSON.parse(m.data); handlers[e.ev]?.(e); });
  es.onerror = () => { $('mind').textContent = 'no connection'; $('mind').className = 'chip'; };
  es.onopen = () => api('/api/state').then(s => { showPrefs(s.prefs); showStatus(s.status); });
}
start().catch(e => event_('error: ' + e.message, true));
