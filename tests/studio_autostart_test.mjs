import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import test from 'node:test';
import { launchGateway } from '../plugin/sidecars/byom_studio/autostart.mjs';

function mockSpawn(outcomes) {
  const calls = [];
  const spawnProcess = (command, args, options) => {
    const outcome = outcomes[calls.length];
    const child = new EventEmitter();
    child.unref = () => {};
    child.kill = () => { child.killed = true; return true; };
    calls.push({ command, args, options, child });
    if (outcome === 'throw') throw new Error('spawn failed');
    queueMicrotask(() => {
      if (outcome === 'error') child.emit('error', new Error('ENOENT'));
      else if (outcome !== 'hang') {
        child.emit('spawn');
        child.emit('close', outcome);
      }
    });
    return child;
  };
  return { calls, spawnProcess };
}

const binary = 'C:\\custom path\\agy-byom.exe';
for (const outcome of [1, null, 'error', 'throw']) {
  test(`Windows launcher failure (${outcome}) falls back to serve`, async () => {
    const mock = mockSpawn([outcome, 0]);
    assert.equal(await launchGateway({ platform: 'win32', ...mock, resolveBinary: () => binary }), true);
    assert.equal(mock.calls.length, 2);
    assert.equal(mock.calls[0].command, 'schtasks');
    assert.deepEqual(mock.calls[1].args, ['serve']);
    assert.equal(mock.calls[1].command, binary);
    assert.equal(mock.calls[1].options.shell, undefined);
  });
}

test('successful Scheduled Task does not spawn a second gateway', async () => {
  const mock = mockSpawn([0]);
  assert.equal(await launchGateway({ platform: 'win32', ...mock, resolveBinary: () => { throw new Error('unused'); } }), true);
  assert.equal(mock.calls.length, 1);
});

test('direct spawn errors are handled without an unhandled child error', async () => {
  const mock = mockSpawn(['error']);
  assert.equal(await launchGateway({ platform: 'linux', ...mock, resolveBinary: () => binary }), false);
  assert.equal(mock.calls.length, 1);
});

test('a missing local binary leaves the gateway offline', async () => {
  const mock = mockSpawn([]);
  assert.equal(await launchGateway({ platform: 'linux', ...mock, resolveBinary: () => '' }), false);
  assert.equal(mock.calls.length, 0);
});

test('a stalled task launcher times out and falls back once', async () => {
  const mock = mockSpawn(['hang', 0]);
  assert.equal(await launchGateway({ platform: 'win32', ...mock, resolveBinary: () => binary, timeoutMs: 10 }), true);
  assert.equal(mock.calls[0].child.killed, true);
  assert.equal(mock.calls.length, 2);
  mock.calls[0].child.emit('close', 1);
  assert.equal(mock.calls.length, 2);
});

for (const gatewayURL of ['http://127.0.0.1:29999', 'https://example.com', 'http://127.0.0.1:24180/path', 'http://user:secret@127.0.0.1:24180', 'not-a-url']) {
  test(`an overridden target never starts the default gateway: ${gatewayURL.replace('user:secret@', '')}`, async () => {
    const mock = mockSpawn([]);
    assert.equal(await launchGateway({ gatewayURL, platform: 'win32', ...mock, resolveBinary: () => { throw new Error('unused'); } }), false);
    assert.equal(mock.calls.length, 0);
  });
}

test('cleanup failure and late task errors do not reject startup', async () => {
  const mock = mockSpawn(['hang', 0]);
  const pending = launchGateway({ platform: 'win32', ...mock, resolveBinary: () => binary, timeoutMs: 10 });
  mock.calls[0].child.kill = () => { throw new Error('launcher already exited'); };
  assert.equal(await pending, true);
  mock.calls[0].child.emit('error', new Error('late launcher error'));
  mock.calls[0].child.emit('close', 1);
  assert.equal(mock.calls.length, 2);
});
