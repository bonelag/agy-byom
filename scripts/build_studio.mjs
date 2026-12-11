#!/usr/bin/env node
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const ROOT = path.resolve(__dirname, '..');
const STUDIO_DIR = path.join(ROOT, 'plugin', 'sidecars', 'byom_studio');
const SRC_DIR = path.join(STUDIO_DIR, 'src');

const EN_PATH = path.join(SRC_DIR, 'en.json');
const VI_PATH = path.join(SRC_DIR, 'vi.json');
const TMPL_PATH = path.join(SRC_DIR, 'ui.tmpl.html');
const OUT_PATH = path.join(STUDIO_DIR, 'ui.html');

const HEADER_COMMENT =
  '<!-- Generated from plugin/sidecars/byom_studio/src/ by scripts/build_studio.mjs — edit src/ and run make sync-plugin -->';
const I18N_MARKER = '/* __I18N_DATA__ */';
const HASH_KEY_RE = /^(?:static|dynamic)\.[0-9a-f]{8,}$/;

function loadLocale(filePath, name) {
  let raw;
  try {
    raw = fs.readFileSync(filePath, 'utf8');
  } catch (err) {
    throw new Error(`Failed to read ${name} (${filePath}): ${err.message}`);
  }
  let parsed;
  try {
    parsed = JSON.parse(raw);
  } catch (err) {
    throw new Error(`Invalid JSON in ${name} (${filePath}): ${err.message}`);
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error(`${name} must be a flat JSON object mapping keys to strings`);
  }
  const sorted = {};
  for (const key of Object.keys(parsed).sort()) {
    const val = parsed[key];
    if (typeof val !== 'string') {
      throw new Error(`${name} key "${key}" has non-string value (${typeof val})`);
    }
    if (HASH_KEY_RE.test(key)) {
      throw new Error(`${name} contains disallowed hash key "${key}"`);
    }
    sorted[key] = val;
  }
  return sorted;
}

function extractPlaceholders(str) {
  const vars = new Set();
  for (const m of str.matchAll(/\{([a-zA-Z0-9_]+)\}/g)) {
    vars.add(m[1]);
  }
  return [...vars].sort();
}

function validateLocales(en, vi) {
  const errors = [];
  const enKeys = new Set(Object.keys(en));
  const viKeys = new Set(Object.keys(vi));

  for (const k of enKeys) {
    if (!viKeys.has(k)) {
      errors.push(`Key "${k}" exists in en.json but is missing from vi.json`);
    }
  }
  for (const k of viKeys) {
    if (!enKeys.has(k)) {
      errors.push(`Key "${k}" exists in vi.json but is missing from en.json`);
    }
  }
  for (const k of enKeys) {
    if (!viKeys.has(k)) continue;
    const enVars = extractPlaceholders(en[k]);
    const viVars = extractPlaceholders(vi[k]);
    if (JSON.stringify(enVars) !== JSON.stringify(viVars)) {
      errors.push(
        `Placeholder mismatch for "${k}": en=[${enVars.join(', ')}] vs vi=[${viVars.join(', ')}]`,
      );
    }
  }
  return errors;
}

