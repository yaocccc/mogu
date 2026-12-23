// Run only via tests/multi-backend-e2e.sh. Repetitive same-route sends use
// a third negotiated WS peer; the two direction-changing UI actions do not.
import assert from 'node:assert/strict';
import {createHash, randomUUID} from 'node:crypto';
import {readFileSync, writeFileSync, existsSync, readdirSync} from 'node:fs';
import {join} from 'node:path';
import {env, pairCredential, serve, launch, open, send, shot} from '../../web/e2e/helpers.mjs';
import {secureSocket} from '../../web/src/protocol/secure.mjs';
import {until, terminal} from './cross-client-pty.mjs';
const root = process.env.MOGU_E2E, cwd = join(root, 'proj');
assert.equal(env.socket, join(root, 'state/daemon.sock'));
const read = p => JSON.parse(readFileSync(join(root, p), 'utf8'));
const s = read('fixture-inputs.json');
const ws = secureSocket(env.url, await pairCredential('journey'));
await new Promise((ok, no) => {
  ws.onopen = ok;
  ws.onerror = no;
});
const pending = new Map();
let serial = 0;
ws.onmessage = ({data}) => {
  const f = JSON.parse(data), fn = pending.get(f.id);
  if (fn) {
    pending.delete(f.id);
    fn(f);
  }
};
async function call(method, params = {}) {
  const id = ++serial;
  return new Promise((ok, no) => {
    const timer = setTimeout(() => {
      pending.delete(id);
      no(Error(method + ' timeout'));
    }, 20000);
    pending.set(id, f => {
      clearTimeout(timer);
      if (f.error)
        no(Error(method + ': ' + f.error.code + '/' + f.error.message));
      else
        ok(f.result);
    });
    ws.send(JSON.stringify({id, method, params}));
  });
}
const rows = p => existsSync(join(root, p)) ?
    readFileSync(join(root, p), 'utf8').trim().split('\n').filter(Boolean).map(JSON.parse) :
    [];
