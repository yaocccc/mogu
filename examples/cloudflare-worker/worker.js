// Mogu webhook -> Telegram reference Worker.
// Zero dependencies. Paste into the Cloudflare Workers editor and set the
// secrets WEBHOOK_TOKEN, TG_TOKEN and TG_CHAT_ID.

const TELEGRAM_LIMIT = 3900; // Telegram allows 4096; keep headroom.
const MAX_BODY_BYTES = 1024 * 1024;

const EVENTS = {
  'turn.completed': { icon: '✅', title: '执行完成' },
  'turn.failed': { icon: '❌', title: '执行失败' },
  'turn.cancelled': { icon: '⏹️', title: '已中止' },
  'input.required': { icon: '❓', title: '等待回答' },
  'approval.required': { icon: '🔐', title: '等待审批' },
};

export default {
  async fetch(request, env) {
    if (request.method !== 'POST') return text('method not allowed', 405);
    if (!env.WEBHOOK_TOKEN || !env.TG_TOKEN || !env.TG_CHAT_ID) {
      return text('worker secrets are not configured', 500);
    }
    if (!(await authorized(request.headers.get('Authorization'), env.WEBHOOK_TOKEN))) {
      return text('unauthorized', 401);
    }

    let event;
    try {
      const body = await request.text();
      if (new TextEncoder().encode(body).length > MAX_BODY_BYTES) return text('payload too large', 413);
      event = JSON.parse(body);
    } catch {
      return text('invalid json', 400);
    }
    if (!event || typeof event !== 'object' || typeof event.event !== 'string') {
      return text('invalid event', 400);
    }

    // Filter here if you only want some events, e.g.:
    // if (event.event === 'turn.cancelled') return text('ignored', 202);

    let chunks;
    try {
      chunks = split(format(event));
    } catch {
      return text('invalid event fields', 400);
    }
    try {
      for (const chunk of chunks) await sendTelegram(env, chunk);
    } catch {
      // Network errors can contain the bot URL; never log raw errors.
      console.error('telegram delivery failed');
      return text('telegram delivery failed', 502);
    }
    return text('ok', 200);
  },
};

const text = (body, status) => new Response(body, { status, headers: { 'content-type': 'text/plain; charset=utf-8' } });

// Constant-time comparison of SHA-256 digests avoids leaking token length/prefix.
async function authorized(header, token) {
  const match = /^Bearer\s+(.+)$/i.exec(header || '');
  if (!match) return false;
  const digest = async (value) => new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(value)));
  const [a, b] = await Promise.all([digest(match[1].trim()), digest(token)]);
  let diff = 0;
  for (let i = 0; i < a.length; i += 1) diff |= a[i] ^ b[i];
  return diff === 0;
}

async function sendTelegram(env, message) {
  const response = await fetch(`https://api.telegram.org/bot${env.TG_TOKEN}/sendMessage`, {
    method: 'POST',
    redirect: 'manual',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({
      chat_id: env.TG_CHAT_ID,
      text: message,
      parse_mode: 'MarkdownV2',
      disable_web_page_preview: true,
    }),
  });
  if (!response.ok || (await response.json()).ok !== true) {
    throw new Error('Telegram rejected the message');
  }
}

// ---- formatting -----------------------------------------------------------

// A "line" is either { raw } (already MarkdownV2) or { quote } (plain text,
// rendered as an escaped blockquote line). Keeping plain text separate lets
// split() cut long lines without breaking escape sequences.
function format(event) {
  const meta = Object.hasOwn(EVENTS, event.event) ? EVENTS[event.event] : { icon: '🔔', title: event.event };
  const session = event.session || {};
  const model = event.model || {};
  const turn = event.turn || {};
  const lines = [];
  const raw = (value) => lines.push({ raw: value });
  const section = (icon, title, content) => {
    raw('');
    raw(`${icon} *${esc(short(title, 200))}*`);
    for (const line of String(content).split('\n')) lines.push({ quote: line });
  };

  raw(`${meta.icon} *${esc(short(meta.title, 200))}*`);
  const location = [event.source && event.source.name, session.project, short(session.title, 30)].filter(Boolean);
  if (location.length) lines.push({ quote: location.join(' · ') });
  const modelText = [model.provider && model.id ? `${model.provider}/${model.id}` : model.id, model.thinking].filter(Boolean).join(' · ');
  const details = [event.backend, modelText, turn.durationMs != null ? duration(turn.durationMs) : ''].filter(Boolean);
  if (details.length) lines.push({ quote: details.join(' · ') });

  if (turn.input) section('👤', '用户输入', turn.input.trim() || '（无文本输入）');
  if (event.error) {
    section('⚠️', '错误', [event.error.type, event.error.message].filter(Boolean).join(': ') || '未知错误');
  }
  if (event.approval) {
    const a = event.approval;
    section('🔐', a.title || '审批请求', [a.type && `类型: ${a.type}`, a.description].filter(Boolean).join('\n') || '（无描述）');
  }
  const questions = Array.isArray(event.questions) ? event.questions : [];
  questions.forEach((q, index) => {
    const title = questions.length > 1 ? `问题 ${index + 1}/${questions.length}` : '问题';
    const body = [q.question || '（无问题文本）'];
    const options = Array.isArray(q.options) ? q.options : [];
    if (options.length) {
      body.push(q.multiSelect ? '选项（可多选）:' : '选项:');
      options.forEach((option, i) => body.push(`${i + 1}. ${option}`));
    }
    section('📝', title, body.join('\n'));
  });
  if (event.event === 'turn.completed') section('🤖', '最终回复', (turn.output || '').trim() || '（无最终文本输出）');
  else if (turn.output) section('🤖', '输出', turn.output.trim());
  return lines;
}

function esc(value) {
  return String(value).replace(/([_*\[\]()~`>#+\-=|{}.!\\])/g, '\\$1');
}

function short(value, max) {
  const chars = Array.from(String(value || '').trim());
  return chars.length > max ? `${chars.slice(0, max).join('')}…` : chars.join('');
}

function duration(ms) {
  const seconds = Math.max(0, Math.round(Number(ms) / 1000));
  if (!Number.isFinite(seconds)) return '';
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = seconds % 60;
  return h ? `${h}h${m}m${s}s` : m ? `${m}m${s}s` : `${s}s`;
}

// Render lines into MarkdownV2 messages no longer than TELEGRAM_LIMIT. Long
// plain-text lines are cut by code point before escaping, so every chunk is
// independently valid MarkdownV2.
function split(lines) {
  const rendered = [];
  for (const line of lines) {
    if (line.raw !== undefined) {
      rendered.push(line.raw);
      continue;
    }
    if (!line.quote) {
      rendered.push('>');
      continue;
    }
    let piece = '';
    for (const char of line.quote) {
      const escaped = esc(char);
      if (piece.length + escaped.length + 2 > TELEGRAM_LIMIT) {
        rendered.push(`> ${piece}`);
        piece = '';
      }
      piece += escaped;
    }
    rendered.push(`> ${piece}`);
  }

  const chunks = [];
  let current = '';
  for (const line of rendered) {
    const next = current ? `${current}\n${line}` : line;
    if (next.length > TELEGRAM_LIMIT && current) {
      chunks.push(current);
      current = line;
    } else {
      current = next;
    }
  }
  if (current.trim()) chunks.push(current);
  return chunks;
}
