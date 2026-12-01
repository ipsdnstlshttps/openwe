import { readFileSync, writeFileSync } from 'node:fs';

const root = new URL('../', import.meta.url);
const read = path => readFileSync(new URL(path, root), 'utf8');
const registry = JSON.parse(read('internal/ui/commands.json')).filter(entry => entry.command !== '/update');
const version = read('internal/ui/banner.go').match(/var AppVersion = "([^"]+)"/)?.[1];
if (!version) throw new Error('Openwe version not found');
const output = 'const OPENWE_COMMANDS = ' + JSON.stringify(registry, null, 2) + ';\n' +
  'const OPENWE_DEMO_VERSION = ' + JSON.stringify(version) + ';\n';
const target = new URL('site/assets/commands.js', root);
if (process.argv.includes('--check')) {
  if (readFileSync(target, 'utf8') !== output) throw new Error('Run node scripts/sync-web-demo.mjs');
} else {
  writeFileSync(target, output);
}
