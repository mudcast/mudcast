// Run: node --test integrations/integrations.test.mjs
// Mudlet Lua runs inside a private redis-server (Lua 5.1, unix socket, no TCP)
// with mocked Mudlet APIs. Those tests are skipped when redis-server is absent.
import test, { before, after } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, existsSync } from 'node:fs';
import { connect } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const root = new URL('.', import.meta.url);
const read = (p) => readFileSync(new URL(p, root), 'utf8');
const lua = read('mudlet/src/mudcast.lua');
const tin = read('tintin/mudcast.tin');

const prelude = `
local mudcast
local OUT, POSTS, TIMERS, STORE, LINE = {}, {}, {}, {}, ""
local CLOCK = 1000
local os = { time = function() return CLOCK end }
local function copy(v)
  if type(v) ~= "table" then return v end
  local t = {}
  for k, x in pairs(v) do t[k] = copy(x) end
  return t
end
local yajl = {
  to_string = function(t) STORE[#STORE + 1] = copy(t); return "json:" .. #STORE end,
  to_value = function(s) return STORE[tonumber(s:match("^json:(%d+)$"))] end,
}
local function cecho(s) OUT[#OUT + 1] = s end
local function cechoLink(s) OUT[#OUT + 1] = s end
local function postHTTP(body, url, headers) POSTS[#POSTS + 1] = { body = yajl.to_value(body), url = url, headers = headers } end
local function tempTimer(sec, fn) TIMERS[#TIMERS + 1] = { sec = sec, fn = fn }; return #TIMERS end
local function killTimer(id) if TIMERS[id] then TIMERS[id].dead = true end end
local function getEpoch() return CLOCK end
local function getConnectionInfo() return "mud.example", 4000 end
local function getProfileName() return "SECRET-PROFILE" end
local function getWindowWrap() return 80 end
local function getCurrentLine() return LINE end
local selectCurrentLine, copy2decho, deselect = false, false, false
local function registerAnonymousEventHandler() return 1 end
local function killAnonymousEventHandler() end
local gmcp = { Char = { Status = { name = "SECRET-NAME", level = 3 }, Vitals = { hp = 5, secret = "x" } } }
`;

const helpers = `
local function said(text)
  for _, s in ipairs(OUT) do if s:find(text, 1, true) then return true end end
  return false
end
-- Position of text in the combined output (0 when absent), to check order.
local function indexOf(text)
  local offset = 0
  for _, s in ipairs(OUT) do
    local at = s:find(text, 1, true)
    if at then return offset + at end
    offset = offset + #s
  end
  return 0
end
local function last() return POSTS[#POSTS] end
local function done(tbl, url) mudcast._onHttpDone("e", url or last().url, yajl.to_string(tbl)) end
local function ack(post, accepted)
  done({ batch_id = post.body.batch_id, accepted = accepted or 1, effective_delay_sec = 30 }, post.url)
end
local function line(s) LINE = s; mudcast.onLine() end
local function fire(sec)
  local n = #TIMERS
  for i = 1, n do
    local t = TIMERS[i]
    if not t.dead and t.sec == sec then t.dead = true; t.fn() end
  end
end
local function start()
  mudcast.command("live")
  mudcast.command("confirm")
  done({ device_code = "d", user_code = "U", verification_uri = "https://mudcast.org/pair", interval = 2, expires_in = 300 })
  mudcast._pollDeviceToken()
  done({ access_token = "tok", stream_id = "s1", broadcaster = "b" })
end
local function sentText()
  local all = ""
  for _, p in ipairs(POSTS) do
    for _, f in ipairs(p.body.frames or {}) do
      if f.code == "o" then all = all .. f.data end
    end
  end
  return all
end
`;

