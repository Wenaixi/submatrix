/**
 * 必跑清单守卫：校验 checks.json 覆盖前端全部检查脚本与 Worker 行为测试，
 * 并通过真实 runner 的 --manifest 验证失败注入与非法清单处理。
 */
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptsDir = dirname(fileURLToPath(import.meta.url));
const repoRoot = fileURLToPath(new URL('../../', import.meta.url));
const manifestPath = join(scriptsDir, 'checks.json');
const runnerPath = join(scriptsDir, 'run-checks.mjs');
const workerTarget = 'doc/cloudflare/worker_test.mjs';
const failures = [];
const fail = (message) => failures.push(message);

function validateEntry(item) {
  if (!item || typeof item !== 'object' || Array.isArray(item)) return '清单项必须是对象';
  if (typeof item.id !== 'string' || item.id.trim() === '') return '清单项 id 必须是非空字符串';
  if (
    !Array.isArray(item.args) ||
    item.args.length === 0 ||
    item.args.some((arg) => typeof arg !== 'string' || arg.trim() === '')
  ) {
    return `清单项 ${item.id} 的 args 必须是非空字符串数组`;
  }
  if (item.args[0].startsWith('--') && item.args.length < 2) {
    return `清单项 ${item.id} 以 -- 开头但缺少目标路径`;
  }
  return '';
}

function targetOf(item) {
  return item.args[0].startsWith('--') ? item.args[1] : item.args[0];
}

const checkTargets = readdirSync(scriptsDir, { withFileTypes: true })
  .filter((entry) => entry.isFile() && entry.name.startsWith('check-') && entry.name.endsWith('.mjs'))
  .map((entry) => `frontend/scripts/${entry.name}`)
  .sort();

const expected = new Set([...checkTargets, workerTarget]);
const targetCounts = new Map();
let requiredCount = 0;
let tmpDir = '';

try {
  let raw;
  try {
    raw = JSON.parse(readFileSync(manifestPath, 'utf8'));
  } catch (error) {
    fail(`无法读取清单 ${manifestPath}: ${error.message}`);
  }

  if (raw !== undefined) {
    if (!raw || typeof raw !== 'object' || !Array.isArray(raw.required) || raw.required.length === 0) {
      fail('checks.json 的 required 必须是非空数组');
    } else {
      requiredCount = raw.required.length;
      const ids = new Set();
      for (const item of raw.required) {
        const invalid = validateEntry(item);
        if (invalid) {
          fail(invalid);
          continue;
        }
        if (ids.has(item.id)) fail(`清单 id 重复: ${item.id}`);
        ids.add(item.id);
        const target = targetOf(item);
        targetCounts.set(target, (targetCounts.get(target) ?? 0) + 1);
      }
      for (const target of expected) {
        const count = targetCounts.get(target) ?? 0;
        if (count === 0) fail(`清单缺少必须目标: ${target}`);
        if (count > 1) fail(`清单目标重复 ${count} 次: ${target}`);
      }
      for (const target of targetCounts.keys()) {
        if (!expected.has(target)) fail(`清单包含未知目标: ${target}`);
      }
      const workerCount = targetCounts.get(workerTarget) ?? 0;
      if (workerCount !== 1) fail(`Worker 行为测试必须恰好出现一次，实际 ${workerCount} 次`);
    }
  }

  tmpDir = mkdtempSync(join(tmpdir(), 'submatrix-required-'));
  let seq = 0;
  const runWithManifest = (value) => {
    const file = join(tmpDir, `manifest-${++seq}.json`);
    writeFileSync(file, JSON.stringify(value));
    const result = spawnSync(process.execPath, [runnerPath, '--manifest', file], {
      cwd: repoRoot,
      encoding: 'utf8',
    });
    return { ...result, output: `${result.stdout ?? ''}${result.stderr ?? ''}` };
  };

  const injected = runWithManifest({
    required: [
      { id: 'ok', args: ['-e', 'process.exit(0)'] },
      { id: 'must-fail', args: ['-e', 'process.exit(7)'] },
    ],
  });
  if (injected.error) fail(`无法启动 runner: ${injected.error.message}`);
  if (injected.status !== 7) fail(`失败注入应返回 7，实际 ${injected.status ?? 'null'}`);
  if (!injected.output.includes('ok')) fail('失败注入输出缺少 ok');
  if (!injected.output.includes('must-fail')) fail('失败注入输出缺少 must-fail');

  const empty = runWithManifest({ required: [] });
  if (empty.status === 0) fail('空 required 清单应非零退出，实际 0');

  const duplicated = runWithManifest({
    required: [
      { id: 'dup', args: ['-e', 'process.exit(0)'] },
      { id: 'dup', args: ['-e', 'process.exit(0)'] },
    ],
  });
  if (duplicated.status === 0) fail('重复 id 清单应非零退出，实际 0');

  const missingPath = join(tmpDir, 'does-not-exist.json');
  const missing = spawnSync(process.execPath, [runnerPath, '--manifest', missingPath], {
    cwd: repoRoot,
    encoding: 'utf8',
  });
  if (missing.status === 0) fail('缺失 manifest 文件应非零退出，实际 0');
} finally {
  if (tmpDir) rmSync(tmpDir, { recursive: true, force: true });
}

if (failures.length > 0) {
  console.error('必跑清单守卫失败：');
  for (const failure of failures) console.error('  - ' + failure);
  process.exit(1);
}
console.log(`必跑清单守卫通过：${requiredCount} 项目标完整，失败注入与非法清单均按预期拒绝`);
