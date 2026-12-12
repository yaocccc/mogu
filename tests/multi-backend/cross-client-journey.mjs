// Run only via tests/multi-backend-e2e.sh. Repetitive same-route sends use
// a third negotiated WS peer; the two direction-changing UI actions do not.
import assert from 'node:assert/strict';
import {createHash, randomUUID} from 'node:crypto';
import {readFileSync, writeFileSync, existsSync, readdirSync} from 'node:fs';
import {join} from 'node:path';
import {env, authProtocols, pairCredential, serve, launch, open, send, shot} from '../../web/e2e/helpers.mjs';
import {until, terminal} from './cross-client-pty.mjs';
const root = process.env.MOGU_E2E, cwd = join(root, 'proj');
assert.equal(env.socket, join(root, 'state/daemon.sock'));
const read = p => JSON.parse(readFileSync(join(root, p), 'utf8'));
const s = read('fixture-inputs.json');
const ws = new WebSocket(env.url, authProtocols(await pairCredential('journey')));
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
const snap = session => call('session.subscribe', {session});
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
async function submit(session, text, finish = true) {
  const m = await meta(session), operationId = randomUUID();
  await call('session.submit', {
    session,
    operationId,
    routeId: m.selectedRoute,
    expectedSelectionVersion: m.selectionVersion ?? 0,
    text,
    intent: 'next'
  });
  if (finish) await settled(operationId);
  return operationId;
}
const pick = async (session, routeId) => {
  const m = await meta(session);
  await call('session.selectRoute', {session, routeId, expectedSelectionVersion: m.selectionVersion ?? 0});
};
let ui, server, browser;
try {
  const features = ['logicalSessionsV1', 'modelRoutesV1'];
  assert.deepEqual((await call('client.enableFeatures', {features})).features.sort(), features.sort());
  const routes = (await call('models.preview', {cwd})).routes, rt = {};
  for (const r of routes)
    if (r.model === 'fixture-model') rt[r.backendId] = r.routeId;
  assert.ok(rt.cx && rt.pi && rt.cx !== rt.pi);
  if (process.argv[2] === 'cold') {
    const before = activity(), saved = read('journey-state.json');
    const visible = await until(list, v => v.length === 4, 'cold list');
    assert.deepEqual(visible.map(v => v.logicalId).sort(), saved.list);
    for (const d of ['p', 'c']) {
      const id = saved.ids[d], h = await opened(id), v = await snap(h);
      assert.equal(v.meta.logicalId, id);
      assert.equal(v.meta.selectedRoute, rt[d === 'p' ? 'pi' : 'cx']);
      assert.deepEqual(
          v.items.filter(i => i.role === 'user').map(i => i.text), displayTexts(d, saved.texts[d]));
      assert.equal(hash(v.items), saved.items[d]);
    }
    server = await serve();
    browser = await launch();
    const {page, errors} = await open(browser, server.base);
    page.setDefaultTimeout(15000);
    const row = page.getByTestId('session-entry').and(page.locator(`[title="${saved.ids.p}"]`));
    await row.click();
    await page.locator('[data-role="user"]').filter({hasText: 'p round 18'}).waitFor();
    assert.deepEqual(
        (await page.getByTestId('segment-source').allTextContents())
            .map(v => v.match(/\b(pi|cx)\b/i)?.[1]?.toLowerCase()),
        ['pi', 'cx', 'pi']);
    assert.deepEqual(errors, []);
    await shot(page, 'p7-cold');
    assert.deepEqual(activity(), before);
    console.log(
        'restart: directory, 2 x 18-turn timelines, sources, selection, and writer counters verified');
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
    await pick(h, rt.pi);
    for (let i = 1; i < 9; i++) await submit(h, texts.p[i]);
    const slow = await submit(h, texts.p[9], false);
    await page.getByTestId('stop').waitFor();
    const before = activity();
    await page.getByTestId('model-button').click();
    await page.locator('[data-filter=""]').click();
    const twins = page.locator('[data-model="fixture-model"]');
    assert.equal(await twins.count(), 2);
    assert.ok((await twins.allTextContents()).every(v => v.includes('fixture-model')));
    await page.locator('[data-filter="cx"]').click()
    await page.locator('[data-backend="cx"][data-model="fixture-model"]').click();
    await ui.wait(/Current: pi · fixture-model[^\n]*Next: cx · fixture-model/i);
    assert.match(await page.getByTestId('model-controls').innerText(), /now: pi · fixture-model/i);
    assert.match(await page.getByTestId('model-name').innerText(), /cx · fixture-model/i);
    assert.deepEqual(activity(), before);
    assert.notEqual(
        (await call('operations.get', {operationId: slow})).state, 'completed',
        'selection interrupted/waited for source');
    await ui.save('p7-next');
    await page.getByTestId('composer-input').fill(texts.p[10]);
    await page.getByRole('button', {name: 'Next', exact: true}).click();
    const queued = await until(() => frames.find(v => v.text === texts.p[10]), Boolean, 'queued UI submit');
    assert.equal(queued.state, 'queued');
    await settled(queued.id);
    await settled(slow);
    for (let i = 11; i < 15; i++) await submit(h, texts.p[i]);
    await ui.select('pi · fixture-model');
    await until(() => meta(h), m => m.selectedRoute === rt.pi, 'TUI selection persisted');
    if ((await ui.screen()).includes('> pi · fixture-model')) await ui.keys('\x1b');
    await until(ui.screen, v => !v.includes('> pi · fixture-model'), 'picker dismissed');
    await ui.keys(texts.p[15]);
    await ui.wait(/p round 16/);
    await ui.keys('\r');
    try {
      await until(
          async () => (await snap(h)).items.some(i => i.text === texts.p[15]), Boolean,
          'TUI return submit');
    } catch (e) {
      await ui.save('p7-return-failure');
      throw e;
    }
    for (let i = 16; i < 18; i++) await submit(h, texts.p[i]);
    await shot(page, 'p7-return');
    await ui.save('p7-return');
    assert.deepEqual((await list()).map(v => v.logicalId).sort(), firstList);
    assert.equal(activity()[0], 1, 'one new internal Codex thread');
    assert.equal(activity()[3], 2, 'original Pi resumed');
    assert.equal(readdirSync(join(root, 'agent/sessions'), {recursive: true}).filter(p => p.endsWith('.jsonl')).length, 2);
    assert.equal(readdirSync(join(root, 'codex/fixture-threads')).filter(p => p.endsWith('.json')).length, 2);
    assert.equal(
        rows('codex/fixture-counts.jsonl').filter(v => v.action === 'turn/start').length, 5,
        'exactly five target turns');
    const ch = await opened(ids.c);
    await pick(ch, rt.cx);
    for (let i = 1; i < 18; i++) {
      if (i === 10 || i === 15) await pick(ch, rt[i === 10 ? 'pi' : 'cx']);
      await submit(ch, texts.c[i]);
    }
    for (const [d, session] of [['c', ch], ['p', h]]) {
      const v = await snap(session);
      assert.deepEqual(v.items.filter(i => i.role === 'user').map(i => i.text), displayTexts(d, texts[d]));
      items[d] = hash(v.items);
    }
    assert.deepEqual((await list()).map(v => v.logicalId).sort(), firstList);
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
    const draft = (await list()).find(v => !firstList.includes(v.logicalId));
    assert.ok(draft.logicalId && !draft.file);
    const final = (await list()).map(v => v.logicalId).sort();
    assert.equal(final.length, 4);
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
