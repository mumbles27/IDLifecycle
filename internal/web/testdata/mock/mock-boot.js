// mock-boot.js - loads the in-memory mock API, optionally signs in, then starts the app or the selftest.
//   mock.html?autologin=admin#/approvals          -> app, already signed in as that mock user
//   mock-selftest.html?user=admin&pass=admin-pass -> runs ../selftest/selftest.js against the mock API
//   mock.html?live=1&autologin=admin#/approvals   -> as above, with dry run off (undo is refused in dry run)
// Sign-ins: admin / admin-pass, approver1 / approver-pass, viewer1 / viewer-pass (read only).
// Optional states for screenshots and reviews (mock.html only; they combine, e.g. ?run=running&empty=tables):
//   entra=1          Entra ID sign-in on (button on the login page) and two Entra ID users under Users
//   run=running      a sync in progress for a minute: dashboard, Runs, run3 refreshing itself; Run sync and
//                    Preview changes answer 409 "running" meanwhile
//   impact=busy      Preview changes answers 409 "busy" (another preview is running)
//   audit=tampered   a history row edited behind the chain's back: History -> Verify integrity fails
//   ous=error|none   the OU picker cannot read AD, or AD has no OUs (default: an OU tree)
//   mapping=broken   a mapping whose template no longer parses (mapping editor preview, field mapper problem)
//   manual=disabled  the manual-entry source "Contractors" is disabled (Add person warns)
//   empty=tables,matching  the Data browser tables are empty / no sync has written a matching report yet
// Add person shows name conflicts for Alex Kim or Jane Doe (taken in AD and planned in the same run).
// The selftest page always loads the fixtures of the real E2E server instead (selftestFixtures in mock-api.js).
import { db, applySwitches, selftestFixtures } from './mock-api.js';
import { login } from '../api.js';

const params = new URLSearchParams(location.search);
// mock.html?theme=dark&palette=teal -> opens with that look (handy for screenshots)
for (const [param, key] of [['theme', 'idl.theme'], ['palette', 'idl.palette']]) {
  if (params.get(param)) {
    localStorage.setItem(key, params.get(param));
  }
}
const selftest = Boolean(document.getElementById('result'));
if (selftest) {
  selftestFixtures();
}
else {
  applySwitches(params);
}
const auto = params.get('autologin');
if (auto) {
  const u = db.users.find((x) => x.username === auto);
  await login(u.username, u.password);
}
if (selftest) {
  await import('../selftest/selftest.js');
}
else {
  await import('../app.js');
}

// mock.html?autologin=admin&click=[data-test=new-mapping]|[data-test=row-toggle]#/mappings
// Clicks the listed selectors in order (waiting for each to appear) - handy for screenshots.
const clicks = (params.get('click') || '').split('|').filter(Boolean);
for (const sel of clicks) {
  for (let i = 0; i < 200 && !document.querySelector(sel); i += 1) {
    await new Promise((r) => setTimeout(r, 50));
  }
  const el = document.querySelector(sel);
  if (el) {
    el.click();
    await new Promise((r) => setTimeout(r, 600));
  }
}
