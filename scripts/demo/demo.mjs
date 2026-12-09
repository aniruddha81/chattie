// Clicks through every page and control of Chattie in a visible Chrome window
// and checks each one: chat, profile, rooms, DMs, the command menu, all light
// commands and buttons, Pi-AI (lights, moods, game modes), the guide, the
// phone layout, and a full game round against bot players.
//
//   cd scripts/demo && npm install
//   node demo.mjs [url] [--bots N] [--fast] [--full-round]
//
// url defaults to the Pi's hotspot address. A second user, a phone and the
// bots run in a hidden browser, so a screen recording shows one window.
// Exit code 1 if any check fails; "⚠" marks things that depend on luck
// (being knocked out, a kill happening) and do not fail the run.
import { chromium, devices } from 'playwright-core';

const args = process.argv.slice(2);
const flag = (name, def) => { const i = args.indexOf(name); return i < 0 ? def : Number(args[i + 1]); };
const URL = (args.find((a) => /^https?:/.test(a)) || 'http://10.42.0.1:8080').replace(/\/$/, '');
const BOTS = flag('--bots', 3);
const FAST = args.includes('--fast');
const PAUSE = FAST ? 200 : 2500; // time to look at each result when recording
const TYPE = FAST ? 0 : 120; // ms per typed key, slow enough to read along
const READ = FAST ? 0 : 4_000; // time to read each Pi-AI answer
const AI_WAIT = 90_000; // Pi-AI answers in ~5 s, but its first answer after boot is slower
const FULL_ROUND = args.includes('--full-round'); // also wait for a round to end (up to 3 minutes)
const ROUND_WAIT = 200_000;
const CLIP = FAST ? 3_000 : 8_000; // play time per game mode
const COLORS = ['red', 'green', 'blue', 'yellow'];

const results = [];
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
let section = '';

// Before each step a title card names it in the middle of the screen for
// whoever watches the recording, then goes away so it never hides the action.
const CARD = FAST ? 0 : 2_200;
async function caption(text) {
  if (!CARD) return;
  const shown = await page.evaluate(([part, step]) => {
    if (!document.body) return false;
    const el = document.createElement('div');
    el.id = 'demo-caption';
    el.style.cssText = 'position:fixed;inset:0;z-index:99999;display:grid;place-items:center;pointer-events:none;background:rgba(0,0,0,.35)';
    const card = el.appendChild(document.createElement('div'));
    card.style.cssText = 'max-width:80vw;padding:18px 30px;border-radius:14px;background:rgba(15,15,20,.92);color:#fff;' +
      'text-align:center;font:600 26px/1.35 system-ui,sans-serif;box-shadow:0 10px 30px rgba(0,0,0,.4)';
    const top = card.appendChild(document.createElement('div'));
    top.style.cssText = 'font-size:15px;font-weight:500;opacity:.7;margin-bottom:4px';
    top.textContent = part;
    card.appendChild(document.createElement('div')).textContent = step;
    document.body.appendChild(el);
    return true;
  }, [section, text]).catch(() => false); // the page may be mid-navigation
  if (!shown) return;
  await wait(CARD);
  await page.evaluate(() => document.getElementById('demo-caption')?.remove()).catch(() => {});
}

async function run(name, fn, soft) {
  await caption(name);
  const t = Date.now();
  try {
    await fn();
    results.push(['ok', name]);
    console.log(`  ✓ ${name} (${((Date.now() - t) / 1000).toFixed(1)}s)`);
  } catch (e) {
    results.push([soft ? 'warn' : 'fail', `${section}: ${name}`]);
    console.log(`  ${soft ? '⚠' : '✗'} ${name}: ${String(e.message).split('\n')[0]}`);
  }
  await wait(PAUSE);
}
const step = (name, fn) => run(name, fn, false);
const maybe = (name, fn) => run(name, fn, true);
const title = (s) => { section = s; console.log(`\n${s}`); };

