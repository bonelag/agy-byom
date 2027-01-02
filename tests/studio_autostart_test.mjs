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

test('Windows spawns supervised gateway directly without schtasks', async () => {
  const mock = mockSpawn([0]);
  assert.equal(await launchGateway({ platform: 'win32', ...mock, resolveBinary: () => binary }), true);
  assert.equal(mock.calls.length, 1);
  assert.equal(mock.calls[0].command, binary);
  assert.deepEqual(mock.calls[0].args, ['serve', '--supervise']);
  assert.equal(mock.calls[0].options.shell, undefined);
  assert.equal(mock.calls[0].options.windowsHide, true);
});

test('Windows forwards parentPid so gateway stops with Antigravity', async () => {
  const mock = mockSpawn([0]);
  assert.equal(await launchGateway({ platform: 'win32', parentPid: 1234, ...mock, resolveBinary: () => binary }), true);
  assert.deepEqual(mock.calls[0].args, ['serve', '--supervise', '--parent-pid', '1234']);
  assert.equal(mock.calls[0].options.windowsHide, true);
});

test('non-Windows spawns serve directly', async () => {
  const mock = mockSpawn([0]);
  assert.equal(await launchGateway({ platform: 'linux', parentPid: 1234, ...mock, resolveBinary: () => binary }), true);
  assert.equal(mock.calls.length, 1);
  assert.equal(mock.calls[0].command, binary);
  assert.deepEqual(mock.calls[0].args, ['serve']);
});

test('direct spawn errors are handled without an unhandled child error', async () => {
  for (const outcome of ['error', 'throw']) {
    const mock = mockSpawn([outcome]);
    assert.equal(await launchGateway({ platform: 'win32', ...mock, resolveBinary: () => binary }), false);
    assert.equal(mock.calls.length, 1);
  }
});

test('a missing local binary leaves the gateway offline', async () => {
  const mock = mockSpawn([]);
  assert.equal(await launchGateway({ platform: 'linux', ...mock, resolveBinary: () => '' }), false);
  assert.equal(mock.calls.length, 0);
});

for (const gatewayURL of ['http://127.0.0.1:29999', 'https://example.com', 'http://127.0.0.1:24180/path', 'http://user:secret@127.0.0.1:24180', 'not-a-url']) {
  test(`an overridden target never starts the default gateway: ${gatewayURL.replace('user:secret@', '')}`, async () => {
    const mock = mockSpawn([]);
    assert.equal(await launchGateway({ gatewayURL, platform: 'win32', ...mock, resolveBinary: () => { throw new Error('unused'); } }), false);
    assert.equal(mock.calls.length, 0);
  });
}
