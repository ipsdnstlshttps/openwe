import { readFileSync, writeFileSync } from 'node:fs';

const root = new URL('../', import.meta.url);
const read = path => readFileSync(new URL(path, root), 'utf8');
const registry = JSON.parse(read('internal/ui/commands.json')).filter(entry => entry.command !== '/update');
const version = read('internal/ui/banner.go').match(/var AppVersion = "([^"]+)"/)?.[1];
if (!version) throw new Error('Openwe version not found');
const output = 'const OPENWE_COMMANDS = ' + JSON.stringify(registry, null, 2) + ';\n' +
  'const OPENWE_DEMO_VERSION = ' + JSON.stringify(version) + ';\n';
const outputs = {
  'site/assets/commands.js': output,
  'site/assets/terminal-styles.json': read('internal/ui/terminal_styles.json'),
  'site/assets/installer-puff.json': read('internal/ui/puff.json'),
};
for (const [path, content] of Object.entries(outputs)) {
  const target = new URL(path, root);
  if (process.argv.includes('--check')) {
    if (readFileSync(target, 'utf8') !== content) throw new Error('Run node scripts/sync-web-demo.mjs');
  } else {
    writeFileSync(target, content);
  }
}
