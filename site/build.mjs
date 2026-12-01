import { copyFile, mkdir, readFile, rm, writeFile } from 'node:fs/promises';

const at = path => new URL(path, import.meta.url);
const release = JSON.parse(await readFile(at('release.json'), 'utf8'));
const escape = value => value.replace(/[&"<>]/g, character =>
  ({ '&': '&amp;', '"': '&quot;', '<': '&lt;', '>': '&gt;' })[character]);
function publicURL(value, label) {
  if (value == null) return null;
  const url = new URL(value);
  if (url.protocol !== 'https:' || url.username || url.password || url.hash ||
      !/^[a-zA-Z0-9.:/_~-]+$/.test(url.href)) {
    throw new Error(`${label}: ожидается публичный HTTPS-адрес без специальных символов`);
  }
  return url.href;
}

const site = publicURL(release.site, 'Адрес сайта');
const repository = publicURL(release.repository, 'Репозиторий');
const platforms = ['macOS', 'Windows', 'Linux'];
let html = await readFile(at('index.html'), 'utf8');
let metadata = '';
if (site) {
  metadata += `<link rel="canonical" href="${escape(site)}">\n<meta property="og:url" content="${escape(site)}">\n`;
  const image = await readFile(at('openwe-og-final.png')).catch(error => {
    if (error.code === 'ENOENT') {
      throw new Error('Для публичного адреса сайта нужен утверждённый openwe-og-final.png');
    }
    throw error;
  });
  if (image.length < 24 || image.toString('hex', 0, 8) !== '89504e470d0a1a0a' ||
      image.readUInt32BE(16) !== 1200 || image.readUInt32BE(20) !== 630) {
    throw new Error('Open Graph: ожидается утверждённый PNG 1200×630');
  }
  const imageURL = escape(new URL('openwe-og-final.png', site).href);
  metadata += `<meta property="og:image" content="${imageURL}">
<meta property="og:image:width" content="1200">
<meta property="og:image:height" content="630">
<meta property="og:image:type" content="image/png">
<meta property="og:image:alt" content="Openwe, пиксельный Паф. Telegram, Discord, YouTube. Одна команда, автозапуск, бесплатно.">
<meta name="twitter:image" content="${imageURL}">`;
}
html = html.replace('<!-- RELEASE_METADATA -->', metadata);
if (repository) {
  html = html.replace(/<button([^>]*?) disabled title="Адрес репозитория пока не задан">GitHub ↗<\/button>/g,
    (_, attrs) => `<a${attrs} href="${escape(repository)}">GitHub ↗</a>`);
}
for (const platform of platforms) {
  const url = publicURL(release.installers?.[platform], platform);
  html = html.replace(`${platform}:{url:null,`, `${platform}:{url:${JSON.stringify(url)},`);
}
if (!/^\d+\.\d+\.\d+$/.test(release.appVersion ?? '')) {
  throw new Error('release.json: укажите версию Openwe для демонстрации');
}
const commands = await readFile(at('assets/commands.js'), 'utf8');
const versionLine = /^const OPENWE_DEMO_VERSION = .*;$/m;
if (!versionLine.test(commands)) throw new Error('В реестре команд отсутствует версия Openwe');
await mkdir(at('dist/assets/'), { recursive: true });
await writeFile(at('dist/assets/commands.js'), commands.replace(
  versionLine, `const OPENWE_DEMO_VERSION = ${JSON.stringify(release.appVersion)};`));
await writeFile(at('dist/index.html'), html);
await copyFile(at('terminal.html'), at('dist/terminal.html'));
await copyFile(at('puff.svg'), at('dist/puff.svg'));
if (site) await copyFile(at('openwe-og-final.png'), at('dist/openwe-og-final.png'));
else await rm(at('dist/openwe-og-final.png'), { force: true });

const { sprite, palettes, terminalCellWidth } = JSON.parse(await readFile(at('assets/installer-puff.json'), 'utf8'));
const styles = JSON.parse(await readFile(at('assets/terminal-styles.json'), 'utf8'));
const rgb = hex => hex.slice(1).match(/../g).map(value => parseInt(value, 16)).join(';');
function terminalDesign(template, escape) {
  const pixel = ' '.repeat(terminalCellWidth);
  const puff = sprite.map(row => Array.from(row, value => value === '.' ? pixel :
    escape + '[48;2;' + rgb(palettes.processing[Number(value)]) + 'm' + pixel + escape + '[0m').join('')).join('\n');
  return template.replace('__OW_PUFF__', () => puff).replace(/__OW_(ACTIVE|SUCCESS|FAILURE|IDLE)_(DARK|LIGHT|MARKER)__/g,
    (_, key, field) => field === 'MARKER' ? styles[key.toLowerCase()].marker : rgb(styles[key.toLowerCase()][field.toLowerCase()]));
}
const unix = await readFile(at('public/install.sh'), 'utf8');
await writeFile(at('dist/install.sh'), terminalDesign(unix, '\\033'));
const windows = terminalDesign(await readFile(at('public/install-windows.ps1'), 'utf8'), '~');
const wrapper = await readFile(at('public/windows-wrapper.cmd.in'), 'utf8');
await writeFile(at('dist/install.cmd'),
  wrapper.trimEnd().replace(/\r?\n/g, '\r\n') +
  '\r\n::OW_BOOTSTRAP ' + Buffer.from(windows).toString('base64') + '\r\n');