// ---------- browsers ----------
const browser = await chromium.launch({ channel: 'chrome', headless: false, slowMo: FAST ? 0 : 150, args: ['--start-maximized'] });
const page = await (await browser.newContext({ viewport: null })).newPage();
const hidden = await chromium.launch({ channel: 'chrome', headless: true });
const friend = await (await hidden.newContext({ viewport: { width: 1200, height: 800 } })).newPage();
const phone = await (await hidden.newContext({ ...devices['Pixel 7'] })).newPage(); // touch screen, held upright

// ---------- helpers ----------
const input = (p = page) => p.locator('#message-input');
async function send(text, p = page) {
  await input(p).click();
  await input(p).pressSequentially(text, { delay: p !== page ? 0 : TYPE }); // visibly typed for the recording
  await input(p).press('Enter');
}
async function lightsAre(want, p = page, timeout = 10_000) {
  await p.waitForFunction((w) => Object.entries(w).every(([n, on]) =>
    document.querySelector(`.light-btn[data-light="${n}"]`)?.getAttribute('aria-pressed') === String(on)), want, { timeout });
}
const all = (on) => Object.fromEntries(COLORS.map((c) => [c, on]));
const only = (c) => Object.fromEntries(COLORS.map((n) => [n, n === c]));
const toast = (text, p = page) => p.locator('#toast:not(.hidden)', { hasText: text }).waitFor({ timeout: 5_000 });
const titleIs = (text, p = page) => p.locator('#current-room-title', { hasText: text }).waitFor({ timeout: 5_000 });
const shows = (sel, text, p = page, timeout = 5_000) => p.locator(sel, { hasText: text }).last().waitFor({ timeout });
const note = (text, p = page) => shows('.msg.system', text, p, AI_WAIT);
async function openChat(p) {
  await p.goto(URL);
  await p.locator('#conn-status.online').waitFor({ timeout: 15_000 });
}

async function askAI(question, check) {
  const before = await page.locator('.msg.ai:not(.typing)').count();
  const notes = await page.locator('.msg.system').count();
  await send('@ai ' + question);
  if (check) await check();
  const r = await page.waitForFunction(([n, s]) => {
    if (document.querySelectorAll('.msg.ai:not(.typing)').length > n) return 'ok';
    const late = [...document.querySelectorAll('.msg.system')].slice(s).map((e) => e.textContent).join(' ');
    return /offline|not enabled/.test(late) && late; // stop waiting when Pi-AI is not running
  }, [before, notes], { timeout: AI_WAIT });
  const v = await r.jsonValue();
  if (v !== 'ok') throw new Error(v.trim());
  await wait(READ);
}

console.log(`Chattie full test on ${URL}`);

// ================= chat page =================
title('Chat page');
await step('Opens and shows Live', async () => {
  await Promise.all([openChat(page), openChat(friend)]);
});

await step('Profile shows a name and a user ID', async () => {
  for (const id of ['#display-name', '#user-id']) if (!(await page.textContent(id)).trim()) throw new Error(id + ' is empty');
});

await step('Rename button changes the display name', async () => {
  page.once('dialog', (d) => d.accept('Demo Host'));
  await page.click('#rename-btn');
  await toast('Name updated');
  await shows('#display-name', 'Demo Host');
});

await step('Rename can be cancelled', async () => {
  page.once('dialog', (d) => d.dismiss());
  await page.click('#rename-btn');
  await wait(300);
  await shows('#display-name', 'Demo Host');
});

await step('Clicking the user ID copies it', async () => {
  await page.click('#user-id');
  if (await page.evaluate(() => !!navigator.clipboard)) await toast('User ID copied');
  // over plain http (the Pi's address) browsers hide the clipboard, so the click just does nothing
});

await step('Send a message, and the other user sees it', async () => {
  const text = 'Hello everyone, this is the Chattie demo!';
  await send(text);
  await shows('.msg.own .bubble', text);
  await shows('.msg .bubble', text, friend);
});