function extractTemplateKeys(tmpl) {
  const scriptMatches = [...tmpl.matchAll(/<script>([\s\S]*?)<\/script>/g)];
  if (scriptMatches.length !== 1) {
    throw new Error(`Expected exactly 1 inline <script>...</script> block in ui.tmpl.html, found ${scriptMatches.length}`);
  }
  const scriptStart = scriptMatches[0].index;
  const scriptBody = scriptMatches[0][1];
  const htmlPart = tmpl.slice(0, scriptStart);

  const htmlRefs = new Set();
  const attrRe = /\bdata-i18n(?:-(?:placeholder|title|aria-label))?\s*=\s*(["'])([^"']+)\1/g;
  for (const m of htmlPart.matchAll(attrRe)) {
    htmlRefs.add(m[2]);
  }

  const jsRefs = new Set();
  const tCallRe = /(?<![A-Za-z0-9_.$])t\(\s*(['"])([^'"\\]+)\1/g;
  for (const m of scriptBody.matchAll(tCallRe)) {
    jsRefs.add(m[2]);
  }

  // Ensure no dynamic t(expr) calls slip in (outside `function t(key, vars)` definition).
  const dynamicCallRe = /(?<![A-Za-z0-9_.$])t\(\s*(?!['"]|key\b)/g;
  for (const m of scriptBody.matchAll(dynamicCallRe)) {
    const snippet = scriptBody.slice(m.index, m.index + 40).replace(/\s+/g, ' ');
    throw new Error(`Dynamic t(...) call is not allowed in ui.tmpl.html <script>: ${snippet}`);
  }

  return new Set([...htmlRefs, ...jsRefs]);
}

function compileStudio(tmpl, en, vi) {
  const markerMatches = tmpl.split(I18N_MARKER);
  if (markerMatches.length !== 2) {
    throw new Error(`Expected exactly 1 "${I18N_MARKER}" marker in ui.tmpl.html, found ${markerMatches.length - 1}`);
  }
  if (!tmpl.startsWith('<!DOCTYPE html>\n')) {
    throw new Error('ui.tmpl.html must start with "<!DOCTYPE html>\\n"');
  }
  const payload = JSON.stringify({ en, vi }, null, 2).replace(/</g, '\\u003c');
  const injected = `const I18N = ${payload};`;
  let out = tmpl.replace(I18N_MARKER, () => injected);
  out = `<!DOCTYPE html>\n${HEADER_COMMENT}\n${out.slice('<!DOCTYPE html>\n'.length)}`;
  return out;
}

function run() {
  const checkOnly = process.argv.includes('--check');
  const en = loadLocale(EN_PATH, 'en.json');
  const vi = loadLocale(VI_PATH, 'vi.json');
  const tmpl = fs.readFileSync(TMPL_PATH, 'utf8');

  const errors = validateLocales(en, vi);
  const referenced = extractTemplateKeys(tmpl);
  const defined = new Set(Object.keys(en));

  for (const key of referenced) {
    if (HASH_KEY_RE.test(key)) {
      errors.push(`Template references disallowed hash key "${key}"`);
    }
    if (!defined.has(key)) {
      errors.push(`Undefined i18n key referenced in ui.tmpl.html: "${key}"`);
    }
  }
  for (const key of defined) {
    if (!referenced.has(key)) {
      errors.push(`Dead/unused i18n key in locale JSON: "${key}"`);
    }
  }

  const compiled = compileStudio(tmpl, en, vi);

  if (checkOnly) {
    let existing = '';
    try {
      existing = fs.readFileSync(OUT_PATH, 'utf8');
    } catch (err) {
      errors.push(`Missing generated ui.html (${OUT_PATH}): ${err.message}`);
    }
    if (existing && existing !== compiled) {
      errors.push('plugin/sidecars/byom_studio/ui.html is out of date with src/ (run node scripts/build_studio.mjs or make sync-plugin)');
    }
    if (errors.length > 0) {
      console.error('Studio i18n check failed:');
      for (const e of errors) console.error('  - ' + e);
      process.exit(1);
    }
    console.log(`Studio i18n check passed (${defined.size} keys verified across en/vi/template/ui.html).`);
    return;
  }

  if (errors.length > 0) {
    console.error('Studio i18n build failed:');
    for (const e of errors) console.error('  - ' + e);
    process.exit(1);
  }

  fs.writeFileSync(OUT_PATH, compiled, 'utf8');
  console.log(`Built ${path.relative(ROOT, OUT_PATH)} (${defined.size} i18n keys).`);
}

try {
  run();
} catch (err) {
  console.error(err.message || err);
  process.exit(1);
}
