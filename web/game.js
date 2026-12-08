// Relay Rumble client. The Pi decides everything; this file sends the
// sticks and draws what the Pi says as a side-view valley, smoothed for
// 60 fps screens. All art is drawn in code: no image files to load.
(() => {
  'use strict';

  const $ = (id) => document.getElementById(id);
  const canvas = $('c');
  const ctx = canvas.getContext('2d');

  const TICK_MS = 1000 / 30;
  const INTERP_TICKS = 2;   // others are drawn ~66 ms in the past, between two known states
  const STICK_R = 60;       // thumb stick radius in CSS px
  const DAY_S = 300;        // one day-night cycle, shared by every phone via the clock
  const WEAPON_NAME = { pistol: 'Pistol', shotgun: 'Shotgun', rapid: 'SMG', sniper: 'Sniper', grenade: 'Grenade' };
  const GUN_LEN = { pistol: 18, shotgun: 28, rapid: 27, sniper: 36 };
  const STREAK = { 2: 'DOUBLE KILL', 3: 'TRIPLE KILL', 4: 'MULTI KILL', 5: 'RAMPAGE', 7: 'UNSTOPPABLE', 10: 'GODLIKE' };
  const SKIN = ['#f1c27d', '#e0ac69', '#c68642', '#8d5524', '#ffdbac'];
  const PICK_GLOW = { health: '120,255,140', shotgun: '255,190,90', rapid: '255,190,90', sniper: '255,190,90', nades: '190,255,120' };

  let W = 0, H = 0, DPR = 1;
  let user = null, world = null, meId = null, ws = null, playing = false;
  let snaps = [];                       // recent snapshots, oldest first
  const input = { mx: 0, my: 0, ax: 1, ay: 0, fire: false, dash: false, nade: false };
  let lastSend = 0, lastSentJSON = '';
  const sticks = new Map();             // touch id -> { kind, ox, oy, x, y }
  const keys = new Set();
  let mouse = null;                     // { x, y, down } on laptops
  const fx = { shake: 0, hurt: 0, hits: [], lastHp: 100, deadBy: '', cam: { x: 1200, y: 800 }, zoom: 1, flashes: [], lights: [], lightning: 0 };
  const parts = [];                     // particles
  const anim = new Map();               // player id -> walk phase, facing, smoothed speed, muzzle
  const shotAt = new Map();             // player id -> when they last fired, so they face their target while shooting
  let alivePrev = new Map();
  let terrain = null, surfaces = [], fireflies = [];
  let audio = null, noiseBuf = null, jetGain = null, soundOn = true, wakeLock = null;
  let lastFrame = 0, mmTop = 90;

  // ---------- helpers ----------
  const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
  const mix = (a, b, t) => a + (b - a) * t;
  const mixRGB = (a, b, t) => 'rgb(' + a.map((v, i) => Math.round(mix(v, b[i], t))).join(',') + ')';
  const hash = (n) => { const s = Math.sin(n * 127.1 + 311.7) * 43758.5453; return s - Math.floor(s); };
  function seeded(seed) { // mulberry32: the same valley on every phone
    let a = seed >>> 0;
    return () => {
      a = (a + 0x6d2b79f5) >>> 0;
      let t = a;
      t = Math.imul(t ^ (t >>> 15), t | 1);
      t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
  }
  function rr(c, x, y, w, h, r) {
    c.beginPath();
    if (c.roundRect) c.roundRect(x, y, w, h, r); else c.rect(x, y, w, h);
  }

  // ---------- sizing ----------
  // A phone held upright plays sideways: the stage is turned 90° so the game is
  // landscape even when the phone won't rotate the page (iPhone, rotation lock).
  // Hold it with the top of the phone to the left. W and H are the stage's size.
  let turned = false;
  function resize() {
    DPR = Math.min(window.devicePixelRatio || 1, 2);
    const vw = window.innerWidth, vh = window.innerHeight;
    turned = playing && vh > vw && matchMedia('(pointer: coarse)').matches;
    W = turned ? vh : vw;
    H = turned ? vw : vh;
    const st = $('stage').style;
    st.cssText = turned ? `inset:auto;top:0;left:0;width:${W}px;height:${H}px;transform-origin:0 0;transform:translateX(${vw}px) rotate(90deg)` : '';
    canvas.width = Math.round(W * DPR);
    canvas.height = Math.round(H * DPR);
    layoutMinimap();
  }
  // screen point -> stage point (undoes the 90° turn)
  const toStage = (x, y) => (turned ? { x: y, y: H - x } : { x, y });
  function layoutMinimap() {
    const hud = $('hud'), el = hud.firstElementChild;
    if (el && el.offsetParent) mmTop = parseFloat(getComputedStyle(hud).top) + el.offsetTop + el.offsetHeight + 8; // stage units, not screen: works turned too
  }
  window.addEventListener('resize', resize);
  resize();

  // ---------- identity: same user as the chat ----------
  async function api(method, path, body) {
    const r = await fetch(path, { method, headers: { 'Content-Type': 'application/json' }, body: body ? JSON.stringify(body) : undefined });
    if (!r.ok) throw new Error('request failed (' + r.status + ')');
    return r.json();
  }

  async function register() {
    const body = {};
    const id = localStorage.getItem('user_id');
    const name = localStorage.getItem('display_name');
    if (id) body.user_id = id;
    if (name) body.display_name = name;
    user = await api('POST', '/api/register', body);
    localStorage.setItem('user_id', user.user_id);
    localStorage.setItem('display_name', user.display_name);
    $('name').value = user.display_name;
    $('play').disabled = false;
  }

  $('play').addEventListener('click', async () => {
    $('play').disabled = true;
    $('start-error').textContent = '';
    try {
      const name = $('name').value.trim();
      if (name && name !== user.display_name) {
        user = await api('PUT', '/api/profile', { user_id: user.user_id, display_name: name });
        localStorage.setItem('display_name', user.display_name);
      }
    } catch (e) {
      $('start-error').textContent = 'Could not save your name: ' + e.message;
      $('play').disabled = false;
      return;
    }
    startAudio();
    try {
      await document.documentElement.requestFullscreen?.({ navigationUI: 'hide' });
      await screen.orientation?.lock?.('landscape');
    } catch { /* not every phone allows it; resize() turns the stage instead */ }
    try { wakeLock = await navigator.wakeLock?.request('screen'); } catch { /* optional */ }
    $('start').classList.add('hidden');
    $('hud').classList.remove('hidden');
    if (matchMedia('(pointer: coarse)').matches) { $('dash-btn').classList.remove('hidden'); $('nade-btn').classList.remove('hidden'); }
    canvas.style.cursor = 'none';
    document.body.classList.add('playing');
    playing = true;
    resize(); // turns the stage if the phone is still upright
    connect();
  });

  $('name').addEventListener('keydown', (e) => { if (e.key === 'Enter') $('play').click(); });

  // ---------- network ----------
  function connect() {
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    ws = new WebSocket(proto + '//' + location.host + '/game/ws?user_id=' + encodeURIComponent(user.user_id));
    ws.onmessage = (e) => {
      const m = JSON.parse(e.data);
      if (m.t === 'hello') {
        world = m;
        meId = m.id;
        snaps = [];
        if (!terrain) buildTerrain();
      } else if (m.t === 's') {
        onSnapshot(m);
      }
    };
    ws.onclose = (e) => {
      if (e.code === 1013) banner('The arena is full. Retrying…', '', 3000);
      if (playing) setTimeout(connect, 1500);
    };
  }

  function sendInput(now) {
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    const r = (v) => Math.round(v * 100) / 100;
    const json = JSON.stringify({ mx: r(input.mx), my: r(input.my), ax: r(input.ax), ay: r(input.ay), fire: input.fire, dash: input.dash, nade: input.nade });
    // changes go out at most 30x/s; an unchanged state is repeated every 100 ms as a heartbeat
    if ((json !== lastSentJSON && now - lastSend >= TICK_MS) || now - lastSend >= 100) {
      ws.send(json);
      lastSend = now;
      lastSentJSON = json;
      input.dash = false;
      input.nade = false;
    }
  }

  // ---------- snapshots and events ----------
  function onSnapshot(s) {
    s.at = performance.now();
    snaps.push(s);
    if (snaps.length > 30) snaps.shift();
    const me = s.p.find((p) => p.id === meId);
    for (const e of s.e || []) onEvent(e, me, s);
    const seen = new Map();
    let shots = 0;
    for (const p of s.p) {
      if (alivePrev.get(p.id) && !p.al) deathBurst(p);
      if (p.f && p.al) { shotFx(p, shots++ < 4); shotAt.set(p.id, s.at); }
      seen.set(p.id, p.al);
    }
    alivePrev = seen;
    if (me) {
      if (me.al && me.hp < fx.lastHp) {
        fx.hurt = 1;
        fx.shake = Math.max(fx.shake, 6);
        sfx.hurt();
        vibrate(35);
      }
      fx.lastHp = me.hp;
    }
    updateHud(s, me);
  }

  function onEvent(e, me, s) {
    const myName = me ? me.n : '';
    switch (e.k) {
      case 'kill': {
        addFeed(e, e.a === myName || e.v === myName);
        if (e.a === myName && e.a !== e.v) {
          sfx.kill();
          vibrate([20, 30, 20]);
          const word = STREAK[e.n] || (e.n > 10 && e.n % 5 === 0 ? e.n + ' STREAK' : '');
          if (word) shout(word);
        }
        if (e.v === myName) {
          fx.deadBy = e.a === e.v ? 'your own grenade' : e.a;
          fx.shake = 14;
          sfx.death();
          vibrate(160);
        }
        break;
      }
      case 'hit': {
        const v = s.p.find((p) => p.id === e.v);
        if (v) {
          for (let i = 0; i < 6; i++) {
            const a = Math.random() * Math.PI * 2;
            spawn({ x: v.x, y: v.y - 4, vx: Math.cos(a) * 120, vy: Math.sin(a) * 120 - 60, g: 700, life: 380, size: 2.4, color: '#b3261e' });
          }
          spawn({ x: v.x, y: v.y - 4, vx: 0, vy: -20, life: 300, size: 6, grow: 30, color: '#e9e3d0', alpha: 0.5 });
        }
        if (e.a === meId) {
          fx.hits.push({ id: e.v, t: performance.now() });
          sfx.hit();
          if (v && e.n) spawn({ text: '-' + e.n, x: v.x + (Math.random() - 0.5) * 16, y: v.y - 34, vx: 0, vy: -60, life: 800, color: e.n >= 50 ? '#ffd560' : '#ffffff' });
        }
        break;
      }
      case 'boom': {
        explosion(e.px, e.py);
        const d = Math.hypot(e.px - fx.cam.x, e.py - fx.cam.y);
        fx.shake = Math.max(fx.shake, 20 * clamp(1 - d / 900, 0, 1));
        sfx.boom(clamp(1 - d / 1600, 0.1, 1));
        break;
      }
      case 'say':
        banner(e.x, 'Pi-AI', 5000);
        break;
      case 'mode':
        banner('Mode: ' + e.x, e.a ? 'Set by ' + e.a : '', 3500);
        break;
      case 'pick': {
        const p = s.p.find((q) => q.id === e.a);
        if (p) for (let i = 0; i < 10; i++) spawn({ x: p.x, y: p.y, vx: (Math.random() - 0.5) * 160, vy: -Math.random() * 160, g: 200, life: 500, size: 2, color: '255,240,160', glow: true });
        if (e.a === meId) sfx.pick();
        break;
      }
    }
  }

  const feedEl = $('feed');
  function addFeed(e, mine) {
    const li = document.createElement('li');
    if (mine) li.className = 'mine';
    const a = document.createElement('b');
    a.textContent = e.a;
    const v = document.createElement('b');
    v.textContent = e.v;
    const w = document.createElement('span');
    w.className = 'w';
    w.textContent = ' [' + (WEAPON_NAME[e.x] || e.x || '?') + '] ';
    li.append(a, w, v);
    feedEl.prepend(li);
    while (feedEl.children.length > 4) feedEl.lastChild.remove();
    setTimeout(() => li.remove(), 4000);
  }

  let bannerTimer = 0;
  function banner(text, by, ms) {
    const el = $('banner');
    el.textContent = '';
    if (by) {
      const b = document.createElement('span');
      b.className = 'by';
      b.textContent = by;
      el.append(b);
    }
    el.append(text);
    el.classList.add('show');
    clearTimeout(bannerTimer);
    bannerTimer = setTimeout(() => el.classList.remove('show'), ms);
  }

  function shout(word) {
    const el = $('shout');
    el.textContent = word;
    el.classList.remove('go');
    void el.offsetWidth; // restart the animation
    el.classList.add('go');
  }

  function fmtTime(sec) {
    sec = Math.max(0, sec);
    return Math.floor(sec / 60) + ':' + String(sec % 60).padStart(2, '0');
  }

  function updateHud(s, me) {
    $('timer').textContent = s.brk ? 'Next ' + fmtTime(s.left) : fmtTime(s.left);
    $('mode').textContent = s.mode;
    const ranked = s.p.slice().sort((a, b) => b.k - a.k || a.d - b.d || a.n.localeCompare(b.n));
    if (me) {
      const fill = $('hp-fill');
      fill.style.width = clamp(me.hp, 0, 100) + '%';
      fill.style.background = me.hp > 50 ? '' : me.hp > 25 ? 'linear-gradient(#ffd560,#d08a10)' : 'linear-gradient(#ff7a7a,#c0262b)';
      $('fuel-fill').style.width = clamp(me.fu, 0, 100) + '%';
      $('weapon').textContent = WEAPON_NAME[me.w] || me.w;
      $('ammo').textContent = me.am > 0 ? me.am + ' rounds' : '∞';
      $('nades').textContent = '●'.repeat(me.gn) + '○'.repeat(Math.max(0, 3 - me.gn));
      $('nade-btn').classList.toggle('cool', me.gn === 0);
      $('kd').textContent = me.k + ' K / ' + me.d + ' D';
      $('rank').textContent = '#' + (ranked.findIndex((p) => p.id === meId) + 1) + ' of ' + s.p.length + (me.s >= 2 ? ' · streak ' + me.s : '');
      $('scope').style.opacity = me.al && me.w === 'sniper' ? '1' : '0';
      const dead = !me.al && !s.brk;
      $('dead').classList.toggle('hidden', !dead);
      if (dead) {
        $('dead-by').textContent = fx.deadBy ? 'by ' + fx.deadBy : '';
        $('dead-timer').textContent = 'BACK IN ' + Math.ceil((me.r || 0) / 30);
      }
    }
    $('board').classList.toggle('hidden', !s.brk);
    if (s.brk) {
      const top = ranked[0];
      $('board-title').textContent = top && top.k > 0 ? top.n + ' wins!' : 'Round over';
      $('board-mode').textContent = 'Mode: ' + s.mode;
      $('board-next').textContent = 'Next round in ' + s.left + ' s';
      const rows = $('board-rows');
      rows.textContent = '';
      ranked.forEach((p, i) => {
        const tr = rows.insertRow();
        if (p.id === meId) tr.className = 'me';
        for (const v of [i + 1, p.n, p.k, p.d]) tr.insertCell().textContent = v;
      });
    }
  }

  // ---------- controls ----------
  function updateSticks() {
    let mx = 0, my = 0, aim = null;
    for (const s of sticks.values()) {
      let dx = (s.x - s.ox) / STICK_R, dy = (s.y - s.oy) / STICK_R;
      const len = Math.hypot(dx, dy);
      if (len > 1) {
        // the stick follows a thumb that slides too far, so it never feels stuck
        s.ox = s.x - (dx / len) * STICK_R;
        s.oy = s.y - (dy / len) * STICK_R;
        dx /= len;
        dy /= len;
      }
      if (s.kind === 'move') { mx = dx; my = dy; } else { aim = { dx, dy, len: Math.min(len, 1) }; }
    }
    input.mx = mx;
    input.my = my;
    if (aim && aim.len > 0.25) {
      input.ax = aim.dx / aim.len;
      input.ay = aim.dy / aim.len;
      input.fire = aim.len > 0.3; // twin-stick: aiming is shooting
    } else {
      input.fire = false;
    }
  }

  canvas.addEventListener('touchstart', (e) => {
    e.preventDefault();
    for (const t of e.changedTouches) {
      const { x, y } = toStage(t.clientX, t.clientY);
      const kind = x < W / 2 ? 'move' : 'aim';
      if ([...sticks.values()].some((s) => s.kind === kind)) continue;
      sticks.set(t.identifier, { kind, ox: x, oy: y, x, y });
    }
    updateSticks();
  }, { passive: false });
  canvas.addEventListener('touchmove', (e) => {
    e.preventDefault();
    for (const t of e.changedTouches) {
      const s = sticks.get(t.identifier);
      if (s) ({ x: s.x, y: s.y } = toStage(t.clientX, t.clientY));
    }
    updateSticks();
  }, { passive: false });
  const endTouch = (e) => {
    for (const t of e.changedTouches) sticks.delete(t.identifier);
    updateSticks();
  };
  canvas.addEventListener('touchend', endTouch);
  canvas.addEventListener('touchcancel', endTouch);

  for (const [id, key] of [['dash-btn', 'dash'], ['nade-btn', 'nade']]) {
    $(id).addEventListener('touchstart', (e) => {
      e.preventDefault();
      input[key] = true;
      vibrate(15);
    }, { passive: false });
  }

  // laptops: A/D walk, W or Space fly, mouse aims
  const KEY_X = { KeyA: -1, ArrowLeft: -1, KeyD: 1, ArrowRight: 1 };
  const KEY_Y = { KeyW: -1, ArrowUp: -1, Space: -1, KeyS: 1, ArrowDown: 1 };
  function updateKeys() {
    if (sticks.size) return;
    let x = 0, y = 0;
    for (const k of keys) { x += KEY_X[k] || 0; y += KEY_Y[k] || 0; }
    input.mx = clamp(x, -1, 1);
    input.my = clamp(y, -1, 1);
  }
  window.addEventListener('keydown', (e) => {
    if (!playing || e.target.tagName === 'INPUT') return;
    if (e.code === 'KeyG') input.nade = true;
    if (e.code === 'ShiftLeft' || e.code === 'ShiftRight') input.dash = true;
    if (e.code in KEY_Y || e.code in KEY_X) e.preventDefault();
    keys.add(e.code);
    updateKeys();
  });
  window.addEventListener('keyup', (e) => { keys.delete(e.code); updateKeys(); });
  canvas.addEventListener('mousemove', (e) => { mouse = { ...toStage(e.clientX, e.clientY), down: mouse ? mouse.down : false }; });
  canvas.addEventListener('mousedown', (e) => {
    if (e.button === 0) mouse = { ...toStage(e.clientX, e.clientY), down: true };
    if (e.button === 2) input.nade = true;
  });
  window.addEventListener('mouseup', (e) => { if (mouse && e.button === 0) mouse.down = false; });
  canvas.addEventListener('contextmenu', (e) => e.preventDefault());

  function mouseAim(myScreen) {
    if (!mouse || sticks.size) return;
    const dx = mouse.x - myScreen.x, dy = mouse.y - myScreen.y;
    const l = Math.hypot(dx, dy);
    if (l > 4) { input.ax = dx / l; input.ay = dy / l; }
    input.fire = mouse.down;
  }

  // ---------- sound and haptics ----------
  function startAudio() {
    try {
      audio = audio || new (window.AudioContext || window.webkitAudioContext)();
      audio.resume();
      if (!noiseBuf) {
        noiseBuf = audio.createBuffer(1, audio.sampleRate, audio.sampleRate);
        const d = noiseBuf.getChannelData(0);
        for (let i = 0; i < d.length; i++) d[i] = Math.random() * 2 - 1;
        // jetpack hiss: one looping noise whose volume follows my jet
        const src = audio.createBufferSource();
        src.buffer = noiseBuf;
        src.loop = true;
        const bp = audio.createBiquadFilter();
        bp.type = 'bandpass';
        bp.frequency.value = 650;
        bp.Q.value = 0.7;
        jetGain = audio.createGain();
        jetGain.gain.value = 0;
        src.connect(bp).connect(jetGain).connect(audio.destination);
        src.start();
      }
    } catch { audio = null; }
  }
  function tone(freq, dur, type, vol, to) {
    if (!audio || !soundOn) return;
    const t = audio.currentTime;
    const o = audio.createOscillator();
    const g = audio.createGain();
    o.type = type;
    o.frequency.setValueAtTime(freq, t);
    if (to) o.frequency.exponentialRampToValueAtTime(to, t + dur);
    g.gain.setValueAtTime(vol, t);
    g.gain.exponentialRampToValueAtTime(0.0001, t + dur);
    o.connect(g).connect(audio.destination);
    o.start(t);
    o.stop(t + dur);
  }
  function noise(dur, vol, freq) {
    if (!audio || !soundOn || !noiseBuf) return;
    const t = audio.currentTime;
    const s = audio.createBufferSource();
    s.buffer = noiseBuf;
    const f = audio.createBiquadFilter();
    f.type = 'lowpass';
    f.frequency.setValueAtTime(freq, t);
    const g = audio.createGain();
    g.gain.setValueAtTime(vol, t);
    g.gain.exponentialRampToValueAtTime(0.0001, t + dur);
    s.connect(f).connect(g).connect(audio.destination);
    s.start(t, Math.random() * 0.5);
    s.stop(t + dur);
  }
  const sfx = {
    shot: (w, v) => {
      if (w === 'shotgun') { noise(0.25, 0.22 * v, 1400); tone(110, 0.12, 'square', 0.03 * v, 50); }
      else if (w === 'sniper') { noise(0.35, 0.25 * v, 2600); tone(240, 0.2, 'sawtooth', 0.03 * v, 60); }
      else if (w === 'rapid') noise(0.06, 0.1 * v, 3000);
      else { noise(0.09, 0.14 * v, 2200); tone(420, 0.05, 'square', 0.02 * v, 200); }
    },
    hit: () => tone(1250, 0.05, 'triangle', 0.05),
    hurt: () => tone(170, 0.12, 'sawtooth', 0.05, 90),
    kill: () => { tone(660, 0.08, 'square', 0.04); setTimeout(() => tone(990, 0.12, 'square', 0.04), 80); },
    death: () => tone(320, 0.45, 'sawtooth', 0.05, 60),
    pick: () => tone(880, 0.09, 'sine', 0.06, 1320),
    boom: (v) => { noise(1.1, 0.5 * v, 500); tone(90, 0.6, 'sine', 0.2 * v, 30); },
    thunder: () => noise(2.2, 0.35, 280),
  };
  const vibrate = (p) => { try { navigator.vibrate?.(p); } catch { /* not supported */ } };

  $('sound').addEventListener('click', () => {
    soundOn = !soundOn;
    $('sound').textContent = soundOn ? 'Sound on' : 'Sound off';
    $('sound').setAttribute('aria-pressed', String(soundOn));
  });

  document.addEventListener('visibilitychange', async () => {
    if (document.visibilityState === 'visible' && playing && !wakeLock) {
      try { wakeLock = await navigator.wakeLock?.request('screen'); } catch { /* optional */ }
    }
  });

  // ---------- movement mirror (same rules as internal/game) ----------
  function collide(x, y) {
    const r = world.r;
    for (const w of world.walls) {
      const cx = clamp(x, w.X, w.X + w.W), cy = clamp(y, w.Y, w.Y + w.H);
      const dx = x - cx, dy = y - cy, d = Math.hypot(dx, dy);
      if (d > 0 && d < r) { x = cx + (dx / d) * r; y = cy + (dy / d) * r; }
    }
    return { x: clamp(x, r, world.w - r), y: clamp(y, r, world.h - r) };
  }

  // ---------- particles ----------
  function spawn(p) {
    p.max = p.life;
    parts.push(p);
    if (parts.length > 700) parts.shift();
  }

  function explosion(x, y) {
    const now = performance.now();
    fx.lights.push({ x, y, r: 260, t: now, life: 420, c: '255,170,80' });
    spawn({ ring: true, x, y, life: 320, size: 10, grow: 650, color: '255,240,200' });
    for (let i = 0; i < 22; i++) {
      const a = Math.random() * Math.PI * 2, s = 60 + Math.random() * 260;
      spawn({ x, y, vx: Math.cos(a) * s, vy: Math.sin(a) * s - 60, g: -80, drag: 0.92, life: 350 + Math.random() * 350, size: 8 + Math.random() * 12, grow: 26, color: 'rgb(255,' + (110 + Math.random() * 100 | 0) + ',40)', alpha: 0.85 });
    }
    for (let i = 0; i < 16; i++) {
      const a = Math.random() * Math.PI * 2, s = 30 + Math.random() * 120;
      spawn({ x, y, vx: Math.cos(a) * s, vy: Math.sin(a) * s - 40, g: -40, drag: 0.95, life: 1200 + Math.random() * 1000, size: 14 + Math.random() * 16, grow: 26, color: '#55524c', alpha: 0.55 });
    }
    for (let i = 0; i < 16; i++) {
      const a = -Math.PI * Math.random(), s = 200 + Math.random() * 400;
      spawn({ x, y, vx: Math.cos(a) * s, vy: Math.sin(a) * s, g: 1400, life: 900, size: 2 + Math.random() * 3, color: i % 2 ? '#6b4a2b' : '#4a6b2a', rect: true });
    }
    for (let i = 0; i < 18; i++) {
      const a = Math.random() * Math.PI * 2, s = 250 + Math.random() * 450;
      spawn({ x, y, vx: Math.cos(a) * s, vy: Math.sin(a) * s, g: 900, life: 500, size: 1.8, color: '255,230,140', glow: true });
    }
  }

  function deathBurst(p) {
    for (let i = 0; i < 14; i++) {
      const a = Math.random() * Math.PI * 2, s = 80 + Math.random() * 220;
      spawn({ x: p.x, y: p.y, vx: Math.cos(a) * s, vy: Math.sin(a) * s - 120, g: 1100, life: 900, size: 2 + Math.random() * 3, color: i % 3 ? '#9e1b16' : 'hsl(' + p.h + ' 38% 40%)', rect: i % 3 === 0 });
    }
    spawn({ helmet: true, x: p.x, y: p.y - 20, vx: (Math.random() - 0.5) * 200, vy: -380, g: 1200, spin: (Math.random() - 0.5) * 18, life: 1300, size: 8, color: 'hsl(' + p.h + ' 38% 26%)' });
    for (let i = 0; i < 6; i++) spawn({ x: p.x, y: p.y, vx: (Math.random() - 0.5) * 60, vy: -30 - Math.random() * 40, life: 900, size: 8, grow: 24, color: '#8a8478', alpha: 0.45 });
  }

  function shotFx(p, loud) {
    const st = anim.get(p.id);
    const m = st && st.muzzle ? st.muzzle : { x: p.x, y: p.y - 7 };
    fx.flashes.push({ x: m.x, y: m.y, t: performance.now(), big: p.w === 'shotgun' || p.w === 'sniper', a: p.a });
    const face = Math.cos(p.a) >= 0 ? 1 : -1;
    spawn({ x: p.x + face * 6, y: p.y - 8, vx: -face * (60 + Math.random() * 60), vy: -140 - Math.random() * 60, g: 1000, life: 600, size: 1.6, color: '#d9a83a', rect: true });
    spawn({ x: m.x, y: m.y, vx: Math.cos(p.a) * 40, vy: Math.sin(p.a) * 40 - 10, life: 350, size: 4, grow: 18, color: '#d8d2c4', alpha: 0.35 });
    if (loud) {
      const d = Math.hypot(p.x - fx.cam.x, p.y - fx.cam.y);
      const v = p.id === meId ? 1 : clamp(1 - d / 1400, 0, 0.7);
      if (v > 0.02) sfx.shot(p.w, v);
    }
  }

  function stepParticles(dt) {
    for (let i = parts.length - 1; i >= 0; i--) {
      const p = parts[i];
      p.life -= dt * 1000;
      if (p.life <= 0) { parts.splice(i, 1); continue; }
      if (p.drag) { p.vx *= p.drag; p.vy *= p.drag; }
      p.vy += (p.g || 0) * dt;
      p.x += (p.vx || 0) * dt;
      p.y += (p.vy || 0) * dt;
      p.size += (p.grow || 0) * dt;
      if (p.spin) p.rot = (p.rot || 0) + p.spin * dt;
    }
  }

  // ---------- environment: time of day and weather ----------
  function environment(now) {
    const t = Date.now() / 1000;
    const tod = (t % DAY_S) / DAY_S;                      // 0 sunrise, .25 noon, .5 sunset, .75 midnight
    const sun = Math.sin(tod * Math.PI * 2) + 0.25;       // shifted, so days are longer than nights
    const day = clamp((sun + 0.15) / 0.5, 0, 1);
    const dusk = clamp(1 - Math.abs(sun - 0.05) / 0.35, 0, 1);
    const rain = clamp((Math.sin(t / 97) + Math.sin(t / 41) * 0.5 - 0.75) * 2.5, 0, 1);
    return { t, tod, day, dusk, rain, dark: (1 - day) * 0.6 + rain * 0.15, now };
  }

  const stars = Array.from({ length: 90 }, (_, i) => ({ x: hash(i), y: hash(i + 500) * 0.6, s: 0.6 + hash(i + 900) * 1.4 }));
  const clouds = Array.from({ length: 9 }, (_, i) => ({ x: hash(i + 40) * 3000, y: 0.08 + hash(i + 80) * 0.28, s: 0.6 + hash(i + 120) * 0.9, v: 4 + hash(i + 160) * 8 }));
  const drops = Array.from({ length: 160 }, (_, i) => ({ x: hash(i + 7), y: hash(i + 77), l: 10 + hash(i + 177) * 12, v: 700 + hash(i + 277) * 400 }));

  function drawBackdrop(env, cam, scale) {
    const { day, dusk, rain } = env;
    // sky
    const top = mixRGB([12, 18, 48], [58, 140, 220], day);
    const bot = mixRGB([30, 44, 84], [190, 226, 255], day);
    const g = ctx.createLinearGradient(0, 0, 0, H);
    g.addColorStop(0, top);
    g.addColorStop(0.75, bot);
    g.addColorStop(1, bot);
    ctx.fillStyle = g;
    ctx.fillRect(0, 0, W, H);
    if (dusk > 0) {
      const d = ctx.createLinearGradient(0, H * 0.2, 0, H);
      d.addColorStop(0, 'rgba(255,120,80,0)');
      d.addColorStop(1, 'rgba(255,130,70,' + (dusk * 0.6).toFixed(3) + ')');
      ctx.fillStyle = d;
      ctx.fillRect(0, 0, W, H);
    }
    // stars
    if (day < 0.7) {
      ctx.fillStyle = '#fff';
      for (const s of stars) {
        ctx.globalAlpha = (1 - day / 0.7) * (0.5 + 0.5 * Math.sin(env.now / 600 + s.x * 50));
        ctx.fillRect(s.x * W, s.y * H, s.s, s.s);
      }
      ctx.globalAlpha = 1;
    }
    // sun and moon ride an arc across the sky
    const arc = (k) => ({ x: W / 2 - Math.cos(k * Math.PI * 2) * W * 0.45, y: H * 0.72 - Math.sin(k * Math.PI * 2) * H * 0.62 });
    const sp = arc(env.tod), mp = arc(env.tod + 0.5);
    if (sp.y < H) {
      const sg = ctx.createRadialGradient(sp.x, sp.y, 4, sp.x, sp.y, 90);
      sg.addColorStop(0, 'rgba(255,250,220,1)');
      sg.addColorStop(0.25, 'rgba(255,230,150,0.9)');
      sg.addColorStop(1, 'rgba(255,200,120,0)');
      ctx.fillStyle = sg;
      ctx.fillRect(sp.x - 90, sp.y - 90, 180, 180);
    }
    if (mp.y < H) {
      ctx.fillStyle = 'rgba(240,240,255,0.95)';
      ctx.beginPath(); ctx.arc(mp.x, mp.y, 16, 0, Math.PI * 2); ctx.fill();
      ctx.fillStyle = 'rgba(190,190,210,0.6)';
      ctx.beginPath(); ctx.arc(mp.x - 5, mp.y - 4, 4, 0, Math.PI * 2); ctx.arc(mp.x + 6, mp.y + 5, 3, 0, Math.PI * 2); ctx.fill();
    }
    // clouds drift and take on the sky's colour
    const cloudC = rain > 0.3 ? [120, 124, 134] : [255, 255, 255];
    for (const c of clouds) {
      const x = ((c.x + env.t * c.v - cam.x * 0.05 * scale) % 3000 + 3000) % 3000 - 300;
      if (x > W + 200) continue;
      const y = c.y * H;
      ctx.fillStyle = 'rgba(' + cloudC.map((v) => Math.round(v * (0.45 + day * 0.55))).join(',') + ',' + (0.75 + rain * 0.2) + ')';
      ctx.beginPath();
      for (const [dx, dy, r] of [[0, 0, 26], [28, -10, 32], [60, 0, 26], [30, 8, 24], [-24, 6, 18], [82, 8, 16]]) {
        ctx.moveTo(x + dx * c.s + r * c.s, y + dy * c.s);
        ctx.arc(x + dx * c.s, y + dy * c.s, r * c.s, 0, Math.PI * 2);
      }
      ctx.fill();
    }
    // three ridges with parallax: far peaks, mid hills, near pine forest
    ridge(cam, scale, 0.08, 0.58, 150, [124, 150, 180], 1, 0);
    ridge(cam, scale, 0.18, 0.70, 90, [92, 132, 118], 2, 0);
    ridge(cam, scale, 0.34, 0.82, 55, [58, 104, 62], 3, 1);
  }

  function ridge(cam, scale, f, base, amp, rgb, seed, pines) {
    const ox = cam.x * f * scale, oy = (cam.y - 800) * f * scale * 0.7;
    const at = (u) => H * base - oy - amp * (Math.sin(u * 0.0021 + seed) * 0.55 + Math.sin(u * 0.0057 + seed * 2) * 0.3 + Math.sin(u * 0.013 + seed * 3) * 0.15);
    ctx.fillStyle = 'rgb(' + rgb.join(',') + ')';
    ctx.beginPath();
    ctx.moveTo(0, H);
    for (let x = 0; x <= W + 8; x += 8) ctx.lineTo(x, at(x + ox));
    ctx.lineTo(W, H);
    ctx.fill();
    if (pines) {
      ctx.fillStyle = 'rgb(' + rgb.map((v) => v * 0.78 | 0).join(',') + ')';
      ctx.beginPath();
      const step = 26;
      for (let u = Math.floor(ox / step) * step; u < ox + W + step; u += step) {
        const hgt = 22 + hash(u) * 34;
        if (hash(u + 3) < 0.25) continue;
        const x = u - ox, y = at(u) + 6;
        ctx.moveTo(x, y - hgt);
        ctx.lineTo(x + hgt * 0.28, y);
        ctx.lineTo(x - hgt * 0.28, y);
      }
      ctx.fill();
    }
    // haze at the foot of each ridge
    const hz = ctx.createLinearGradient(0, H * base - oy - amp * 0.3, 0, H);
    hz.addColorStop(0, 'rgba(220,235,245,0)');
    hz.addColorStop(1, 'rgba(220,235,245,0.18)');
    ctx.fillStyle = hz;
    ctx.fillRect(0, H * base - oy - amp, W, H);
  }

  // ---------- the valley: drawn once into an offscreen canvas ----------
  function buildTerrain() {
    terrain = document.createElement('canvas');
    terrain.width = world.w;
    terrain.height = world.h;
    const c = terrain.getContext('2d');
    const rnd = seeded(20251208);
    surfaces = world.walls.map((w) => ({ x0: w.X, x1: w.X + w.W, y: w.Y }));
    fireflies = Array.from({ length: 36 }, () => ({ x: rnd() * world.w, y: 860 + rnd() * 220, ph: rnd() * 100 }));

    // trees stand behind everything, rooted on the big ground pieces
    for (const w of world.walls) {
      if (w.H < 60 || w.W < 300) continue;
      for (let x = w.X + 30 + rnd() * 60; x < w.X + w.W - 30; x += 110 + rnd() * 160) {
        if (rnd() < 0.5) pine(c, x, w.Y + 4, 150 + rnd() * 110, rnd);
        else oak(c, x, w.Y + 4, 130 + rnd() * 90, rnd);
      }
    }
    // the hanging ledges get a tree or two of their own
    for (const w of world.walls) if (w.H < 60 && w.W >= 300) pine(c, w.X + w.W * (0.2 + rnd() * 0.6), w.Y + 2, 90 + rnd() * 40, rnd);

    for (const w of world.walls) {
      if (w.H >= 60 && w.W < 120) boulder(c, w, rnd);
      else if (w.H >= 60) ground(c, w, rnd);
      else ledge(c, w, rnd);
    }
    // bushes and flowers sit on top of the grass
    for (const w of world.walls) {
      for (let x = w.X + 20; x < w.X + w.W - 20; x += 60 + rnd() * 140) if (rnd() < 0.55) bush(c, x, w.Y + 2, 10 + rnd() * 10, rnd);
    }
  }

  function grassCap(c, x0, x1, y, rnd) {
    c.beginPath();
    c.moveTo(x0, y + 2);
    for (let x = x0; x <= x1; x += 6) c.lineTo(x, y - 1 - rnd() * 2.5);
    c.lineTo(x1, y + 2);
    for (let x = x1; x >= x0; x -= 5) c.lineTo(x, y + 7 + rnd() * 6);
    c.closePath();
    const g = c.createLinearGradient(0, y - 4, 0, y + 12);
    g.addColorStop(0, '#7cc444');
    g.addColorStop(1, '#3f7d24');
    c.fillStyle = g;
    c.fill();
    c.lineCap = 'round';
    for (let x = x0 + 1; x < x1 - 1; x += 2.5) {
      c.strokeStyle = ['#5ea333', '#73b83f', '#4c8a2b', '#8ad14d'][rnd() * 4 | 0];
      c.lineWidth = 1.3;
      c.beginPath();
      c.moveTo(x, y + 1);
      c.lineTo(x + (rnd() - 0.5) * 5, y - 3 - rnd() * 8);
      c.stroke();
    }
    for (let x = x0 + 8; x < x1 - 8; x += 18 + rnd() * 40) {
      if (rnd() < 0.5) continue;
      const fy = y - 4 - rnd() * 6;
      c.strokeStyle = '#4c8a2b';
      c.lineWidth = 1;
      c.beginPath(); c.moveTo(x, y); c.lineTo(x, fy); c.stroke();
      c.fillStyle = ['#ffd23f', '#ff6b6b', '#ffffff', '#c77dff', '#ff9f1c'][rnd() * 5 | 0];
      c.beginPath(); c.arc(x, fy, 2.2, 0, Math.PI * 2); c.fill();
    }
  }

  function ground(c, w, rnd) {
    const g = c.createLinearGradient(0, w.Y, 0, w.Y + w.H);
    g.addColorStop(0, '#8a5a32');
    g.addColorStop(1, '#4a2f1b');
    c.fillStyle = g;
    c.beginPath();
    c.moveTo(w.X, w.Y + 3);
    c.lineTo(w.X + w.W, w.Y + 3);
    c.lineTo(w.X + w.W, w.Y + w.H);
    c.lineTo(w.X, w.Y + w.H);
    c.closePath();
    c.fill();
    c.save();
    c.clip();
    // soil layers
    for (let i = 1; i < 4; i++) {
      c.strokeStyle = 'rgba(40,24,12,0.25)';
      c.lineWidth = 3;
      c.beginPath();
      const yy = w.Y + (w.H * i) / 4;
      for (let x = w.X; x <= w.X + w.W; x += 20) c.lineTo(x, yy + Math.sin(x * 0.03 + i) * 4);
      c.stroke();
    }
    // pebbles and buried stones
    const n = (w.W * w.H) / 900;
    for (let i = 0; i < n; i++) {
      const x = w.X + rnd() * w.W, y = w.Y + 12 + rnd() * (w.H - 12), r = 2 + rnd() * (rnd() < 0.1 ? 9 : 4);
      c.fillStyle = ['#7d7466', '#9a9184', '#5f574c'][rnd() * 3 | 0];
      c.beginPath(); c.ellipse(x, y, r * 1.3, r, rnd() * 3, 0, Math.PI * 2); c.fill();
      c.fillStyle = 'rgba(255,255,255,0.15)';
      c.beginPath(); c.ellipse(x - r * 0.3, y - r * 0.3, r * 0.5, r * 0.3, 0, 0, Math.PI * 2); c.fill();
    }
    // roots
    c.strokeStyle = 'rgba(60,36,18,0.6)';
    c.lineWidth = 1.5;
    for (let x = w.X + 20; x < w.X + w.W; x += 50 + rnd() * 80) {
      c.beginPath();
      c.moveTo(x, w.Y + 8);
      c.quadraticCurveTo(x + (rnd() - 0.5) * 30, w.Y + 20, x + (rnd() - 0.5) * 40, w.Y + 26 + rnd() * 16);
      c.stroke();
    }
    c.restore();
    grassCap(c, w.X, w.X + w.W, w.Y, rnd);
  }

  function ledge(c, w, rnd) {
    // rocky underside hangs below the solid part: purely decoration
    c.beginPath();
    c.moveTo(w.X - 4, w.Y + 2);
    c.lineTo(w.X + w.W + 4, w.Y + 2);
    const pts = [];
    for (let x = w.X + w.W + 4; x >= w.X - 4; x -= 14) {
      const edge = Math.min(x - w.X + 4, w.X + w.W + 4 - x);
      pts.push([x, w.Y + w.H * 0.6 + Math.min(1, edge / 40) * (w.H * 0.4 + rnd() * 22)]);
    }
    for (const [x, y] of pts) c.lineTo(x, y);
    c.closePath();
    const g = c.createLinearGradient(0, w.Y, 0, w.Y + w.H + 22);
    g.addColorStop(0, '#9a958c');
    g.addColorStop(1, '#5a564f');
    c.fillStyle = g;
    c.fill();
    c.strokeStyle = 'rgba(30,28,24,0.35)';
    c.lineWidth = 2;
    c.stroke();
    // cracks
    c.strokeStyle = 'rgba(40,36,30,0.4)';
    c.lineWidth = 1.2;
    for (let x = w.X + 15; x < w.X + w.W - 10; x += 30 + rnd() * 50) {
      c.beginPath();
      c.moveTo(x, w.Y + 10);
      c.lineTo(x + (rnd() - 0.5) * 10, w.Y + 18 + rnd() * 10);
      c.lineTo(x + (rnd() - 0.5) * 16, w.Y + 28 + rnd() * 10);
      c.stroke();
    }
    // moss and vines
    for (const [x, y] of pts) {
      if (rnd() < 0.45) continue;
      c.strokeStyle = rnd() < 0.5 ? '#4f8a2c' : '#3d6e22';
      c.lineWidth = 1.5;
      c.beginPath();
      c.moveTo(x, y - 6);
      const len = 8 + rnd() * 26;
      c.bezierCurveTo(x + 4, y + len * 0.3, x - 4, y + len * 0.6, x + (rnd() - 0.5) * 6, y + len);
      c.stroke();
      c.fillStyle = '#5ea333';
      c.beginPath(); c.arc(x + (rnd() - 0.5) * 6, y + len, 1.8, 0, Math.PI * 2); c.fill();
    }
    grassCap(c, w.X - 3, w.X + w.W + 3, w.Y, rnd);
  }

  function boulder(c, w, rnd) {
    const cx = w.X + w.W / 2, cy = w.Y + w.H / 2 + 6;
    c.beginPath();
    for (let i = 0; i <= 18; i++) {
      const a = (i / 18) * Math.PI * 2;
      const r = 1 + (rnd() - 0.5) * 0.12;
      c.lineTo(cx + Math.cos(a) * (w.W / 2 + 6) * r, cy + Math.sin(a) * (w.H / 2 + 6) * r);
    }
    c.closePath();
    const g = c.createRadialGradient(cx - w.W * 0.2, cy - w.H * 0.3, 4, cx, cy, w.W);
    g.addColorStop(0, '#b8b2a6');
    g.addColorStop(1, '#5d584f');
    c.fillStyle = g;
    c.fill();
    c.strokeStyle = 'rgba(30,28,24,0.4)';
    c.lineWidth = 2;
    c.stroke();
    c.fillStyle = 'rgba(90,150,50,0.85)';
    c.beginPath(); c.ellipse(cx - 4, w.Y + 4, w.W * 0.35, 6, 0, Math.PI, 0); c.fill();
    c.strokeStyle = 'rgba(40,36,30,0.45)';
    c.beginPath(); c.moveTo(cx + 6, w.Y + 14); c.lineTo(cx + 2, w.Y + 30); c.lineTo(cx + 10, w.Y + 44); c.stroke();
  }

  function pine(c, x, y, h, rnd) {
    c.fillStyle = '#5b3a22';
    c.fillRect(x - h * 0.03, y - h * 0.25, h * 0.06, h * 0.25);
    const tiers = 4;
    for (let i = 0; i < tiers; i++) {
      const ty = y - h * 0.18 - i * h * 0.2, half = h * (0.26 - i * 0.045);
      const g = c.createLinearGradient(x - half, 0, x + half, 0);
      g.addColorStop(0, '#1f4d2b');
      g.addColorStop(0.6, '#2f6b3a');
      g.addColorStop(1, '#245433');
      c.fillStyle = g;
      c.beginPath();
      c.moveTo(x, ty - h * 0.3);
      c.lineTo(x + half, ty);
      for (let k = 1; k < 6; k++) c.lineTo(x + half - (k * half * 2) / 6, ty + (k % 2 ? 4 : 0) + rnd() * 2);
      c.lineTo(x - half, ty);
      c.closePath();
      c.fill();
    }
  }

  function oak(c, x, y, h, rnd) {
    c.strokeStyle = '#5b3a22';
    c.lineCap = 'round';
    c.lineWidth = h * 0.08;
    c.beginPath(); c.moveTo(x, y); c.lineTo(x + 2, y - h * 0.55); c.stroke();
    c.lineWidth = h * 0.035;
    c.beginPath(); c.moveTo(x + 1, y - h * 0.35); c.lineTo(x - h * 0.18, y - h * 0.6); c.moveTo(x + 1, y - h * 0.42); c.lineTo(x + h * 0.2, y - h * 0.65); c.stroke();
    const blobs = 9;
    for (let pass = 0; pass < 2; pass++) {
      for (let i = 0; i < blobs; i++) {
        const a = (i / blobs) * Math.PI * 2;
        const bx = x + Math.cos(a) * h * 0.22 + (rnd() - 0.5) * 10;
        const by = y - h * 0.68 + Math.sin(a) * h * 0.14 + (rnd() - 0.5) * 10;
        const r = h * (0.14 + rnd() * 0.06) * (pass ? 0.7 : 1);
        c.fillStyle = pass ? 'rgba(120,180,70,0.55)' : ['#2f6b2a', '#3a7d30', '#2a5e26'][i % 3];
        c.beginPath(); c.arc(bx - (pass ? 4 : 0), by - (pass ? 5 : 0), r, 0, Math.PI * 2); c.fill();
      }
    }
  }

  function bush(c, x, y, r, rnd) {
    for (let i = 0; i < 5; i++) {
      c.fillStyle = ['#356e26', '#4a8a2e', '#3d7a2a'][i % 3];
      c.beginPath(); c.arc(x + (i - 2) * r * 0.6, y - r * 0.5 - rnd() * r * 0.4, r * (0.6 + rnd() * 0.3), 0, Math.PI * 2); c.fill();
    }
    if (rnd() < 0.4) {
      c.fillStyle = '#d6303a';
      for (let i = 0; i < 4; i++) { c.beginPath(); c.arc(x + (rnd() - 0.5) * r * 2, y - r * 0.4 - rnd() * r * 0.6, 1.6, 0, Math.PI * 2); c.fill(); }
    }
  }

  // ---------- characters ----------
  function drawSoldier(p, st) {
    const face = st.face;
    // the gun follows the aim on the side you face; running away from your old aim, it is carried low and forward
    const am = st.shooting || (Math.cos(p.a) >= 0 ? 1 : -1) === face ? Math.atan2(Math.sin(p.a), Math.abs(Math.cos(p.a))) : 0.35;
    const uni = 'hsl(' + p.h + ' 38% 42%)', dark = 'hsl(' + p.h + ' 38% 27%)', skin = SKIN[p.h % SKIN.length];
    ctx.save();
    ctx.translate(p.x, p.y);
    ctx.scale(face, 1);
    ctx.lineCap = 'round';

    // jetpack
    ctx.fillStyle = '#5d636b';
    rr(ctx, -17, -12, 9, 19, 3); ctx.fill();
    ctx.fillStyle = '#9aa3ad';
    rr(ctx, -16, -11, 3, 16, 1.5); ctx.fill();
    ctx.fillStyle = '#d8433a';
    ctx.fillRect(-15, -4, 5, 2);
    ctx.fillStyle = '#33373d';
    ctx.fillRect(-16.5, 7, 8, 3);

    // legs: a walk cycle on the ground, trailing behind in the air
    const speed = clamp(Math.abs(st.vx) / 200, 0, 1);
    const swing = st.ground ? Math.sin(st.phase) * 0.75 * speed : 0;
    const legs = st.ground ? [swing, -swing] : [-0.45, -0.15];
    legs.forEach((ang, i) => {
      const hx = i ? 2 : -2, hy = 5;
      const fx2 = hx + Math.sin(ang) * 13, fy = hy + Math.cos(ang) * 13;
      ctx.strokeStyle = i ? dark : 'hsl(' + p.h + ' 38% 22%)';
      ctx.lineWidth = 5.5;
      ctx.beginPath(); ctx.moveTo(hx, hy); ctx.lineTo(fx2, fy); ctx.stroke();
      ctx.fillStyle = '#2a2522';
      rr(ctx, fx2 - 3, fy - 2, 8, 4.5, 2); ctx.fill();
    });

    // body
    ctx.fillStyle = uni;
    rr(ctx, -9, -14, 16, 21, 5); ctx.fill();
    ctx.fillStyle = dark;
    ctx.fillRect(-9, 3, 16, 3);
    ctx.fillRect(-1, -12, 3, 15);
    ctx.fillStyle = 'rgba(0,0,0,0.18)';
    rr(ctx, 2, -9, 4, 5, 1); ctx.fill();

    // head and face, drawn facing +x (the scale above mirrors it)
    ctx.fillStyle = skin;
    ctx.beginPath(); ctx.arc(1, -21, 7.5, 0, Math.PI * 2); ctx.fill();
    ctx.beginPath(); ctx.arc(8.4, -17.6, 1.6, 0, Math.PI * 2); ctx.fill(); // nose
    if ((performance.now() + p.h * 37) % 3800 < 130) { // blink
      ctx.strokeStyle = '#2a1d17'; ctx.lineWidth = 1.2;
      ctx.beginPath(); ctx.moveTo(4, -18.6); ctx.lineTo(7.4, -18.6); ctx.stroke();
    } else {
      ctx.fillStyle = '#fff';
      ctx.beginPath(); ctx.ellipse(5.7, -18.6, 2.1, 1.8, 0, 0, Math.PI * 2); ctx.fill();
      ctx.fillStyle = '#1e1a17';
      ctx.beginPath(); ctx.arc(6.5, -18.5, 1.1, 0, Math.PI * 2); ctx.fill();
    }
    ctx.strokeStyle = 'rgba(70,30,20,0.85)'; ctx.lineWidth = 1.2;
    ctx.beginPath(); ctx.moveTo(4.4, -15.1); ctx.quadraticCurveTo(6, st.shooting ? -15.6 : -14.5, 7.4, -15.3); ctx.stroke(); // grit teeth when shooting
    // helmet, goggles pushed up on it
    ctx.fillStyle = dark;
    ctx.beginPath(); ctx.arc(0, -22, 9, Math.PI, 0); ctx.lineTo(11, -21); ctx.lineTo(-9, -21); ctx.closePath(); ctx.fill();
    ctx.fillStyle = 'rgba(255,255,255,0.18)';
    ctx.beginPath(); ctx.arc(-2, -26, 3, 0, Math.PI * 2); ctx.fill();
    ctx.fillStyle = '#1d2b33';
    rr(ctx, 1.5, -28, 7.5, 3.6, 1.6); ctx.fill();
    ctx.fillStyle = 'rgba(160,220,255,0.9)';
    ctx.fillRect(6.2, -27.2, 1.8, 1.4);

    // arm and gun follow the aim
    ctx.save();
    ctx.translate(1, -7);
    ctx.rotate(am);
    drawGun(p.w);
    ctx.strokeStyle = uni;
    ctx.lineWidth = 4.5;
    ctx.beginPath(); ctx.moveTo(-1, 0); ctx.lineTo(9, 1); ctx.stroke();
    ctx.fillStyle = skin;
    ctx.beginPath(); ctx.arc(10, 1, 2.6, 0, Math.PI * 2); ctx.fill();
    ctx.restore();

    if (p.sh) {
      ctx.strokeStyle = 'rgba(140,210,255,' + (0.45 + Math.sin(performance.now() / 80) * 0.25) + ')';
      ctx.fillStyle = 'rgba(140,210,255,0.08)';
      ctx.lineWidth = 2;
      ctx.beginPath(); ctx.ellipse(0, -5, 24, 32, 0, 0, Math.PI * 2); ctx.fill(); ctx.stroke();
    }
    ctx.restore();

    const L = GUN_LEN[p.w] || 18;
    st.muzzle = { x: p.x + face * (1 + Math.cos(am) * L), y: p.y - 7 + Math.sin(am) * L };
    st.nozzle = { x: p.x - face * 12.5, y: p.y + 10 };
  }

  function drawGun(w) {
    const metal = '#2b2d31';
    switch (w) {
      case 'shotgun':
        ctx.fillStyle = '#7a4b24'; ctx.fillRect(-3, -2.5, 12, 5);
        ctx.fillStyle = metal; ctx.fillRect(8, -3, 21, 3.5);
        ctx.fillStyle = '#5a3a1c'; ctx.fillRect(15, 0.5, 8, 3);
        break;
      case 'rapid':
        ctx.fillStyle = metal; ctx.fillRect(3, -4, 17, 6.5); ctx.fillRect(20, -2.5, 8, 2.5); ctx.fillRect(-2, -3, 6, 3);
        ctx.fillStyle = '#44484e'; ctx.fillRect(11, 2, 4.5, 8);
        break;
      case 'sniper':
        ctx.fillStyle = '#4a5a3a'; ctx.fillRect(-4, -3, 16, 5.5);
        ctx.fillStyle = metal; ctx.fillRect(11, -2.5, 26, 2.6);
        ctx.fillStyle = '#1b1d20'; ctx.fillRect(9, -7.5, 12, 3.5);
        ctx.fillStyle = 'rgba(140,220,255,0.9)'; ctx.fillRect(20, -7, 1.5, 2.5);
        break;
      default:
        ctx.fillStyle = metal; ctx.fillRect(7, -3.5, 12, 4.5); ctx.fillRect(8, 0, 3.5, 6);
    }
  }

  function drawPickup(k, now) {
    const y = k.y + Math.sin(now / 300 + k.x) * 3;
    ctx.save();
    ctx.translate(k.x, y);
    if (k.t === 'health') {
      ctx.fillStyle = '#f4f4f0';
      rr(ctx, -12, -10, 24, 20, 4); ctx.fill();
      ctx.strokeStyle = '#a9a99f'; ctx.lineWidth = 1.5; ctx.stroke();
      ctx.fillStyle = '#e5484d';
      ctx.fillRect(-2.5, -7, 5, 14); ctx.fillRect(-7, -2.5, 14, 5);
    } else if (k.t === 'nades') {
      ctx.fillStyle = '#5b6b3a';
      rr(ctx, -14, -9, 28, 18, 3); ctx.fill();
      ctx.fillStyle = '#46552c'; ctx.fillRect(-14, -9, 28, 5);
      ctx.fillStyle = '#2f3a1f';
      for (const dx of [-7, 0, 7]) { ctx.beginPath(); ctx.arc(dx, 2, 3.2, 0, Math.PI * 2); ctx.fill(); }
    } else {
      ctx.fillStyle = '#a8743c';
      rr(ctx, -14, -11, 28, 22, 2); ctx.fill();
      ctx.strokeStyle = '#6e4720'; ctx.lineWidth = 2;
      ctx.strokeRect(-12, -9, 24, 18);
      ctx.beginPath(); ctx.moveTo(-12, -9); ctx.lineTo(12, 9); ctx.stroke();
      ctx.fillStyle = 'rgba(25,20,12,0.85)';
      rr(ctx, -9, -5, 18, 10, 2); ctx.fill();
      ctx.fillStyle = '#ffd560';
      ctx.font = '700 8px system-ui, sans-serif';
      ctx.textAlign = 'center';
      ctx.textBaseline = 'middle';
      ctx.fillText({ shotgun: 'SG', rapid: 'SMG', sniper: 'SNP' }[k.t] || '?', 0, 0.5);
    }
    ctx.restore();
  }

  // ---------- rendering ----------
  function sample(now) {
    const last = snaps[snaps.length - 1];
    const renderTick = last.tick + (now - last.at) / TICK_MS - INTERP_TICKS;
    let a = snaps[0], b = last;
    for (let i = snaps.length - 1; i > 0; i--) {
      if (snaps[i - 1].tick <= renderTick) { a = snaps[i - 1]; b = snaps[i]; break; }
    }
    const t = b.tick === a.tick ? 1 : clamp((renderTick - a.tick) / (b.tick - a.tick), 0, 1);
    return { a, b, t, last };
  }

  function lerpAngle(a, b, t) {
    let d = b - a;
    while (d > Math.PI) d -= 2 * Math.PI;
    while (d < -Math.PI) d += 2 * Math.PI;
    return a + d * t;
  }

  function drawWeather(env, dt) {
    if (env.rain > 0.02) {
      ctx.strokeStyle = 'rgba(190,210,235,0.55)';
      ctx.lineWidth = 1.2;
      ctx.beginPath();
      const n = Math.round(drops.length * env.rain);
      for (let i = 0; i < n; i++) {
        const d = drops[i];
        d.y += (d.v * dt) / H;
        d.x += (-120 * dt) / W;
        if (d.y > 1) { d.y -= 1.05; d.x = Math.random(); }
        if (d.x < 0) d.x += 1;
        const x = d.x * W, y = d.y * H;
        ctx.moveTo(x, y);
        ctx.lineTo(x - d.l * 0.18, y + d.l);
      }
      ctx.stroke();
      if (env.rain > 0.6 && Math.random() < dt * 0.07) {
        fx.lightning = 1;
        setTimeout(sfx.thunder, 300 + Math.random() * 900);
      }
    }
    if (fx.lightning > 0.01) {
      ctx.fillStyle = 'rgba(230,240,255,' + (fx.lightning * 0.55).toFixed(3) + ')';
      ctx.fillRect(0, 0, W, H);
      fx.lightning *= 0.86;
    }
    // birds cross the sky on calm days
    if (env.day > 0.6 && env.rain < 0.3) {
      ctx.strokeStyle = 'rgba(30,35,40,0.7)';
      ctx.lineWidth = 1.6;
      ctx.beginPath();
      for (let i = 0; i < 5; i++) {
        const x = ((env.t * (22 + i * 5) + i * 400) % (W + 300)) - 150;
        const y = H * (0.12 + i * 0.035) + Math.sin(env.t + i) * 8;
        const f = Math.sin(env.t * 9 + i * 2) * 4;
        ctx.moveTo(x - 7, y - f); ctx.quadraticCurveTo(x - 3, y - 3, x, y); ctx.quadraticCurveTo(x + 3, y - 3, x + 7, y - f);
      }
      ctx.stroke();
    }
  }

  function frame(now) {
    requestAnimationFrame(frame);
    const dt = Math.min(50, now - (lastFrame || now)) / 1000;
    lastFrame = now;
    const env = environment(now);
    ctx.setTransform(DPR, 0, 0, DPR, 0, 0);

    if (!playing || !world || snaps.length === 0) {
      // the start screen floats over a slow pan across the valley
      const scale = Math.min(W / 900, H / 440);
      drawBackdrop(env, { x: 1200 + Math.sin(now / 9000) * 900, y: 800 }, scale);
      drawWeather(env, dt);
      return;
    }

    const { a, b, t, last } = sample(now);
    const me = last.p.find((p) => p.id === meId);

    // others: between two known states, ~66 ms ago
    const before = new Map(a.p.map((p) => [p.id, p]));
    const players = b.p.filter((p) => p.id !== meId).map((p) => {
      const o = before.get(p.id);
      if (!o || !o.al || Math.hypot(o.x - p.x, o.y - p.y) > 150) return p; // respawned: no slide across the map
      return { ...p, x: o.x + (p.x - o.x) * t, y: o.y + (p.y - o.y) * t, a: lerpAngle(o.a, p.a, t) };
    });

    // me: latest state carried forward along my measured velocity
    let mine = null;
    if (me) {
      const prevSnap = snaps.length > 1 ? snaps[snaps.length - 2] : null;
      const prev = prevSnap && prevSnap.p.find((p) => p.id === meId);
      let vx = 0, vy = 0;
      if (prev && prev.al && me.al && Math.hypot(prev.x - me.x, prev.y - me.y) < 150) {
        const span = Math.max(1, last.tick - prevSnap.tick) * TICK_MS / 1000;
        vx = (me.x - prev.x) / span;
        vy = (me.y - prev.y) / span;
      }
      const ahead = Math.min(now - last.at, 100) / 1000;
      const pos = me.al ? collide(me.x + vx * ahead, me.y + vy * ahead) : me;
      const aiming = Math.hypot(input.ax, input.ay) > 0;
      mine = { ...me, x: pos.x, y: pos.y, a: aiming ? Math.atan2(input.ay, input.ax) : me.a };
      players.push(mine);
    }

    // walk cycles and facing, from how each player moved since the last frame
    for (const p of players) {
      let st = anim.get(p.id);
      if (!st || Math.hypot(st.x - p.x, st.y - p.y) > 150) st = { x: p.x, y: p.y, vx: 0, vy: 0, phase: 0, face: 1 };
      if (dt > 0) {
        st.vx = mix(st.vx, (p.x - st.x) / dt, 0.3);
        st.vy = mix(st.vy, (p.y - st.y) / dt, 0.3);
      }
      st.x = p.x; st.y = p.y;
      // face where you walk or fly; while shooting, face the target (the server keeps the last aim forever, so aim alone froze the facing)
      st.shooting = now - (shotAt.get(p.id) ?? -1e9) < 600 || (p === mine && input.fire);
      if (st.shooting) st.face = Math.cos(p.a) >= 0 ? 1 : -1;
      else if (Math.abs(st.vx) > 25) st.face = st.vx > 0 ? 1 : -1;
      st.ground = !p.j && Math.abs(st.vy) < 40;
      st.phase += Math.abs(st.vx) * dt * 0.07;
      anim.set(p.id, st);
      if (p.al && p.j && st.nozzle && Math.random() < 0.8) {
        spawn({ x: st.nozzle.x, y: st.nozzle.y + 4, vx: (Math.random() - 0.5) * 30, vy: 120 + Math.random() * 80, life: 220, size: 3 + Math.random() * 3, grow: 10, color: '255,' + (150 + Math.random() * 80 | 0) + ',60', glow: true });
        spawn({ x: st.nozzle.x, y: st.nozzle.y + 10, vx: (Math.random() - 0.5) * 40, vy: 60 + Math.random() * 40, g: -60, life: 700, size: 4, grow: 14, color: '#bdb8ae', alpha: 0.3 });
      }
    }

    // bullets: latest position moved forward along their measured velocity
    const prevB = new Map((snaps.length > 1 ? snaps[snaps.length - 2].b : []).map((x) => [x[0], x]));
    const dtTicks = Math.min(now - last.at, 66) / TICK_MS;
    const bullets = last.b.map(([id, x, y]) => {
      const p = prevB.get(id);
      return p ? { x: x + (x - p[1]) * dtTicks, y: y + (y - p[2]) * dtTicks, vx: x - p[1], vy: y - p[2] } : { x, y, vx: 0, vy: 0 };
    });
    const prevG = new Map((snaps.length > 1 ? snaps[snaps.length - 2].g || [] : []).map((x) => [x[0], x]));
    const nades = (last.g || []).map(([id, x, y]) => {
      const p = prevG.get(id);
      return p ? { id, x: x + (x - p[1]) * dtTicks, y: y + (y - p[2]) * dtTicks } : { id, x, y };
    });

    // camera: follows me, leans towards where I aim, never leaves the valley
    const sniper = me && me.al && me.w === 'sniper';
    fx.zoom = mix(fx.zoom, sniper ? 0.72 : 1, 0.08);
    const scale = Math.min(W / 900, H / 440) * fx.zoom;
    if (mine && mine.al) {
      const tx = mine.x + Math.cos(mine.a) * (sniper ? 160 : 60), ty = mine.y + Math.sin(mine.a) * (sniper ? 100 : 40) - 30;
      fx.cam.x = mix(fx.cam.x, tx, 0.14);
      fx.cam.y = mix(fx.cam.y, ty, 0.14);
    }
    const hw = W / 2 / scale, hh = H / 2 / scale;
    const cam = {
      x: hw * 2 >= world.w ? world.w / 2 : clamp(fx.cam.x, hw, world.w - hw),
      y: hh * 2 >= world.h ? world.h / 2 : clamp(fx.cam.y, hh - 300, world.h - hh), // a little sky above the top ledge
    };
    fx.shake *= 0.85;
    fx.hurt *= 0.92;
    $('vignette').style.opacity = fx.hurt.toFixed(3);
    const sx = (Math.random() - 0.5) * fx.shake, sy = (Math.random() - 0.5) * fx.shake;
    const toScreen = (x, y) => ({ x: (x - cam.x) * scale + W / 2 + sx, y: (y - cam.y) * scale + H / 2 + sy });
    const worldT = () => ctx.setTransform(DPR * scale, 0, 0, DPR * scale, DPR * (W / 2 + sx - cam.x * scale), DPR * (H / 2 + sy - cam.y * scale));

    if (mine) mouseAim(toScreen(mine.x, mine.y));
    stepParticles(dt);

    drawBackdrop(env, cam, scale);

    worldT();
    if (terrain) ctx.drawImage(terrain, 0, 0);
    for (const k of last.k) drawPickup(k, now);

    // grenades blink faster as they are about to blow
    for (const n of nades) {
      ctx.fillStyle = '#3f4d26';
      ctx.beginPath(); ctx.arc(n.x, n.y, 5.5, 0, Math.PI * 2); ctx.fill();
      ctx.fillStyle = '#8a8f80'; ctx.fillRect(n.x - 1.5, n.y - 8, 3, 3);
      ctx.fillStyle = Math.floor(now / 120) % 2 ? '#ff3b30' : '#5a1410';
      ctx.beginPath(); ctx.arc(n.x + 2, n.y - 1, 1.6, 0, Math.PI * 2); ctx.fill();
    }

    // aim guide for my own thumb
    if (mine && mine.al && sticks.size && [...sticks.values()].some((s) => s.kind === 'aim')) {
      ctx.strokeStyle = 'rgba(255,255,255,0.3)';
      ctx.lineWidth = 2;
      ctx.setLineDash([8, 10]);
      ctx.beginPath();
      ctx.moveTo(mine.x, mine.y - 7);
      ctx.lineTo(mine.x + Math.cos(mine.a) * (sniper ? 600 : 260), mine.y - 7 + Math.sin(mine.a) * (sniper ? 600 : 260));
      ctx.stroke();
      ctx.setLineDash([]);
    }

    for (const p of players) if (p.al) drawSoldier(p, anim.get(p.id));

    // tracers
    ctx.lineCap = 'round';
    for (const p of bullets) {
      ctx.strokeStyle = 'rgba(255,225,140,0.45)';
      ctx.lineWidth = 2.5;
      ctx.beginPath();
      ctx.moveTo(p.x - p.vx * 0.9, p.y - p.vy * 0.9);
      ctx.lineTo(p.x, p.y);
      ctx.stroke();
      ctx.fillStyle = '#fff6d0';
      ctx.beginPath(); ctx.arc(p.x, p.y, 2.6, 0, Math.PI * 2); ctx.fill();
    }

    // plain particles: smoke, dust, debris, casings
    for (const p of parts) {
      if (p.glow || p.text) continue;
      const k = p.life / p.max;
      if (p.ring) {
        ctx.strokeStyle = 'rgba(' + p.color + ',' + (k * 0.7).toFixed(3) + ')';
        ctx.lineWidth = 4 * k + 1;
        ctx.beginPath(); ctx.arc(p.x, p.y, p.size, 0, Math.PI * 2); ctx.stroke();
        continue;
      }
      ctx.globalAlpha = k * (p.alpha || 1);
      ctx.fillStyle = p.color;
      if (p.helmet) {
        ctx.save(); ctx.translate(p.x, p.y); ctx.rotate(p.rot || 0);
        ctx.beginPath(); ctx.arc(0, 0, p.size, Math.PI, 0); ctx.closePath(); ctx.fill();
        ctx.restore();
      } else if (p.rect) {
        ctx.fillRect(p.x - p.size / 2, p.y - p.size / 2, p.size, p.size);
      } else {
        ctx.beginPath(); ctx.arc(p.x, p.y, p.size, 0, Math.PI * 2); ctx.fill();
      }
    }
    ctx.globalAlpha = 1;

    // living grass in front of everyone's boots, swaying in the wind
    const wind = Math.sin(env.t * 0.7) * 0.6 + env.rain * 0.8;
    ctx.strokeStyle = '#6cb43c';
    ctx.lineWidth = 1.6;
    ctx.beginPath();
    for (const s of surfaces) {
      const x0 = Math.max(s.x0 + 2, cam.x - hw - 10), x1 = Math.min(s.x1 - 2, cam.x + hw + 10);
      for (let x = Math.ceil(x0 / 7) * 7; x < x1; x += 7) {
        const h = 5 + hash(x) * 7;
        const bend = (wind + Math.sin(env.t * 2.4 + x * 0.05) * 0.5) * h * 0.5;
        ctx.moveTo(x, s.y + 1);
        ctx.quadraticCurveTo(x + bend * 0.3, s.y - h * 0.6, x + bend, s.y - h);
      }
    }
    ctx.stroke();

    // night falls over the whole scene...
    ctx.setTransform(DPR, 0, 0, DPR, 0, 0);
    if (env.dark > 0.01) {
      ctx.fillStyle = 'rgba(8,14,40,' + env.dark.toFixed(3) + ')';
      ctx.fillRect(0, 0, W, H);
    }

    // ...and then everything that gives off light is added on top
    worldT();
    ctx.globalCompositeOperation = 'lighter';
    const glow = (x, y, r, rgb, a) => {
      const g = ctx.createRadialGradient(x, y, 0, x, y, r);
      g.addColorStop(0, 'rgba(' + rgb + ',' + a + ')');
      g.addColorStop(1, 'rgba(' + rgb + ',0)');
      ctx.fillStyle = g;
      ctx.fillRect(x - r, y - r, r * 2, r * 2);
    };
    const lum = 0.3 + env.dark; // lights look strong at night, subtle at noon
    fx.flashes = fx.flashes.filter((f) => now - f.t < 70);
    for (const f of fx.flashes) {
      glow(f.x, f.y, f.big ? 60 : 36, '255,210,120', (0.6 * lum).toFixed(3));
      ctx.fillStyle = 'rgba(255,250,220,0.95)';
      ctx.save(); ctx.translate(f.x, f.y); ctx.rotate(f.a);
      ctx.beginPath(); ctx.moveTo(0, -4); ctx.lineTo(f.big ? 22 : 14, 0); ctx.lineTo(0, 4); ctx.fill();
      ctx.restore();
    }
    fx.lights = fx.lights.filter((l) => now - l.t < l.life);
    for (const l of fx.lights) glow(l.x, l.y, l.r, l.c, ((1 - (now - l.t) / l.life) * lum).toFixed(3));
    for (const p of players) {
      const st = anim.get(p.id);
      if (p.al && p.j && st && st.nozzle) glow(st.nozzle.x, st.nozzle.y + 8, 26 + Math.random() * 8, '255,160,60', 0.7);
    }
    for (const p of parts) {
      if (!p.glow) continue;
      const k = p.life / p.max;
      ctx.fillStyle = 'rgba(' + p.color + ',' + (k * Math.min(1, 0.45 + lum)).toFixed(3) + ')';
      ctx.beginPath(); ctx.arc(p.x, p.y, p.size, 0, Math.PI * 2); ctx.fill();
    }
    for (const n of nades) if (Math.floor(now / 120) % 2) glow(n.x + 2, n.y - 1, 14, '255,60,40', 0.6);
    if (env.dark > 0.2) {
      for (const k of last.k) glow(k.x, k.y, 34, PICK_GLOW[k.t] || '255,255,255', (env.dark * 0.5).toFixed(3));
      for (const b2 of bullets) glow(b2.x, b2.y, 14, '255,220,140', 0.5);
      for (const f of fireflies) {
        const x = f.x + Math.sin(env.t * 0.6 + f.ph) * 30, y = f.y + Math.sin(env.t * 0.9 + f.ph * 2) * 16;
        const a2 = (env.dark - 0.2) * (0.5 + 0.5 * Math.sin(env.t * 3 + f.ph * 7));
        if (a2 > 0.02) glow(x, y, 9, '210,255,120', a2.toFixed(3));
      }
    }
    ctx.globalCompositeOperation = 'source-over';
    ctx.setTransform(DPR, 0, 0, DPR, 0, 0);

    drawWeather(env, dt);

    // names and health bars in screen space, so text stays sharp at any zoom
    ctx.textAlign = 'center';
    ctx.textBaseline = 'alphabetic';
    ctx.font = '700 12px "Trebuchet MS", system-ui, sans-serif';
    for (const p of players) {
      if (!p.al) continue;
      const s = toScreen(p.x, p.y);
      const top = s.y - 36 * scale;
      ctx.fillStyle = 'rgba(0,0,0,0.55)';
      ctx.fillText(p.n, s.x + 1, top - 6);
      ctx.fillStyle = p.id === meId ? '#ffd560' : '#ffffff';
      ctx.fillText(p.n, s.x, top - 7);
      ctx.fillStyle = 'rgba(0,0,0,0.55)';
      ctx.fillRect(s.x - 19, top - 3, 38, 5);
      ctx.fillStyle = p.hp > 50 ? '#6cc644' : p.hp > 25 ? '#f2b43c' : '#e5484d';
      ctx.fillRect(s.x - 18, top - 2, 36 * clamp(p.hp, 0, 100) / 100, 3);
    }

    // damage numbers
    ctx.font = '900 15px Impact, "Arial Black", system-ui, sans-serif';
    for (const p of parts) {
      if (!p.text) continue;
      const s = toScreen(p.x, p.y);
      ctx.globalAlpha = clamp(p.life / p.max * 1.5, 0, 1);
      ctx.fillStyle = '#000';
      ctx.fillText(p.text, s.x + 1, s.y + 1);
      ctx.fillStyle = p.color;
      ctx.fillText(p.text, s.x, s.y);
    }
    ctx.globalAlpha = 1;

    // hit markers on the player I just hit
    fx.hits = fx.hits.filter((h) => now - h.t < 220);
    ctx.strokeStyle = '#ffffff';
    ctx.lineWidth = 2.5;
    for (const h of fx.hits) {
      const p = players.find((q) => q.id === h.id);
      if (!p) continue;
      const s = toScreen(p.x, p.y), r = 10, g = 5;
      ctx.beginPath();
      ctx.moveTo(s.x - r, s.y - r); ctx.lineTo(s.x - g, s.y - g);
      ctx.moveTo(s.x + r, s.y - r); ctx.lineTo(s.x + g, s.y - g);
      ctx.moveTo(s.x - r, s.y + r); ctx.lineTo(s.x - g, s.y + g);
      ctx.moveTo(s.x + r, s.y + r); ctx.lineTo(s.x + g, s.y + g);
      ctx.stroke();
    }

    // crosshair for the mouse
    if (mouse && !sticks.size) {
      ctx.strokeStyle = input.fire ? '#ff6b6b' : 'rgba(255,255,255,0.9)';
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.arc(mouse.x, mouse.y, 9, 0, Math.PI * 2);
      for (const [dx, dy] of [[1, 0], [-1, 0], [0, 1], [0, -1]]) { ctx.moveTo(mouse.x + dx * 5, mouse.y + dy * 5); ctx.lineTo(mouse.x + dx * 14, mouse.y + dy * 14); }
      ctx.stroke();
    }

    drawMinimap(players, cam, hw, hh);

    // thumb sticks
    for (const s of sticks.values()) {
      ctx.beginPath();
      ctx.arc(s.ox, s.oy, STICK_R, 0, Math.PI * 2);
      ctx.fillStyle = 'rgba(0,0,0,0.15)';
      ctx.fill();
      ctx.strokeStyle = 'rgba(255,255,255,0.3)';
      ctx.lineWidth = 2;
      ctx.stroke();
      ctx.beginPath();
      ctx.arc(s.ox + clamp((s.x - s.ox) / STICK_R, -1, 1) * STICK_R * 0.6,
              s.oy + clamp((s.y - s.oy) / STICK_R, -1, 1) * STICK_R * 0.6, 26, 0, Math.PI * 2);
      ctx.fillStyle = s.kind === 'aim' && input.fire ? 'rgba(229,72,77,0.5)' : s.kind === 'move' && me && me.j ? 'rgba(76,180,240,0.5)' : 'rgba(255,255,255,0.3)';
      ctx.fill();
    }

    if (jetGain && audio) jetGain.gain.setTargetAtTime(soundOn && me && me.al && me.j ? 0.07 : 0, audio.currentTime, 0.05);
    sendInput(now);
  }

  function drawMinimap(players, cam, hw, hh) {
    const w = 150, h = (w * world.h) / world.w, x0 = 10, y0 = mmTop, k = w / world.w;
    ctx.fillStyle = 'rgba(18,24,16,0.55)';
    rr(ctx, x0 - 4, y0 - 4, w + 8, h + 8, 8); ctx.fill();
    ctx.fillStyle = 'rgba(200,190,150,0.65)';
    for (const r of world.walls) ctx.fillRect(x0 + r.X * k, y0 + r.Y * k, Math.max(1, r.W * k), Math.max(1, r.H * k));
    ctx.strokeStyle = 'rgba(255,255,255,0.5)';
    ctx.lineWidth = 1;
    ctx.strokeRect(x0 + (cam.x - hw) * k, y0 + (cam.y - hh) * k, hw * 2 * k, hh * 2 * k);
    for (const p of players) {
      if (!p.al) continue;
      ctx.fillStyle = p.id === meId ? '#ffd560' : 'hsl(' + p.h + ' 70% 60%)';
      ctx.beginPath(); ctx.arc(x0 + p.x * k, y0 + p.y * k, p.id === meId ? 3 : 2.2, 0, Math.PI * 2); ctx.fill();
    }
  }

  requestAnimationFrame(frame);
  register().catch((e) => { $('start-error').textContent = 'Cannot reach the Pi: ' + e.message; });
})();
