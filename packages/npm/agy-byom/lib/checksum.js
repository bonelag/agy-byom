'use strict';
const crypto = require('node:crypto');
const fs = require('node:fs');

// Finds the SHA-256 for `asset` in SHA256SUMS.txt ("<hex>  <name>" or
// "<hex> *<name>"), tolerating a BOM and CRLF line endings.
function parseSums(text, asset) {
  const clean = String(text).replace(/^﻿/, '');
  for (const raw of clean.split(/\r?\n/)) {
    const line = raw.trim();
    if (!line) continue;
    const m = /^([0-9a-fA-F]{64})\s+\*?(.+)$/.exec(line);
    if (m && m[2].trim() === asset) return m[1].toLowerCase();
  }
  return null;
}

function sha256File(file) {
  return new Promise((resolve, reject) => {
    const h = crypto.createHash('sha256');
    fs.createReadStream(file).on('data', (d) => h.update(d)).on('error', reject).on('end', () => resolve(h.digest('hex')));
  });
}

module.exports = { parseSums, sha256File };