const scenarios = {
  'preview sends nothing and defaults share nothing optional': `
    mudcast.command("live")
    assert(#POSTS == 0, "posted before consent")
    assert(said("REVIEW") and not said("SECRET"))
    -- The preview says the stream is listed by default, not merely reachable by
    -- link, and names the unlisted choice as a choice made in the browser.
    assert(said("Listing: PUBLIC by default. Anyone can watch, and the stream is listed on the hub's live channels and public stream list while live."))
    assert(said("When you approve in the browser you can choose Unlisted instead: only people with the link can watch, and nothing is listed."))
    assert(indexOf("Listing: PUBLIC by default") < indexOf("choose Unlisted instead"))
    mudcast.command("confirm")
    assert(last().body.character == "")
    done({ device_code = "d", user_code = "U", interval = 2, expires_in = 300 })
    mudcast._pollDeviceToken()
    done({ access_token = "tok", stream_id = "s1" })
    local meta = last().body.hello.meta
    assert(meta.character == "" and meta.retention.allow_clips == false and meta.retention.allow_vod == false)
    ack(last())
    mudcast._onGmcp("Char.Status"); mudcast.flush()
    assert(#POSTS == 3, "GMCP sent while off")
  `,
  'GMCP opt-in sends only allowlisted fields': `
    mudcast.command("gmcp on"); start(); ack(last())
    mudcast._onGmcp("Char.Status"); mudcast._onGmcp("Char.Vitals"); mudcast.flush()
    local f = last().body.frames
    assert(f[1].data.data.level == 3 and f[1].data.data.name == nil)
    assert(f[2].data.data.hp == 5 and f[2].data.data.secret == nil)
  `,
  'only one normal batch is in flight and stale acks are ignored': `
    start()
    local first, n = last(), #POSTS
    line("public"); mudcast.flush()
    assert(#POSTS == n, "overlapping batch")
    done({ batch_id = "someone-else", accepted = 1 })
    mudcast.flush(); assert(#POSTS == n)
    ack(first); mudcast.flush()
    assert(#POSTS == n + 1 and sentText():find("public", 1, true))
  `,
  'panic is confirmed only by its own batch': `
    start()
    local first = last()
    line("queued-secret")
    mudcast.command("panic")
    local p = last()
    assert(p.body.frames[1].code == "p" and p.body.hello, "panic must carry hello before stream exists")
    assert(p.body.frames[1].seq > first.body.frames[1].seq)
    ack(first)
    assert(not said("Panic CONFIRMED"), "older ack confirmed panic")
    line("during-panic"); mudcast.flush()
    mudcast.command("unmask"); mudcast.command("delay 0")
    assert(last() == p, "posted while panic unresolved")
    ack(p)
    assert(said("Panic CONFIRMED"))
    mudcast.command("unmask")
    assert(not sentText():find("queued-secret", 1, true) and not sentText():find("during-panic", 1, true))
  `,
  'lost panic retries then reports unconfirmed and stays dark': `
    start(); ack(last())
    mudcast.command("panic")
    mudcast._onHttpError("e", "timeout", last().url)
    fire(2); fire(4); fire(8); fire(8); fire(8)
    assert(said("PANIC NOT CONFIRMED") and not said("Panic CONFIRMED"))
    local n = #POSTS
    line("after"); mudcast.command("unmask"); mudcast.flush()
    assert(#POSTS == n)
    mudcast.command("panic")
    assert(#POSTS == n + 1); ack(last()); assert(said("Panic CONFIRMED"))
  `,
  'stop discards unsent text and is confirmed only by the exit ack': `
    start()
    local first = last()
    line("unsent")
    mudcast.command("stop")
    line("after-stop")
    assert(last() == first)
    ack(first)
    local exit = last()
    assert(exit.body.frames[1].code == "x" and not said("hub acknowledged"))
    ack(exit)
    assert(said("Stream stopped (hub acknowledged)") and sentText() == "")
    mudcast.command("panic")
    assert(last().body.frames[1].code == "p" and last().body.session_id == exit.body.session_id)
  `,
  'repeated delivery failure fails closed': `
    start()
    for _ = 1, 3 do
      mudcast._onHttpError("e", "boom", last().url); fire(0.5); fire(1); fire(1.5)
    end
    mudcast._onHttpError("e", "boom", last().url)
    assert(said("blacked out"))
    local n = #POSTS
    line("x"); mudcast.flush(); assert(#POSTS == n)
  `,
  'private and wrapped private lines stay local': `
    start(); ack(last())
    line("Pat tells the group 'hi'")
    line("[Party] A: hi")
    line("Bob tells you, 'a long secret")
    line("that wraps'")
    line("You receive a tell from Alice: 'secret'")
    line("Alice sends you a tell: 'x'")
    line("A goblin arrives.")
    mudcast.flush()
    assert(sentText() == "A goblin arrives.\\r\\n", sentText())
  `,
  'blackout toggle cannot lift a panic': `
    start(); ack(last())
    mudcast.command("panic"); ack(last())
    mudcast.command("blackout")
    assert(mudcast.mask == "blackout" and said("stays until"))
    mudcast.command("unmask"); ack(last())
    mudcast.command("blackout"); mudcast.command("blackout")
    assert(mudcast.mask == "none")
  `,
  'extended private formats stay local': `
    for _, s in ipairs({ "Bob whispers, 'x'", "Bob   tells  you 'x'", "Clan says: x", "[Raid] A: x",
        "You say to the party, 'x'", "Email: ", "Enter PIN: ", "Bob replies to you: x" }) do
      assert(mudcast.isPrivateLine(s), s)
    end
    assert(not mudcast.isPrivateLine("You see a spinning wheel: "))
  `,
  'clips need consent and a returned link': `
    start(); ack(last())
    local n = #POSTS
    mudcast.command("clip x"); assert(#POSTS == n)
    mudcast.command("stop"); ack(last())
    mudcast.command("clips on"); start(); ack(last())
    mudcast.command("clip t")
    done({})
    assert(said("Clip NOT confirmed") and not said("Clip saved"))
  `,
  'URL rules and escape stripping': `
    assert(mudcast.validateHubUrl("https://hub.example/"))
    assert(mudcast.validateHubUrl("http://127.0.0.1:8787"))
    for _, u in ipairs({ "http://hub.example", "http://127.0.0.1.evil.example", "https://u@hub.example",
        "javascript:alert(1)", "//hub.example", "https://hub.example?x=1" }) do
      assert(not mudcast.validateHubUrl(u), u)
    end
    local e = string.char(27)
    assert(mudcast.stripUnsafeEscapes(e .. "[38;2;1;2;3mhi") == e .. "[38;2;1;2;3mhi")
    assert(mudcast.stripUnsafeEscapes(e .. "]52;c;AAAA" .. string.char(7) .. e .. "[2Jok") == "ok")
  `,
};