function activity() {
  const cx = rows('codex/fixture-counts.jsonl'), pi = rows('wire.jsonl');
  return [
    cx.filter(x => x.action === 'create').length, cx.filter(x => x.action === 'thread/resume').length,
    cx.filter(x => x.action === 'turn/start').length, pi.filter(x => x.kind === 'start').length,
    pi.filter(x => x.kind === 'command' && x.command.type === 'prompt').length
  ];
}
const list = async () => (await call('sessions.list', {cwd})).sessions;
const snap = session => call('session.subscribe', {session, maxBytes: 64 << 10, toolDisplay: true});
const opened = async (logicalId) => (await call('session.open', {logicalId})).session.session;
const meta = async (session) => (await snap(session)).meta;
// Pi rich projection labels an original inline attachment in the text; it is
// not a second user turn or text in the native handoff.
const displayTexts = (d, values) => values.map((v, i) => d === 'p' && i === 0 ? v + ' [image1]' : v);
const hash = value => createHash('sha256').update(JSON.stringify(value)).digest('hex');
const settled = async (id) => until(async () => {
  const v = await call('operations.get', {operationId: id});
  assert.ok(
      ['completed', 'registered', 'queued', 'accepted', 'send_attempting'].includes(v.state), v.state);
  return v.state;
}, v => v === 'completed', 'turn settlement');
async function submit(session, text, finish = true, routeId) {
  const m = await meta(session), operationId = randomUUID();
  await call('session.submit', {
    session,
    operationId,
    routeId: routeId ?? m.selectedRoute,
    localRoute: true,
    expectedSelectionVersion: m.selectionVersion ?? 0,
    text,
    intent: 'next'
  });
  if (finish) await settled(operationId);
  return operationId;
}
async function explicitHandoff(sourceSession, targetBackend, routeId, nextText) {
  const draft = await call('session.handoff', {session: sourceSession, targetBackend});
  assert.ok(draft.text.startsWith('# Conversation Handoff\n'));
  const openedSession = await call('session.new', {cwd: draft.cwd, creationId: randomUUID(), routeId});
  const nextSession = openedSession.session.session;
  await submit(nextSession, draft.text + nextText, true, routeId);
  return {logicalId: openedSession.session.logicalId, session: nextSession};
}
function checkTurns(snapshot, d, n, texts) {
  const [start,end] = [[0,10],[10,15],[15,18]][n]
  const users = snapshot.items.filter(i => i.role === 'user').map(i => i.text)
  assert.equal(users.length,end-start)
  if (n === 0) {
    assert.deepEqual(users,displayTexts(d,texts.slice(start,end)))
    return
  }
  assert.equal(users[0].match(/# Conversation Handoff/g)?.length,1)
  assert.ok(users[0].endsWith('## Current Request\n\n'+texts[start]))
  for (const prior of texts.slice(0,start)) assert.ok(users[0].includes(prior),'missing public input')
  assert.deepEqual(users.slice(1),texts.slice(start+1,end))
  assert.ok(!snapshot.items.some(i=>i.segmentId))
}
let ui, server, browser;
try {
  const routes = (await call('models.preview', {cwd})).routes, rt = {};
  for (const r of routes)
    if (r.model === 'fixture-model') rt[r.backendId] = r.routeId;
  assert.ok(rt.cx && rt.pi && rt.cx !== rt.pi);
  if (process.argv[2] === 'cold') {
    const before = activity(), saved = read('journey-state.json');
    const visible = await until(list, v => v.length === 8, 'cold list');
    assert.deepEqual(visible.map(v => v.logicalId).sort(), saved.list);
    for (const d of ['p','c']) for (const [n,id] of saved.ids[d].entries()) {
      const h = await opened(id), v = await snap(h)
      assert.equal(v.meta.logicalId,id)
      assert.equal(v.meta.selectedRoute,rt[(d==='p') !== (n===1) ? 'pi':'cx'],
        `cold selection ${d}[${n}] ${id}: ${v.meta.selectedRoute}`)
      checkTurns(v,d,n,saved.texts[d])
      assert.equal(hash(v.items), saved.items[id], `cold items ${d}[${n}] ${id}`)
    }
    server = await serve();
    browser = await launch();
    const {page, errors} = await open(browser, server.base);
    page.setDefaultTimeout(15000);
    const dest = visible.find(v=>v.logicalId===saved.ids.p[2])
    const row = page.getByTestId('session-entry').and(page.locator(`[title="${dest.file || dest.logicalId}"]`));
    await row.click();
    await page.locator('[data-role="user"]').filter({hasText: 'p round 18'}).waitFor();
    assert.equal(await page.getByTestId('segment-source').count(),0)
    assert.equal(await page.locator('[data-role="user"]').count(),3)
    assert.deepEqual(errors, []);
    await shot(page, 'p7-cold');
    assert.deepEqual(activity(), before);
    console.log(
        'restart: directory, 2 x (10 + 5 + 3) native histories, sources, selection, and writer counters verified');
  } else {
    const initial = await until(list, v => v.length === 3, 'two Pi + one Codex history'), ids = {
      p: initial.find(v => v.nativeId === s.p)?.logicalId,
      c: initial.find(v => v.nativeId === s.c)?.logicalId
    };
    assert.ok(ids.p && ids.c);
    const firstList = initial.map(v => v.logicalId).sort();
    assert.deepEqual(activity(), [0, 0, 0, 0, 0], 'discovery started a writer');
    const texts = {}, items = {};
    for (const d of ['p', 'c'])
      texts[d] = Array.from({length: 18}, (_, n) => d + ' round ' + String(n + 1).padStart(2, '0'));
    texts.p[0] = 'orchard task ' + s.include;
    texts.c[0] = 'citrus task ' + s.cxnote;
    texts.p[5] += ' middle ' + s.middle + ' end';
    texts.p[9] = '/mogu-slow';
    texts.p[10] = '把前面的改动补齐测试';
    const frames = [];
    server = await serve();
    browser = await launch();
    const {page, errors} = await open(browser, server.base, undefined, {
      onSocket: w => {
        const requests = new Map();
        w.on('framesent', f => {
          const v = JSON.parse(f.payload);
          if (v.method === 'session.submit') requests.set(v.id, v.params);
        });
        w.on('framereceived', f => {
          const v = JSON.parse(f.payload), p = requests.get(v.id);
          if (p) {
            requests.delete(v.id);
            frames.push({id: v.result?.operationId, text: p.text, state: v.result?.state, error: v.error?.code});
          }
        });
      }
    });
    page.setDefaultTimeout(15000);
    ui = terminal();
    await ui.wait(/Create project/i);
    await ui.keys('\r');
    await until(ui.screen, v => !v.includes('Create project'), 'project ready');
    const seedRow = row => [s.p.slice(0, 8), ids.p.slice(0, 8), 'orchard'].some(
        label => row.slice(0, 28).includes(label));
    let screen = await until(ui.screen, v => v.split('\n').some(seedRow), 'seeded Pi sidebar row'),
        y = screen.split('\n').findIndex(seedRow);
    assert.ok(y >= 0);
    await ui.keys(`\x1b[<0;9;${y + 1}M\x1b[<0;9;${y + 1}m`);
    await ui.wait(/orchard task/);
    const seedFile = initial.find(v => v.logicalId === ids.p).file;
    await page.getByTestId('session-entry').and(page.locator(`[title="${seedFile}"]`)).first().click();
    await page.locator('[data-role="user"]').filter({hasText: 'orchard task'}).waitFor();
    const h = await opened(ids.p);
    for (let i = 1; i < 9; i++) await submit(h, texts.p[i],true,rt.pi);
    const slow = await submit(h, texts.p[9], false);
    await page.getByTestId('stop').waitFor();
    const before = activity();
    await page.getByTestId('model-button').click();
    assert.equal(await page.locator('[data-backend="cx"]').count(), 0);
    await page.keyboard.press('Escape');
    await settled(slow);
    await page.getByTestId('stop').waitFor({state: 'hidden'});
    await ui.save('p7-next');
    await send(page, '/handoff');
    await page.locator('[data-testid="handoff-choice"][data-backend="cx"]').click();
    await page.waitForFunction(() => document.querySelector('[data-testid="composer-input"]')?.value.startsWith('# Conversation Handoff'));
    assert.deepEqual(activity(), before);
    const prepared = await page.getByTestId('composer-input').inputValue();
    await send(page, prepared + texts.p[10]);
    const submitted = await until(() => frames.find(v => v.text.endsWith(texts.p[10])), Boolean, 'handoff UI submit');
    await settled(submitted.id);
    const middle = (await until(async () => (await list()).find(v => !firstList.includes(v.logicalId)), Boolean, 'explicit Codex session')).logicalId;
    const mid = await opened(middle);
    await page.locator('[data-role="user"]').filter({hasText:texts.p[10]}).waitFor();
    assert.equal((await snap(h)).items.filter(i=>i.role==='user').length,10);
    assert.doesNotMatch(await ui.screen(),/把前面的改动补齐测试/);
    for (let i = 11; i < 15; i++) await submit(mid,texts.p[i]);
    await ui.resume(middle);
    await ui.wait(/p round 15/);
    await ui.handoff('pi');
    assert.equal((await meta(mid)).selectedRoute,rt.cx);
    await ui.keys(texts.p[15]+'\r');
    const lastPi = await until(async () => (await list()).find(v=>v.logicalId!==middle && !firstList.includes(v.logicalId)),
      v=>v?.logicalId,'fresh return session');
    const last = await opened(lastPi.logicalId);
    await until(async () => {
      const {items,meta} = await snap(last)
      return !meta.busy && !meta.pendingOperations?.length && items.some(i=>i.role==='user' && i.text.endsWith(texts.p[15]))
    },Boolean,'TUI return submit');
    for (let i = 16; i < 18; i++) await submit(last,texts.p[i]);
    await ui.wait(/p round 18/);
    await shot(page,'p7-return');
    await ui.save('p7-return');
    ids.p = [ids.p,middle,lastPi.logicalId];
    assert.deepEqual((await list()).map(v=>v.logicalId).sort(),[...firstList,...ids.p.slice(1)].sort());
    assert.equal(activity()[0],1,'one new Codex thread');
    assert.equal(activity()[3],2,'one Pi resume and one fresh Pi');
    assert.equal(readdirSync(join(root,'agent/sessions'),{recursive:true}).filter(p=>p.endsWith('.jsonl')).length,3);
    assert.equal(readdirSync(join(root,'codex/fixture-threads')).filter(p=>p.endsWith('.json')).length,2);
    assert.equal(activity()[2],5,'exactly five target turns');
    let ch = await opened(ids.c);
    ids.c = [ids.c];
    for (let i=1;i<18;i++) {
      if (i === 10 || i === 15) {
        const nextBackend = i === 10 ? 'pi' : 'cx';
        const next = await explicitHandoff(ch, nextBackend, rt[nextBackend], texts.c[i]);
        ids.c.push(next.logicalId);
        ch = next.session;
      } else {
        await submit(ch, texts.c[i], true, i >= 10 && i < 15 ? rt.pi : rt.cx);
      }
    }
    for (const d of ['p','c']) for (const [n,id] of ids[d].entries()) {
      // Completion can precede native readback. Wait for a record ordinal on
      // the live tail; return null on retries so until never logs the transcript.
      const h = await opened(id)
      const v = await until(async () => {
        const s = await snap(h)
        return s.items.at(-1)?.messageIndex > 0 ? s : null
      }, Boolean, `native history index ${d}[${n}] ${id}`)
      checkTurns(v,d,n,texts[d])
      // Only newly streamed Pi replies change ID on cold read. The seed
      // predates this writer; each new turn adds one user and one reply.
      let turn = d === 'p' && n === 0 ? -1 : 0
      items[id] = hash(v.items.map((item, i) => {
        if (v.meta.selectedRoute !== rt.pi) return item
        if (item.role === 'user') turn++
        if (turn < 1 || item.role !== 'assistant') return item
        const live = turn === 1 ? 'live-2/0' : `pi:display:${turn}:live-2/0`
        return item.id === live ? {...item, id: `e${i}/0`} : item
      }))
    }
    const beforeDraft = [...firstList,...ids.p.slice(1),...ids.c.slice(1)].sort()
    assert.equal(new Set(beforeDraft).size,7)
    assert.deepEqual((await list()).map(v=>v.logicalId).sort(),beforeDraft)
    // Fresh fileless draft must not take a detour through a Pi writer.
    const pc = activity().slice(3);
    await page.getByTestId('new-session').click();
    await page.getByTestId('model-button').click();
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="fixture-model"]').click();
    await send(page, 'direct citrus draft');
    await until(
        () => frames.find(v => v.text === 'direct citrus draft')?.id, Boolean, 'direct browser draft')
        .then(settled);
    assert.deepEqual(activity().slice(3), pc);
    const draft = (await list()).find(v => !beforeDraft.includes(v.logicalId));
    assert.ok(draft.logicalId && !draft.file);
    const final = (await list()).map(v => v.logicalId).sort();
    assert.equal(final.length, 8);
    assert.deepEqual(errors, []);
    writeFileSync(
        join(root, 'journey-state.json'), JSON.stringify({ids, texts, items, list: final}), {mode: 0o600});
    console.log('two directions: each 1 pre-existing + 17 dispatched; direct Codex draft verified');
  }
} finally {
  if (ui) await ui.close();
  if (browser) await browser.close();
  if (server) await server.close();
  ws.close();
}
