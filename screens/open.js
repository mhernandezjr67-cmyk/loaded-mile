/* Finds Playwright, wherever this computer keeps it. */
exports.browser = () => {
  for (const p of ['playwright', '/opt/npm-tools/node_modules/playwright', require('child_process').execSync('npm root -g').toString().trim() + '/playwright']) try { return require(p).chromium.launch(); } catch (e) { if (e.code !== 'MODULE_NOT_FOUND') throw e; }
  throw new Error('Install Playwright first: npm install -g playwright && npx playwright install chromium');
};