const hasRedis = spawnSync('redis-server', ['--version']).status === 0;
let server;
let dir;
let sock;

before(async () => {
  if (!hasRedis) return;
  dir = mkdtempSync(join(tmpdir(), 'mc-lua-'));
  sock = join(dir, 's');
  server = spawn('redis-server', ['--port', '0', '--unixsocket', sock, '--save', '', '--dir', dir], { stdio: 'ignore' });
  for (let i = 0; i < 100 && !existsSync(sock); i++) await new Promise((r) => setTimeout(r, 50));
});

after(() => {
  server?.kill();
  if (dir) rmSync(dir, { recursive: true, force: true });
});

function evaluate(script) {
  return new Promise((resolve, reject) => {
    const c = connect(sock);
    c.setEncoding('utf8');
    let buf = '';
    c.on('error', reject);
    c.on('data', (d) => {
      buf += d;
      if (!buf.endsWith('\r\n')) return;
      c.end();
      resolve(buf);
    });
    c.write(`*3\r\n$4\r\nEVAL\r\n$${Buffer.byteLength(script)}\r\n${script}\r\n$1\r\n0\r\n`);
  });
}

for (const [name, body] of Object.entries(scenarios)) {
  test(`mudlet: ${name}`, { skip: !hasRedis && 'redis-server not installed' }, async () => {
    const reply = await evaluate(`${prelude}\n${lua}\n${helpers}\n${body}\nreturn "PASS"`);
    assert.match(reply, /PASS/, reply);
  });
}

// Entries are stored uncompressed by build.sh, so no inflate is needed.
function storedEntries(buf) {
  const out = {};
  for (let i = 0; buf.readUInt32LE(i) === 0x04034b50;) {
    assert.equal(buf.readUInt16LE(i + 8), 0, 'package must be rebuilt with integrations/mudlet/build.sh');
    const size = buf.readUInt32LE(i + 18);
    const nameLen = buf.readUInt16LE(i + 26);
    const start = i + 30 + nameLen + buf.readUInt16LE(i + 28);
    out[buf.toString('utf8', i + 30, i + 30 + nameLen)] = buf.toString('utf8', start, start + size);
    i = start + size;
  }
  return out;
}

test('mudlet: packaged artifact matches sources', () => {
  const files = storedEntries(readFileSync(new URL('mudlet/mudcast.mpackage', root)));
  const escaped = lua.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/'/g, '&#39;').replace(/"/g, '&#34;');
  assert.equal(files['config.lua'], read('mudlet/config.lua'));
  assert.equal(files['mudcast.xml'], read('mudlet/mudcast.xml'));
  assert.ok(files['mudcast.xml'].includes(`<script>${escaped}</script>`), 'stale XML: run build.sh');
});

test('tintin: static safety checks', () => {
  let depth = 0;
  for (const ch of tin) {
    if (ch === '{') depth++;
    if (ch === '}') depth--;
    assert.ok(depth >= 0, 'unbalanced braces');
  }
  assert.equal(depth, 0, 'unbalanced braces');
  assert.doesNotMatch(tin, /Panic sent|buffer purged/i);
  assert.match(tin, /#var \{mudcast_clips\} \{false\}/);
  assert.doesNotMatch(tin, /"allow_clips":true/);
  assert.match(tin, /NOT CONFIRMED/);
  assert.match(tin, /#alias \{mcpanic\} \{#send \{##panic\}\}/);
  assert.match(tin, /#alias \{mcrehearsal\} \{#send \{##rehearsal %0\}\}/);
  assert.match(lua, /PUBLIC \(unclassified\)/, 'mudlet mc test uses PUBLIC (unclassified) wording');
  assert.match(lua, /PRIVATE \(heuristic match\)/, 'mudlet mc test uses PRIVATE wording');
  assert.match(lua, /sagt dir/, 'mudlet non-English tell pattern');
  assert.match(lua, /party—/, 'mudlet party em-dash punctuation pattern');
  assert.match(lua, /%\[fellowship%\]/, 'mudlet extended fellowship channel pattern');
});
