// Synthetic demo. Run a local hub from the repository root:
//   go run ./cmd/mudcast-server
// then: node packages/client/example.mjs --go-live [--pair]
import { createInterface } from 'node:readline';
import { MUDcastBroadcaster } from './index.js';

if (!process.argv.includes('--go-live')) {
  console.log('Nothing sent. Re-run with --go-live to broadcast synthetic text.');
  process.exit(0);
}

const cast = new MUDcastBroadcaster({
  hubUrl: process.env.MUDCAST_HUB_URL ?? 'http://127.0.0.1:8787',
  title: 'SDK demo',
  mud: 'Synthetic MUD',
  delaySec: 5,
});

if (process.argv.includes('--pair')) {
  const pairing = await cast.pair({ consent: true });
  console.log(`Open ${pairing.verificationUri} and enter ${pairing.userCode}`);
  await pairing.complete();
}

await cast.start({ consent: true });
console.log(`Live: ${cast.status().watchUrl}\nCommands: status, stop, panic`);

let n = 0;
const ticker = setInterval(() => cast.writeOutput(`Synthetic line ${++n}\r\n`), 1000);
const lines = createInterface({ input: process.stdin });

async function end(action) {
  clearInterval(ticker);
  const { confirmed } = await cast[action]();
  console.log(`${action}: ${confirmed ? 'confirmed' : 'UNCONFIRMED (type the command again)'}`);
  if (confirmed) lines.close();
}

// Typed commands control the broadcaster and are never broadcast.
lines.on('line', (line) => {
  if (line === 'status') console.log(cast.status());
  else if (line === 'stop' || line === 'panic') end(line);
});
process.on('SIGINT', () => end('stop'));
