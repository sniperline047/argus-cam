import test from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync, existsSync } from 'node:fs';
import { join, dirname, resolve, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../../../web/src');

function files(dir) {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = join(dir, e.name);
    if (e.isDirectory()) return files(p);
    return e.name.endsWith('.js') ? [p] : [];
  });
}

function stripComments(src) {
  return src.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:'"`])\/\/.*$/gm, '$1');
}

function exportsOf(src) {
  const names = new Set();
  for (const m of src.matchAll(/export\s+(?:async\s+)?(?:function\*?|class|const|let|var)\s+([A-Za-z_$][\w$]*)/g)) names.add(m[1]);
  for (const m of src.matchAll(/export\s*\{([^}]*)\}/g)) {
    for (const part of m[1].split(',')) {
      const name = part.trim().split(/\s+as\s+/).pop();
      if (name) names.add(name);
    }
  }
  if (/export\s+default\b/.test(src)) names.add('default');
  return names;
}

function importsOf(src) {
  const out = [];
  for (const m of src.matchAll(/import\s+([\s\S]*?)\s+from\s+['"]([^'"]+)['"]/g)) {
    const clause = m[1];
    const names = [];
    const braces = /\{([^}]*)\}/.exec(clause);
    if (braces) {
      for (const part of braces[1].split(',')) {
        const name = part.trim().split(/\s+as\s+/)[0];
        if (name) names.push(name);
      }
    }
    if (/^[A-Za-z_$][\w$]*\s*(,|$)/.test(clause.trim())) names.push('default');
    out.push({ path: m[2], names });
  }
  for (const m of src.matchAll(/import\s+['"]([^'"]+)['"]/g)) out.push({ path: m[1], names: [] });
  for (const m of src.matchAll(/import\(\s*['"]([^'"]+)['"]\s*\)/g)) out.push({ path: m[1], names: [] });
  return out;
}

test('every relative import names a file that exists and exports what is imported', () => {
  const all = files(root);
  assert.ok(all.length > 10, 'found the page modules');
  const problems = [];
  for (const file of all) {
    const src = stripComments(readFileSync(file, 'utf8'));
    for (const imp of importsOf(src)) {
      if (imp.path.startsWith('/')) continue;
      const target = resolve(dirname(file), imp.path);
      const where = `${relative(root, file)} → ${imp.path}`;
      if (!existsSync(target)) {
        problems.push(`${where}: file not found`);
        continue;
      }
      const exported = exportsOf(stripComments(readFileSync(target, 'utf8')));
      for (const name of imp.names) if (!exported.has(name)) problems.push(`${where}: "${name}" is not exported`);
    }
  }
  assert.deepEqual(problems, []);
});

test('the check itself notices a missing export', () => {
  const exported = exportsOf("export function formatTime() {}\nexport const a = 1;\nexport { b as c };");
  assert.deepEqual([...exported].sort(), ['a', 'c', 'formatTime']);
  const imps = importsOf("import { formatTime, limitMessage } from '../format.js';\nimport './x.js';\nawait import('./y.js');");
  assert.deepEqual(imps[0], { path: '../format.js', names: ['formatTime', 'limitMessage'] });
  assert.equal(imps[0].names.filter((n) => !exported.has(n)).join(), 'limitMessage');
  assert.equal(imps.length, 3);
});

test('no text a person can read names a settings file, a setting key, an internal program or a menu route', () => {
  const words = /settings file|CLOUD_|\bntfy\b|webhook|go2rtc|ONVIF|RTSP|from your phone|Settings\s*(›|>|→)|\.env\b/i;
  const problems = [];
  for (const file of files(root)) {
    const src = stripComments(readFileSync(file, 'utf8'));
    for (const m of src.matchAll(/(['"`])((?:\\.|(?!\1)[^\\])*)\1/g)) {
      const text = m[2];
      if (!/\s/.test(text) || !/[A-Za-z]{3}/.test(text)) continue;
      if (words.test(text)) problems.push(`${relative(root, file)}: ${text}`);
    }
  }
  assert.deepEqual(problems, []);
});
