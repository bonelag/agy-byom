import { spawn } from 'node:child_process';

// spawn reports missing commands asynchronously; try/catch alone misses ENOENT.
function startProcess(spawnProcess, command, args, waitForExit, timeoutMs) {
  return new Promise((resolve) => {
    let child;
    let timer;
    let settled = false;
    const finish = (ok) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(ok);
    };
    try {
      child = spawnProcess(command, args, {
        detached: true,
        stdio: 'ignore',
        windowsHide: true,
      });
      child.once('error', () => finish(false));
      child.once(waitForExit ? 'close' : 'spawn', (code) => finish(!waitForExit || code === 0));
      timer = setTimeout(() => {
        // Only terminate the short-lived launcher, never the gateway itself.
        if (waitForExit) {
          try { child.kill(); } catch { /* Best-effort launcher cleanup. */ }
        }
        finish(false);
      }, timeoutMs);
      child.unref();
    } catch {
      finish(false);
    }
  });
}

export async function launchGateway({
  gatewayURL = 'http://127.0.0.1:24180',
  platform = process.platform,
  spawnProcess = spawn,
  resolveBinary,
  timeoutMs = 5000,
}) {
  // An override may refer to another instance; never launch the default daemon for it.
  try {
    const url = new URL(gatewayURL);
    if (url.origin !== 'http://127.0.0.1:24180' || url.pathname !== '/' || url.search || url.hash || url.username || url.password) return false;
  } catch {
    return false;
  }
  if (platform === 'win32' && await startProcess(spawnProcess, 'schtasks', ['/Run', '/TN', 'agy-byom'], true, timeoutMs)) {
    return true;
  }
  const binary = resolveBinary();
  if (!binary) return false;
  return startProcess(spawnProcess, binary, ['serve'], false, timeoutMs);
}
