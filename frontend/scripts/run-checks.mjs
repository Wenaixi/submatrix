/**
 * Node-only 必跑清单 runner：按顺序用当前 Node 执行每项 args，
 * 首项非零立即以子进程退出码退出；不执行 shell 字符串，不接受命令名或 cwd 配置。
 */
import { readFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptsDir = dirname(fileURLToPath(import.meta.url));
const repoRoot = fileURLToPath(new URL('../../', import.meta.url));

function fail(message) {
  console.error(`required checks: ${message}`);
  process.exit(1);
}

const argv = process.argv.slice(2);
let manifestPath = join(scriptsDir, 'checks.json');
if (argv.length > 0) {
  if (argv.length !== 2 || argv[0] !== '--manifest' || argv[1].trim() === '') {
    fail('用法: node frontend/scripts/run-checks.mjs [--manifest <path>]');
  }
  manifestPath = argv[1];
}

let manifest;
try {
  manifest = JSON.parse(readFileSync(manifestPath, 'utf8'));
} catch (error) {
  fail(`无法读取清单 ${manifestPath}: ${error.message}`);
}

const required = manifest?.required;
if (!manifest || typeof manifest !== 'object' || !Array.isArray(required) || required.length === 0) {
  fail('manifest.required 必须是非空数组');
}

const ids = new Set();
for (const item of required) {
  if (!item || typeof item !== 'object' || Array.isArray(item)) fail('清单项必须是对象');
  if (typeof item.id !== 'string' || item.id.trim() === '') fail('清单项 id 必须是非空字符串');
  if (ids.has(item.id)) fail(`清单 id 重复: ${item.id}`);
  ids.add(item.id);
  if (
    !Array.isArray(item.args) ||
    item.args.length === 0 ||
    item.args.some((arg) => typeof arg !== 'string' || arg.trim() === '')
  ) {
    fail(`清单项 ${item.id} 的 args 必须是非空字符串数组`);
  }
}

let passed = 0;
for (const item of required) {
  console.log(`required check: ${item.id}`);
  const result = spawnSync(process.execPath, item.args, {
    cwd: repoRoot,
    shell: false,
    stdio: 'inherit',
  });
  if (result.status !== 0) {
    console.error(`required check failed: ${item.id}`);
    process.exit(result.status ?? 1);
  }
  passed++;
}
console.log(`required checks: ${passed}/${required.length} passed`);