await step('The other user replies', async () => {
  await send('Hi! Joining from the second screen.', friend);
  await shows('.msg.other .bubble', 'Joining from the second screen');
});

await step('Messages are still there after reloading the page', async () => {
  await openChat(page);
  await shows('.msg.own .bubble', 'this is the Chattie demo');
});

// ================= command menu =================
title('Command menu');
await step('"/" opens the menu', async () => {
  await input().click();
  await input().pressSequentially('/', { delay: TYPE });
  await page.locator('#suggest:not(.hidden)').waitFor({ timeout: 3_000 });
});

await step('Arrow keys move the selection', async () => {
  const sel = () => page.getAttribute('.suggest-item[aria-selected="true"]', 'id');
  const a = await sel();
  await input().press('ArrowDown');
  const b = await sel();
  await input().press('ArrowUp');
  if (a === b || (await sel()) !== a) throw new Error('selection did not move');
});

await step('Escape closes the menu', async () => {
  await input().focus();
  await input().press('Escape');
  await page.waitForFunction(() => document.getElementById('suggest').classList.contains('hidden'), null, { timeout: 3_000 });
  await input().fill('');
});

await step('Typing "/gre" and Enter runs /green', async () => {
  await send('/all off');
  await lightsAre(all(false));
  await input().pressSequentially('/gre', { delay: TYPE });
  await page.locator('.suggest-item', { hasText: '/green' }).first().waitFor();
  await input().press('Enter');
  await lightsAre({ green: true });
});

await step('Clicking a suggestion runs it', async () => {
  await input().pressSequentially('/gre', { delay: TYPE });
  await page.locator('.suggest-item', { hasText: '/green' }).first().click();
  await lightsAre({ green: false });
});

await step('Picking @ai fills the box with "@ai "', async () => {
  await input().pressSequentially('@', { delay: TYPE });
  await page.locator('.suggest-item', { hasText: '@ai' }).first().click();
  if ((await input().inputValue()) !== '@ai ') throw new Error('input is "' + (await input().inputValue()) + '"');
  await input().fill('');
});

// ================= lights =================
title('Lights');
for (const c of COLORS) {
  await step(`/${c} toggles ${c} on and off`, async () => {
    await send('/' + c);
    await lightsAre({ [c]: true });
    await send('/' + c);
    await lightsAre({ [c]: false });
  });
}

await step('/all turns all on, then all off', async () => {
  await send('/all');
  await lightsAre(all(true));
  await send('/all');
  await lightsAre(all(false));
});

await step('/red on, /red off, /all on, /all off set the lights directly', async () => {
  await send('/red on');
  await lightsAre({ red: true });
  await send('/red on'); // already on: stays on
  await lightsAre({ red: true });
  await send('/red off');
  await lightsAre({ red: false });
  await send('/all on');
  await lightsAre(all(true));
  await send('/all off');
  await lightsAre(all(false));
});

for (const c of COLORS) {
  await step(`${c[0].toUpperCase() + c.slice(1)} button toggles ${c}`, async () => {
    await page.click(`.light-btn[data-light="${c}"]`);
    await lightsAre({ [c]: true });
    await page.click(`.light-btn[data-light="${c}"]`);
    await lightsAre({ [c]: false });
  });
}

await step('The other user sees every light change', async () => {
  await page.click('.light-btn[data-light="blue"]');
  await lightsAre({ blue: true }, friend);
  await page.click('.light-btn[data-light="blue"]');
  await lightsAre({ blue: false }, friend);
});

// ================= rooms =================
title('Rooms and direct messages');
let code = '';
await step('+ creates a room and opens it', async () => {
  await page.click('#create-room-btn');
  await toast('Room created');
  code = (await page.textContent('#toast')).split(':').pop().trim();
  await shows('#current-room-id', code);
  await page.locator('#delete-room-btn:not(.hidden)').waitFor();
  await shows('#room-list li', code);
});

