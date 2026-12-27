const test = require('node:test');
const assert = require('node:assert/strict');
const { serverListStartedByClick, menuServerListFailure } = require('./workspace_browser_menu.cjs');

test('a server list started before the account click is not attributed to the menu', () => {
  const requests = [
    { method: 'GET', path: '/api/ui/v1/runtime/servers', startedAt: 1000 },
  ];
  assert.deepEqual(serverListStartedByClick(requests, 1500), []);
});

test('a server list that starts on the click fails and names the request', () => {
  const requests = [
    { method: 'GET', path: '/api/ui/v1/runtime/servers', startedAt: 1500 },
  ];
  assert.equal(serverListStartedByClick(requests, 1500).length, 1);
  const message = menuServerListFailure('owner', requests, 1500);
  assert.match(message, /owner: account menu performs no server-list request/);
  assert.match(message, /GET \/api\/ui\/v1\/runtime\/servers started 0ms after click/);
});

test('workspace and tool reads after the click are not a server-list request', () => {
  const requests = [
    { method: 'GET', path: '/api/ui/v1/runtime/workspace/servers', startedAt: 2000 },
    { method: 'GET', path: '/api/ui/v1/runtime/tools', startedAt: 2000 },
  ];
  assert.deepEqual(serverListStartedByClick(requests, 1500), []);
});

test('the session status is read only after the logout response arrives', async () => {
  const { signOutAndReadStatus } = require('./workspace_browser_menu.cjs');
  let authenticated = true;
  const page = {
    waitForResponse: (matches) => new Promise((resolve) => {
      page.finishLogout = () => {
        const response = { url: () => 'https://platform.example/auth/logout', request: () => ({ method: () => 'POST' }) };
        assert.equal(matches(response), true);
        assert.equal(matches({ url: () => 'https://platform.example/auth/status', request: () => ({ method: () => 'GET' }) }), false);
        authenticated = false;
        resolve(response);
      };
    }),
    getByTestId: (id) => ({ click: async () => { assert.equal(id, 'logout-button'); setTimeout(page.finishLogout, 20); } }),
  };
  const status = await signOutAndReadStatus(page, async () => ({ authenticated }));
  assert.equal(status.authenticated, false);
});
