// Minimal loopback mock Telnet server for exercising integrations/tintin/mudcast.tin
// with real TinTin++ over 127.0.0.1. Speaks only telnet negotiation + GMCP (option 201).
// Usage (programmatic): import { startMockTelnet } from './mock_telnet.mjs'
import net from 'node:net';

const IAC = 0xff, SB = 0xfa, SE = 0xf0;
const GMCP = 201; // 0xC9
const WILL = 0xfb, DO = 0xfd;

export function gmcpMessage(name, payload) {
  return Buffer.concat([
    Buffer.from([IAC, SB, GMCP]),
    Buffer.from(`${name} ${payload}`, 'utf8'),
    Buffer.from([IAC, SE]),
  ]);
}

// startMockTelnet({ script: [{ afterMs, frames: [Buffer] }] }) -> Promise
// Resolves with { port, server, sent: [{atMs, frame, label}], received: [msgName, payload] }
export function startMockTelnet({ script = [], echoLines = [] } = {}) {
  const state = { port: 0, server: null, sent: [], received: [], lines: [] };
  const t0 = Date.now();
  return new Promise((resolve, reject) => {
    const server = net.createServer(sock => {
      sock.on('data', buf => {
        // Record complete GMCP subnegotiations sent by the client.
        let i = 0;
        while (i < buf.length) {
          if (buf[i] === IAC && buf[i + 1] === SB && buf[i + 2] === GMCP) {
            let j = i + 3;
            while (j + 1 < buf.length && !(buf[j] === IAC && buf[j + 1] === SE)) j++;
            if (j + 1 < buf.length) {
              const raw = buf.subarray(i + 3, j).toString('utf8');
              const sp = raw.indexOf(' ');
              state.received.push({
                atMs: Date.now() - t0,
                name: sp === -1 ? raw : raw.slice(0, sp),
                payload: sp === -1 ? '' : raw.slice(sp + 1),
              });
              i = j + 2;
              continue;
            }
          }
          i++;
        }
        // Treat any non-IAC text as user input lines; echo back so the client sees a live MUD.
        for (const ch of buf) {
          if (ch === IAC) continue;
        }
        const text = buf.toString('utf8').replace(/\r?\n/g, '');
        if (text.trim()) {
          state.lines.push(text);
          for (const line of echoLines) sock.write(line + '\r\n');
          sock.write(`echo:${text}\r\n`);
        }
      });
      // Negotiate GMCP, then run scripted frames on a timeline.
      sock.write(Buffer.from([IAC, WILL, GMCP]));
      for (const step of script) {
        setTimeout(() => {
          for (const f of step.frames) {
            sock.write(f);
            state.sent.push({ atMs: Date.now() - t0, frame: f.toString('hex'), label: step.label || '' });
          }
        }, step.afterMs);
      }
      sock.on('error', () => {});
    });
    server.listen(0, '127.0.0.1', () => {
      state.port = server.address().port;
      state.server = server;
      resolve(state);
    });
    server.on('error', reject);
  });
}