await step('Send a message in the room', async () => {
  await send('Welcome to our private room!');
  await shows('.msg.own .bubble', 'private room');
});

await step('The other user joins with the room code', async () => {
  await friend.fill('#join-room-input', code);
  await friend.click('#join-room-btn');
  await toast('Joined room', friend);
  await shows('#current-room-id', code, friend);
  await shows('.msg .bubble', 'private room', friend);
});

await step('Room messages reach both users', async () => {
  await send('Thanks for the invite!', friend);
  await shows('.msg.other .bubble', 'Thanks for the invite');
});

await step('Clicking the room list switches rooms', async () => {
  await page.locator('#room-list li', { hasText: 'Lobby' }).click();
  await titleIs('Lobby');
  await page.locator('#room-list li', { hasText: code }).click();
  await shows('#current-room-id', code);
});

await step('Delete room can be cancelled', async () => {
  page.once('dialog', (d) => d.dismiss());
  await page.click('#delete-room-btn');
  await wait(300);
  await shows('#current-room-id', code);
});

await step('Delete room removes it for everyone', async () => {
  page.once('dialog', (d) => d.accept());
  await page.click('#delete-room-btn');
  await titleIs('Lobby');
  await titleIs('Lobby', friend).catch(() => { throw new Error('the other member was left inside the deleted room'); });
  for (const p of [page, friend]) {
    if (await p.locator('#room-list li', { hasText: code }).count()) throw new Error('room is still in a room list');
  }
});

await step('Direct message: start a DM with the other user\'s ID', async () => {
  const friendId = (await friend.textContent('#user-id')).trim();
  await page.fill('#dm-input', friendId);
  await page.click('#dm-btn');
  await titleIs('DM with ' + friendId);
});

await step('Direct message reaches only the other user', async () => {
  await send('This is a private message.');
  await titleIs('DM', friend); // the friend was in the lobby, so the DM opens for them
  await shows('.msg .bubble', 'private message', friend);
  await send('Got it, only I can see this.', friend);
  await shows('.msg.other .bubble', 'only I can see this');
  await page.locator('#room-list li', { hasText: 'Lobby' }).click();
  await titleIs('Lobby');
  await friend.locator('#room-list li', { hasText: 'Lobby' }).click();
});

// ================= Pi-AI =================
title('Pi-AI');
await step('"it\'s too dark" turns every light on at once', async () => {
  await askAI("it's too dark in here", () => lightsAre(all(true), page, 5_000));
});

await step('"stop!" leaves only red on', async () => {
  await askAI('stop!', () => lightsAre(only('red'), page, 5_000));
});

await step('"all clear, we are safe" leaves only green on', async () => {
  await askAI('all clear, we are safe', () => lightsAre(only('green'), page, 5_000));
});

await step('"make it blue" lets Pi-AI pick the lights', async () => {
  await askAI('make it blue');
  await lightsAre({ blue: true });
});

await step('Answers a question', async () => {
  await askAI('what is an operating system?');
});

for (const [mood, say] of [['happy', "I'm so happy today"], ['excited', "I'm so excited for the demo"], ['love', "I'm in love with this project"],
  ['calm', 'I feel calm and relaxed'], ['sad', 'I feel sad'], ['lonely', 'I feel lonely'], ['angry', "I'm angry"],
  ['scared', "I'm scared of the exam"], ['sleepy', "I'm so sleepy"], ['bored', "I'm bored"]]) {
  await step(`Mood "${mood}" blinks the ${mood} rhythm`, async () => {
    await askAI(say, () => note(`${mood} rhythm`));
    await wait(FAST ? 0 : 6_000); // let the rhythm be seen
  });
}

await step('"good night" stops the rhythm and turns every light off', async () => {
  await askAI('good night', () => lightsAre(all(false), page, 25_000));
});

// ================= guide =================
title('Guide page');
await step('Guide button opens the guide with all four lists', async () => {
  await page.click('a[href="help.html"]');
  for (const h of ['Light commands', 'Ask Pi-AI', 'Mood blinking', 'Game modes']) await shows('h2', h);
  await page.mouse.wheel(0, 1500);
  await wait(PAUSE);
});

