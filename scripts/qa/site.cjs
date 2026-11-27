// Run with Playwright installed locally, or set PLAYWRIGHT_MODULE.
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const { createServer } = require('node:http');
const { readFile, mkdir, writeFile } = require('node:fs/promises');
const { extname, resolve, sep } = require('node:path');
const { homedir } = require('node:os');
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');

const site = resolve(process.env.OPENWE_SITE_ROOT || resolve(__dirname, '../../site'));
const reference = resolve(process.env.OPENWE_DESIGN || resolve(homedir(), 'Downloads/openwe-design-v1'), 'prototypes');
const output = resolve(process.env.OPENWE_QA_OUTPUT || resolve(__dirname, '../../artifacts/qa/site'));
const referenceTerminalOutput = process.env.OPENWE_REFERENCE_TERMINAL;
const types = { '.html': 'text/html', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.woff2': 'font/woff2' };

async function captureReferenceTerminal(browser, origin) {
  const directory = resolve(referenceTerminalOutput);
  await mkdir(directory, { recursive: true });
  const page = await browser.newPage({ viewport: { width: 960, height: 840 }, reducedMotion: 'reduce' });
  await page.clock.install();
  const scenes = {
    connected: async () => {},
    disconnected: async () => { await page.locator('#status').click(); await page.clock.runFor(700); },
    preparing: async () => page.locator('#first').click(),
    connecting: async () => page.locator('#fail').click(),
    disconnecting: async () => page.locator('#status').click(),
    error: async () => { await page.locator('#fail').click(); await page.clock.runFor(1350); },
    menu: async () => page.locator('#cmd').fill('/'),
    logs: async () => command('/logs'),
    rules: async () => command('/rules'),
    'rule-error': async () => {
      await command('/rules');
      await page.locator('#editor').fill('# Example rules\ndomain:example.org\n\n# IP ranges\n! invalid rule');
      await page.locator('#save').click();
      assert.match(await page.locator('#ruleNotice').textContent(), /Строка 5/);
    },
    puff: async () => command('/puff'),
  };
  const command = async text => {
    await page.locator('#cmd').fill(text);
    await page.locator('#cmd').press('Enter');
  };
  for (const theme of ['dark', 'light']) {
    for (const [width, option] of [[72, 'wide'], [40, 'narrow']]) {
      for (const [name, show] of Object.entries(scenes)) {
        await page.goto(origin + '/reference/terminal.html');
        await page.locator('#theme').selectOption(theme);
        await page.locator('#width').selectOption(option);
        await show();
        await page.locator('#win').screenshot({ path: resolve(directory, `html-${theme}-${width}-${name}.png`) });
      }
    }
  }
  await page.close();
}

async function main() {
  await mkdir(output, { recursive: true });
  const server = createServer(async (req, res) => {
    const url = new URL(req.url, 'http://localhost');
    const isReference = url.pathname.startsWith('/reference/');
    const base = isReference ? reference : site;
    const relative = isReference ? url.pathname.slice('/reference/'.length) : url.pathname.slice(1);
    const file = resolve(base, relative || 'index.html');
    try {
      if (!file.startsWith(base + sep)) throw new Error('Invalid path');
      const data = await readFile(file);
      res.writeHead(200, { 'Content-Type': types[extname(file)] || 'application/octet-stream' });
      res.end(req.method === 'HEAD' ? undefined : data);
    } catch {
      if (!res.headersSent) res.writeHead(404);
      res.end();
    }
  });
  await new Promise((resolve, reject) => server.listen(0, '127.0.0.1', resolve).once('error', reject));
  let browser;
  try {
    browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH, chromiumSandbox: true });
    const origin = 'http://127.0.0.1:' + server.address().port;
    const layouts = [];
    for (const [width, height] of [[1440, 900], [1280, 800], [768, 1024], [390, 844]]) {
      const page = await browser.newPage({ viewport: { width, height }, reducedMotion: 'reduce' });
      const errors = [];
      page.on('pageerror', error => errors.push(error.message));
      for (const [label, path] of [['reference', '/reference/website.html'], ['current', '/']]) {
        const response = await page.goto(origin + path);
        assert.equal(response.status(), 200, path);
        await page.evaluate(() => document.fonts.ready);
        await page.screenshot({ path: resolve(output, `${label}-viewport-${width}x${height}.png`) });
        await page.screenshot({ path: resolve(output, `${label}-${width}x${height}.png`), fullPage: true });
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, `${label} at ${width}`);
        const style = await page.evaluate(() => {
          const heading = getComputedStyle(document.querySelector('h1'));
          const wave = document.querySelector('.wave').getBoundingClientRect();
          return {
            weight: heading.fontWeight, size: heading.fontSize, tracking: heading.letterSpacing,
            interLoaded: document.fonts.check('500 24px Inter', 'Интернет'),
            waveTop: Math.round(wave.top), waveBottom: Math.round(wave.bottom),
          };
        });
        const session = await page.context().newCDPSession(page);
        await session.send('DOM.enable');
        await session.send('CSS.enable');
        const { root } = await session.send('DOM.getDocument');
        const { nodeId } = await session.send('DOM.querySelector', { nodeId: root.nodeId, selector: 'h1' });
        const { fonts } = await session.send('CSS.getPlatformFontsForNode', { nodeId });
        await session.detach();
        layouts.push({ label, width, height, ...style, fonts });
        if (label === 'current' && !process.env.OPENWE_SITE_ROOT) {
          assert.equal(style.weight, '500');
          assert(fonts.some(font => font.isCustomFont && font.familyName === 'Inter' && font.glyphCount >= 25), 'Cyrillic hero must render in Inter');
          assert(style.waveTop + (style.waveBottom - style.waveTop) * .75 < height, `both currents should be visible at ${width}×${height}`);
        }
      }
      assert.deepEqual(errors, []);
      await page.close();
    }
    await writeFile(resolve(output, 'layout.json'), JSON.stringify(layouts, null, 2) + '\n');
    const page = await browser.newPage({ viewport: { width: 900, height: 780 }, reducedMotion: 'reduce' });
    await page.goto(origin + '/reference/terminal.html');
    await page.screenshot({ path: resolve(output, 'reference-terminal.png'), fullPage: true });
    if (referenceTerminalOutput) await captureReferenceTerminal(browser, origin);
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(origin + '/');
    const status = page.locator('#demo-status');
    const input = page.locator('#demo-input');
    const awaitState = value => page.waitForFunction(state =>
      document.getElementById('demo-status').dataset.state === state, value);
    const command = async line => {
      await input.fill(line);
      await input.press('Enter');
    };
    assert.match(await page.locator('#demo-main').textContent(), /\$ ow/);
    assert.doesNotMatch(await page.locator('.terminal-heading').textContent(), /Xray|\d\.\d/);
    assert.equal(await page.locator('#demo-notice').isVisible(), false);
    await page.locator('#demo-main').screenshot({ path: resolve(output, 'demo-mobile-connected.png') });
    await command('/help');
    const help = page.locator('#demo-help');
    assert.equal(await help.isVisible(), true);
    assert.match(await help.textContent(), /О приложении/);
    assert.match(await help.textContent(), /\/autorun off/);
    assert.doesNotMatch(await help.textContent(), /\/puff/);
    await help.press('PageDown');
    await page.waitForFunction(() => document.querySelector('#demo-help').scrollTop > 0);
    await help.press('Escape');
    assert(await input.isVisible());
    await page.locator('#demo-first').click();
    await awaitState('processing');
    await awaitState('connected');
    await page.locator('#demo-profile-failure').click();
    await awaitState('failed');
    assert.match(await page.locator('#demo-detail').textContent(), /подготовить профиль/);
    await page.locator('#demo-retry').click();
    await awaitState('connected');
    await page.locator('#demo-failure').click();
    await awaitState('failed');
    assert.match(await page.locator('#demo-detail').textContent(), /время ожидания/);
    assert(await page.locator('#demo-notice-logs').isVisible());
    await page.locator('#demo-main').screenshot({ path: resolve(output, 'demo-mobile-failed.png') });
    await input.fill('/');
    await input.press('ArrowDown');
    const options = page.locator('#demo-menu [role=option]');
    await options.first().hover();
    assert.equal(await page.locator('#demo-menu [aria-selected=true]').count(), 1);
    assert.equal(await options.first().getAttribute('aria-selected'), 'false');
    await input.press('Tab');
    assert.equal(await input.inputValue(), '/logs');
    await input.press('Enter');
    assert.equal(await page.locator('#demo-log-screen').isVisible(), true);
    assert.match(await page.locator('#demo-log').textContent(), /WARP/);
    await page.locator('#demo-log').press('Escape');
    await input.fill('/rules');
    await input.press('Enter');
    const editor = page.locator('#demo-editor');
    await editor.fill('domain:example.org');
    await editor.press('Control+s');
    assert.match(await page.locator('#demo-rule-notice').textContent(), /не действуют в Full WARP/);
    assert.equal(await status.textContent(), 'failed');
    await page.locator('#demo-rule-screen').screenshot({ path: resolve(output, 'current-rules-mobile.png') });
    await editor.press('Escape');
    await page.locator('#demo-retry').click();
    await awaitState('connected');
    await page.locator('#demo-reopen').click();
    assert.equal(await status.textContent(), 'connected');
    assert.match(await page.locator('#demo-output').textContent(), /уже активен/);
    await page.locator('#demo-stop').click();
    await awaitState('disconnected');
    await command('/puff');
    assert.equal(await page.locator('#demo-phrase').textContent(), 'Я вообще-то рыба. Но пакеты гоняю.');
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
    await page.locator('#copy-install').click();
    assert.equal(await page.evaluate(() => navigator.clipboard.readText()), 'sh install.sh');
    assert.equal(await page.locator('.platform-icon').count(), 3);
    await page.waitForFunction(() => [...document.querySelectorAll('.platform-icon')].every(img => img.complete && img.naturalWidth > 0));
    assert.equal(await page.locator('header nav a[href="#docs"],footer a[href="#docs"]').count(), 0);
    assert.equal(await page.locator('header nav a[href*="github.com"],footer a[href*="github.com"]').count(), 0);
    assert.deepEqual(errors, []);
    if (process.env.OPENWE_INSTALLER) {
      const file = resolve(process.env.OPENWE_INSTALLER);
      const link = page.getByRole('link', { name: 'Скачать установщик для Apple Silicon' });
      await link.waitFor();
      const [download] = await Promise.all([page.waitForEvent('download'), link.click()]);
      const digest = data => createHash('sha256').update(data).digest('hex');
      assert.equal(digest(await readFile(await download.path())), digest(await readFile(file)));
    }
    await page.locator('#install').screenshot({ path: resolve(output, 'install-mobile.png') });
    await page.setViewportSize({ width: 1440, height: 980 });
    await page.goto(origin + '/');
    await page.evaluate(() => document.fonts.ready);
    const cells = await page.locator('#demo-sprite').evaluate(sprite => {
      const probe = document.createElement('span');
      probe.style.cssText = 'position:absolute;visibility:hidden';
      probe.textContent = '00000000000000';
      sprite.parentNode.append(probe);
      const expected = probe.getBoundingClientRect().width;
      probe.remove();
      const bounds = sprite.getBoundingClientRect();
      return { width: bounds.width, expected, height: bounds.height, line: parseFloat(getComputedStyle(sprite).lineHeight) };
    });
    assert(Math.abs(cells.width - cells.expected) < 1, JSON.stringify(cells));
    assert(Math.abs(cells.height - cells.line * 6) < 1, JSON.stringify(cells));
    await page.locator('.terminal').screenshot({ path: resolve(output, 'demo-connected.png') });
    await input.focus();
    const outline = await input.evaluate(el => getComputedStyle(el).outlineStyle);
    assert.equal(outline, 'none');
    await input.fill('/');
    await input.press('ArrowDown');
    await page.locator('.terminal').screenshot({ path: resolve(output, 'demo-menu-input.png'), caret: 'initial' });
    await command('/help');
    await page.locator('.terminal').screenshot({ path: resolve(output, 'demo-help.png') });
    if (process.env.OPENWE_INSTALLER) await page.locator('#local-download').waitFor();
    await page.locator('#install').screenshot({ path: resolve(output, 'install.png') });
    await page.locator('.site-header').screenshot({ path: resolve(output, 'header.png') });
    await page.locator('footer').screenshot({ path: resolve(output, 'footer.png') });
    await writeFile(resolve(output, 'demo-grid.json'), JSON.stringify(cells, null, 2) + '\n');
    assert.deepEqual(errors, []);
    const animated = await browser.newPage({ viewport: { width: 1280, height: 900 }, reducedMotion: 'no-preference' });
    await animated.goto(origin + '/');
    const canvas = animated.locator('#wave');
    const raster = () => canvas.evaluate(el => {
      const data = el.getContext('2d').getImageData(0, 0, el.width, el.height).data;
      return data.reduce((hash, value) => Math.imul(hash ^ value, 16777619), 2166136261);
    });
    const first = await raster();
    await animated.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
    assert.notEqual(await raster(), first, 'wave must move');
    const box = await canvas.boundingBox();
    await canvas.screenshot({ path: resolve(output, 'current-wave-neutral.png') });
    await animated.mouse.move(box.x + box.width * .47, box.y + box.height * .49);
    await animated.waitForTimeout(300);
    await canvas.screenshot({ path: resolve(output, 'current-wave-pointer.png') });
    await animated.mouse.move(20, 30);
    await animated.waitForTimeout(450);
    await canvas.screenshot({ path: resolve(output, 'current-wave-recovered.png') });
    await animated.emulateMedia({ reducedMotion: 'reduce' });
    const nextPaint = () => animated.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
    await nextPaint();
    const still = await raster();
    await nextPaint();
    assert(await raster() === still, 'reduced motion must stop the wave');
    await animated.emulateMedia({ reducedMotion: 'no-preference' });
    await animated.goto(origin + '/reference/website.html');
    const referenceBox = await canvas.boundingBox();
    await canvas.screenshot({ path: resolve(output, 'reference-wave-neutral.png') });
    await animated.mouse.move(referenceBox.x + referenceBox.width * .47, referenceBox.y + referenceBox.height * .49);
    await animated.waitForTimeout(300);
    await canvas.screenshot({ path: resolve(output, 'reference-wave-pointer.png') });
    await animated.mouse.move(20, 30);
    await animated.waitForTimeout(450);
    await canvas.screenshot({ path: resolve(output, 'reference-wave-recovered.png') });
    console.log('Browser captures saved to ' + output);
  } finally {
    if (browser) await browser.close();
    await new Promise(resolve => server.close(resolve));
  }
}

main().catch(error => { console.error(error); process.exitCode = 1; });
