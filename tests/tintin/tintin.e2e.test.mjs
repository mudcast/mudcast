// End-to-end test: real TinTin++ (/usr/games/tt++) loads integrations/tintin/mudcast.tin,
// connects to a loopback mock Telnet server, and exchanges GMCP MUDcast 1 messages.
// Run: node --test tests/tintin/tintin.e2e.test.mjs
// Skipped when tt++ or a pty wrapper (util-linux `script`) is unavailable.
import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { startMockTelnet, gmcpMessage } from './mock_telnet.mjs';

const root = new URL('../../', import.meta.url); // repo root
const hasTT = spawnSync('tt++', ['-v'], { encoding: 'utf8' }).status !== null;
const hasPty = spawnSync('script', ['--version'], { encoding: 'utf8' }).status === 0;

test('tintin mudcast.tin over loopback mock telnet', { skip: !hasTT || !hasPty }, async t => {
  const script = [
    { afterMs: 400, label: 'paircode', frames: [gmcpMessage('MUDcast.PairCode', '{"code":"AB12-CD34","verify_url":"https://hub.example/pair","expires_in":120}')] },
    { afterMs: 700, label: 'status-live', frames: [gmcpMessage('MUDcast.Status', '{"state":"live","url":"https://watch.example/s1","effective_delay_sec":90}')] },
    { afterMs: 1000, label: 'clip', frames: [gmcpMessage('MUDcast.ClipCreated', '{"url":"https://clips.example/c1"}')] },
    { afterMs: 1300, label: 'error', frames: [gmcpMessage('MUDcast.Error', '{"message":"delay too short, use 30 or more"}')] },
  ];
  const mock = await startMockTelnet({ script });
  const reconnectMock = await startMockTelnet({
    script: [
      { afterMs: 300, label: 'paircode-without-url', frames: [gmcpMessage('MUDcast.PairCode', '{"code":"EF56-GH78","expires_in":60}')] },
    ],
  });

  const tmp = mkdtempSync(join(tmpdir(), 'mudcast-tintin-'));
  // Isolated HOME: tt++ must not read the user's ~/.tintinrc or touch user profiles.
  const home = join(tmp, 'home');
  mkdirSync(home, { recursive: true });
  writeFileSync(join(home, '.tintinrc'), '#nop {isolated test home}\n', 'utf8');
  const driver = join(tmp, 'driver.tin');
  const rootPath = new URL('.', root).pathname.replace(/\/$/, '');
  writeFileSync(driver, `#read {${rootPath}/integrations/tintin/mudcast.tin}
#session {t} {127.0.0.1} {${mock.port}}
#delay {0.5} {dp clips on}
#delay {0.6} {dp delay 120}
#delay {0.7} {dp start My Fun Run}
#delay {0.8} {dp confirm}
#delay {1.1} {dp clip Great Escape}
#delay {1.4} {dp mask}
#delay {1.5} {dp stop}
#delay {1.6} {dp start Must Not Carry Over}
#delay {1.62} {mctest Bob tells you: secret}
#delay {1.64} {mcrehearsal Party—Ana: hi}
#delay {1.66} {mcstatus}
#delay {1.7} {#zap}
#event {SESSION DISCONNECTED}
{
    #session {t2} {127.0.0.1} {${reconnectMock.port}};
    #delay {0.2} {dp confirm};
    #delay {0.3} {dp live};
    #delay {0.4} {dp mask};
    #delay {0.6} {dp start After Reconnect};
    #delay {0.7} {dp confirm};
    #delay {1.2} {#end}
}
`, 'utf8');

  let log = '';
  try {
    const out = join(tmp, 'ttpp.log');
    const ptyRun = new URL('pty_run.py', import.meta.url).pathname;
    // tt++ segfaults with a 0x0 pty; pty_run.py sizes it, captures output, and enforces a timeout.
    // Async spawn: spawnSync would block the event loop and freeze the mock server.
    const code = await new Promise(resolve => {
      const p = spawn('python3', [ptyRun, '20', out, 'tt++', driver], { env: { ...process.env, HOME: home, TERM: 'xterm-256color' } });
      const kill = setTimeout(() => p.kill('SIGKILL'), 25000);
      p.on('exit', c => { clearTimeout(kill); resolve(c); });
    });
    log = readFileSync(out, 'utf8');
    if (code !== 0) {
      console.error('tt++ harness output:', log.slice(0, 2000));
    }
  } finally {
    mock.server.close();
    reconnectMock.server.close();
    rmSync(tmp, { recursive: true, force: true });
  }

  // Server-visible GMCP from the real script
  const sent = Object.fromEntries(mock.received.map(r => [r.name, r.payload]));
  assert.ok(mock.received.some(r => r.name === 'Core.Supports.Add'), 'script must advertise Core.Supports.Add');
  const start = mock.received.find(r => r.name === 'MUDcast.Start' && r.payload.includes('My Fun Run'))?.payload ?? '';
  assert.match(start, /"delay_sec":120/, 'dp confirm sends preferences set before the preview');
  assert.match(start, /"title":"My Fun Run"/);
  assert.match(start, /"allow_clips":true/, 'dp clips on updates allow_clips before confirmation');
  assert.match(sent['MUDcast.Clip'] ?? '', /"title":"Great Escape"/);
  assert.match(sent['MUDcast.Mask'] ?? '', /"mode":"map"/, 'dp mask toggles to map mode');
  assert.ok(mock.received.some(r => r.name === 'MUDcast.Stop'), 'dp stop sends MUDcast.Stop');
  // No panic was ever requested
  assert.ok(!mock.received.some(r => r.name === 'MUDcast.Panic'), 'no stray panic frames');

  // A disconnect invalidates the old preview and all hub/stream-specific state.
  assert.ok(!reconnectMock.received.some(r => r.payload.includes('Must Not Carry Over')), 'pending preview is reset on disconnect');
  assert.ok(reconnectMock.received.some(r => r.name === 'MUDcast.Pair'), 'live request is not blocked by stale live state');
  const reconnectStart = reconnectMock.received.find(r => r.name === 'MUDcast.Start')?.payload ?? '';
  assert.match(reconnectStart, /"delay_sec":90/, 'delay preference resets on disconnect');
  assert.match(reconnectStart, /"allow_clips":false/, 'clip opt-in resets on disconnect');
  assert.match(reconnectStart, /"title":"After Reconnect"/);
  assert.ok(reconnectMock.received.some(r => r.name === 'MUDcast.Mask' && /"mode":"map"/.test(r.payload)), 'mask state resets on disconnect');

  // Client-visible speech (screen-reader friendly output)
  // Proxy-mode aliases expand to literal ## lines sent to the (mock) MUD session.
  assert.ok(mock.lines.some(l => l.includes('##test Bob tells you: secret')), 'mctest alias sends ##test line');
  assert.ok(mock.lines.some(l => l.includes('##rehearsal Party—Ana: hi')), 'mcrehearsal alias sends ##rehearsal line');
  assert.ok(mock.lines.some(l => l.includes('##status')), 'mcstatus alias sends ##status line');
  assert.match(log, /\[MUDcast\] Pair code: AB12-CD34/, 'pair code rendered');
  assert.match(log, /https:\/\/hub\.example\/pair/, 'verify URL rendered');
  assert.match(log, /Live\. Delay: 90 seconds\. Watch URL: https:\/\/watch\.example\/s1/, 'status speech');
  assert.match(log, /\[MUDcast\] Clip created: https:\/\/clips\.example\/c1/, 'clip link rendered');
  assert.match(log, /\[MUDcast\] Error: delay too short/, 'error message rendered');
  assert.match(log, /Pair code: EF56-GH78\. The MUD provided no pairing URL/, 'missing pairing URL is stated honestly');
  assert.doesNotMatch(log, /https:\/\/mudcast\.org\/pair/, 'never fall back to a wrong-hub pairing URL');
});