await step('"Back to chat" returns to the chat', async () => {
  await page.click('text=Back to chat');
  await page.locator('#conn-status.online').waitFor({ timeout: 15_000 });
});

// ================= phone =================
title('Phone layout');
await step('Chat opens on a phone', async () => {
  await openChat(phone);
});

await step('Menu button opens the sidebar, tapping outside closes it', async () => {
  await phone.tap('#menu-btn');
  await phone.locator('.sidebar.open').waitFor({ timeout: 3_000 });
  await phone.tap('#sidebar-backdrop', { position: { x: 370, y: 400 } });
  await phone.locator('.sidebar.open').waitFor({ state: 'detached', timeout: 3_000 }).catch(async () => {
    if (await phone.locator('.sidebar.open').count()) throw new Error('sidebar is still open');
  });
});

await step('Light buttons work by touch', async () => {
  await phone.tap('.light-btn[data-light="yellow"]');
  await lightsAre({ yellow: true }, phone);
  await lightsAre({ yellow: true }); // and the laptop sees it
  await phone.tap('.light-btn[data-light="yellow"]');
  await lightsAre({ yellow: false }, phone);
});

// ================= game =================
title('Game');
const bots = [];
let gameOver = false;
async function addBot(i) {
  const bp = await (await hidden.newContext({ viewport: { width: 900, height: 450 } })).newPage();
  await bp.goto(URL + '/game.html');
  await bp.fill('#name', `Bot ${i + 1}`);
  await bp.click('#play');
  bots.push((async () => {
    const keys = ['KeyA', 'KeyD', 'KeyW', 'Space'];
    while (!gameOver) {
      const k = keys[Math.floor(Math.random() * keys.length)];
      await bp.keyboard.down(k);
      await bp.mouse.move(Math.random() * 900, Math.random() * 450);
      await bp.mouse.down();
      await wait(300 + Math.random() * 700);
      await bp.mouse.up();
      await bp.keyboard.up(k);
      if (Math.random() < 0.1) await bp.keyboard.press('KeyG');
    }
  })().catch(() => {}));
}

await step('Play button opens the game', async () => {
  await page.click('a[href="game.html"]');
  await page.locator('#play:not([disabled])').waitFor({ timeout: 10_000 });
  if ((await page.textContent('#start-error')).trim()) throw new Error(await page.textContent('#start-error'));
});

await step('"Back to chat" on the start card returns to the chat', async () => {
  await page.click('#start .back');
  await page.locator('#conn-status.online').waitFor({ timeout: 15_000 });
  await page.click('a[href="game.html"]');
  await page.locator('#play:not([disabled])').waitFor({ timeout: 10_000 });
});

await step(`Join the arena${BOTS ? ` with ${BOTS} bot players` : ''}`, async () => {
  for (let i = 0; i < BOTS; i++) await addBot(i);
  await page.fill('#name', 'Demo Host');
  await page.click('#play');
  await page.locator('#start').waitFor({ state: 'hidden', timeout: 10_000 });
  await page.locator('#hud:not(.hidden)').waitFor();
});

await step('HUD shows the mode, health, fuel, score and timer', async () => {
  for (const id of ['#mode', '#hp-fill', '#fuel-fill', '#kd', '#timer']) await page.locator(id).waitFor();
});

await step('Sound button turns sound off and on', async () => {
  await page.click('#sound');
  await shows('#sound', 'Sound off');
  await page.click('#sound');
  await shows('#sound', 'Sound on');
});

let size = page.viewportSize() || await page.evaluate(() => ({ width: innerWidth, height: innerHeight }));
const seen = { feed: false, dead: false };
async function playFor(ms, until) {
  const end = Date.now() + ms;
  while (Date.now() < end && !(until && await until())) {
    seen.feed ||= (await page.locator('#feed li').count()) > 0;
    seen.dead ||= await page.locator('#dead:not(.hidden)').isVisible();
    const k = ['KeyA', 'KeyD', 'KeyW', 'Space'][Math.floor(Math.random() * 4)];
    await page.keyboard.down(k);
    await page.mouse.move(size.width * (0.2 + Math.random() * 0.6), size.height * (0.2 + Math.random() * 0.6));
    await page.mouse.down();
    await wait(500);
    await page.mouse.up();
    await page.keyboard.up(k);
    const r = Math.random();
    if (r < 0.15) await page.keyboard.press('KeyG');
    else if (r < 0.25) await page.mouse.click(size.width / 2, size.height / 2, { button: 'right' }); // grenade too
    else if (r < 0.35) await page.keyboard.press('ShiftLeft');
  }
}

// A short clip of each mode. The second user asks Pi-AI (its mode words act
// at once), and the banner and HUD in the visible game window change live.
for (const [label, say] of [['Normal', 'reset the game mode'], ['Speed rush', 'make the game faster'],
  ['Shotguns only', 'shotguns only'], ['One-shot kills', 'one shot game mode'], ['Chaos', 'switch the game to chaos mode']]) {
  await step(`Mode "${label}": Pi-AI switches it, then walk, fly, shoot, grenade and dash`, async () => {
    await send('@ai ' + say, friend);
    await shows('#mode', label, page, 10_000);
    const t0 = await page.textContent('#timer');
    await playFor(CLIP);
    if ((await page.textContent('#timer')) === t0) throw new Error('round timer did not move');
  });
}

await maybe('Kill feed showed knockouts', async () => {
  if (!seen.feed) throw new Error('nobody was knocked out during the clips');
});

await maybe('Knocked-out screen appeared', async () => {
  if (!seen.dead) throw new Error('the demo player was never knocked out');
});

if (FULL_ROUND) {
  await step('Round ends with the scoreboard', async () => {
    await playFor(ROUND_WAIT, async () => page.locator('#board:not(.hidden)').isVisible());
    await page.locator('#board:not(.hidden)').waitFor({ timeout: 1_000 });
    if (!(await page.locator('#board-rows tr').count())) throw new Error('scoreboard has no players');
    await wait(FAST ? 0 : 5_000);
  });
}

await step('Game on a phone: sideways layout, NADE and BOOST buttons', async () => {
  await phone.goto(URL + '/game.html');
  await phone.fill('#name', 'Phone Player');
  await phone.tap('#play');
  await phone.locator('#hud:not(.hidden)').waitFor({ timeout: 10_000 });
  if (!(await phone.evaluate(() => document.getElementById('stage').style.transform.includes('rotate')))) throw new Error('not turned sideways');
  for (const b of ['#nade-btn', '#dash-btn']) {
    await phone.locator(b + ':not(.hidden)').waitFor({ timeout: 3_000 });
    await phone.tap(b);
  }
  await phone.tap('#c', { position: { x: 100, y: 200 } }); // a stick touch on the canvas
});

gameOver = true;
await Promise.all(bots);

// ================= tidy up =================
title('Tidy up');
await step('Back to chat, game back to Normal, lights off', async () => {
  await page.goto(URL);
  await page.locator('#conn-status.online').waitFor({ timeout: 15_000 });
  await askAI('set the game mode back to normal', () => note('to Normal'));
  await send('/all off');
  await lightsAre(all(false));
});

const count = (k) => results.filter(([s]) => s === k);
console.log(`\n${count('ok').length}/${results.length} checks passed` + (count('warn').length ? `, ${count('warn').length} not seen this time (⚠)` : ''));
for (const [s, name] of results) if (s !== 'ok') console.log(`  ${s === 'fail' ? 'failed' : 'not seen'}: ${name}`);
await wait(FAST ? 0 : 3_000);
await hidden.close();
await browser.close();
process.exit(count('fail').length ? 1 : 0);
