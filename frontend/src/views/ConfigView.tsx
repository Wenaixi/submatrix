import React, { useState, useEffect, useMemo } from 'react';
import { getConfig, saveConfig } from '../api/client';
import { Save, RefreshCw, Code2, Settings, ChevronDown, ChevronRight } from 'lucide-react';
import { useToast } from '../components/Toast';
import { InfoTooltip } from '../components/InfoTooltip';

// 常用设置项定义：key 对应 config.yaml 的顶层键，type 决定输入控件
interface QuickSetting {
  key: string;
  label: string;
  /** 一句话说明这个参数做什么 */
  text: string;
  /** 可选的一句实用提示，只在真有可操作建议时才写 */
  hint?: string;
  type: 'text' | 'number' | 'boolean';
  unit?: string;
}

// 分组展示常用项，避免一次性铺满
const QUICK_GROUPS: { title: string; items: QuickSetting[] }[] = [
  {
    title: '服务与访问',
    items: [
      {
        key: 'api-key', label: 'API 密钥', type: 'text',
        text: '访问 WebUI、订阅链接和接口都要带这个密钥。',
        hint: '留空会自动生成一个，可在终端日志里看到。',
      },
      {
        key: 'listen-port', label: '监听端口', type: 'text', unit: '端口',
        text: 'WebUI 和订阅服务共用的端口。',
        hint: '改了要重启程序才生效。',
      },
      {
        key: 'enable-web-ui', label: '启用 WebUI', type: 'boolean',
        text: '关掉后没有网页界面，只能用命令行和订阅接口。',
      },
    ],
  },
  {
    title: '检测参数',
    items: [
      {
        key: 'concurrent', label: '全局并发数', type: 'number', unit: '个',
        text: '同一时刻最多测几个节点，也用作拉取订阅和自动算测活并发的基准。',
        hint: '默认 10，最大 100；调太大会拖垮本机网络。',
      },
      {
        key: 'download-timeout', label: '测速超时', type: 'number', unit: '秒',
        text: '单个节点下载测速最多跑多久。',
        hint: '默认 10 秒。',
      },
    ],
  },
  {
    title: '调度与订阅',
    items: [
      {
        key: 'cron-expression', label: '定时检测计划', type: 'text',
        text: '按 cron 表达式定时跑检测，填了它就会盖住下面的检测间隔。',
        hint: '例如 0 2 * * * 表示每天凌晨 2 点。',
      },
      {
        key: 'check-interval', label: '检测间隔', type: 'number', unit: '分钟',
        text: '没填 cron 时，每隔多少分钟跑一次检测。',
        hint: '填 1 到 60 按 60 分钟算；填 0 或空则按 2880 分钟（两天）。',
      },
      {
        key: 'speed-test-url', label: '测速地址', type: 'text',
        text: '下载测速用的文件地址，填 random 会从内置地址里随机挑一个。',
        hint: '留空会整组关掉测速，只做连通测活。',
      },
    ],
  },
  // 组级命名/检测参数已下放到 GroupsView 的组编辑卡片，此处只保留影响整机的全局项
];

// 从 YAML 文本中读取某个顶层标量的当前值（只处理简单 key: value 行）
// 注意：配置文件在 Windows 下是 CRLF 行尾，split('\n') 后每行末尾残留 \r。
// 正则里 . 不匹配 \r，若用 (.*)$ 会整行匹配失败（表现为所有输入框读不到值），
// 因此用非贪婪 (.*?) + \s*\r?$ 显式容忍行尾回车。
function readYamlValue(content: string, key: string): string {
  const lines = content.split('\n');
  for (const line of lines) {
    // 顶层键（不能有前导空格），形如 key: value 或 key: "value"
    const m = line.match(/^([A-Za-z0-9_-]+):\s*(.*?)\s*\r?$/);
    if (m && m[1] === key) {
      return m[2].replace(/^["']|["']$/g, '').replace(/\s+#.*$/, '').trim();
    }
  }
  return '';
}

// 在 YAML 文本中写入某个顶层标量；不存在则追加到末尾
// 改写时保留下该行原有的行尾符，避免把 CRLF 文件局部改成 LF 造成混用。
function writeYamlValue(content: string, key: string, raw: string, type: string): string {
  const lines = content.split('\n');
  // text 类型的值一律加双引号：
  // 裸写时 URL 里的 # 会被 YAML 当成注释起始符，整段值被截断
  // （组间引用常用的 /group/x/all.yaml#tag 就踩这个坑）。
  // boolean/number 保持裸写，否则 YAML 会把 "true" 当成字符串而非布尔。
  const needsQuote = type === 'text';
  // 双引号字符串里反斜杠本身也是转义字符（Windows 路径 C:\Users 会被吞），
  // 必须先转义反斜杠再转义双引号，顺序不能反。
  const value = needsQuote
    ? `"${raw.replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`
    : raw;
  let found = false;

  for (let i = 0; i < lines.length; i++) {
    const m = lines[i].match(/^([A-Za-z0-9_-]+):/);
    if (m && m[1] === key) {
      const cr = lines[i].endsWith('\r') ? '\r' : '';
      lines[i] = `${key}: ${value}${cr}`;
      found = true;
      break;
    }
  }
  if (!found) {
    lines.push(`${key}: ${value}`);
  }
  return lines.join('\n');
}

export const ConfigView: React.FC = () => {
  const { showToast } = useToast();
  const [yamlContent, setYamlContent] = useState('');
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [dirty, setDirty] = useState(false);

  const loadConfig = async () => {
    setLoading(true);
    try {
      const res = await getConfig();
      setYamlContent(res.content || '');
      setDirty(false);
    } catch (e: any) {
      showToast(`加载配置失败: ${e.message}`, true);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    loadConfig();
  }, []);

  const handleSave = async () => {
    setSaving(true);
    try {
      await saveConfig(yamlContent);
      setDirty(false);
      showToast("配置文件已成功保存并即时热重载");
    } catch (e: any) {
      showToast(`保存失败: ${e.message}`, true);
    } finally {
      setSaving(false);
    }
  };

  // 常用项改动：直接改 YAML 文本，保持单一数据源
  const updateQuick = (s: QuickSetting, value: string) => {
    setYamlContent(prev => writeYamlValue(prev, s.key, value, s.type));
    setDirty(true);
  };

  // 把配置键转成稳定的 DOM id，让 label 与控件通过 htmlFor 关联
  const fieldId = (key: string) => `cfg-${key}`;

  // 预计算各常用项的当前值（避免每次渲染扫描全文本）
  const quickValues = useMemo(() => {
    const out: Record<string, string> = {};
    for (const g of QUICK_GROUPS) {
      for (const it of g.items) {
        out[it.key] = readYamlValue(yamlContent, it.key);
      }
    }
    return out;
  }, [yamlContent]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '20px' }}>
      {/* 顶部操作条 */}
      <div style={{
        padding: '16px 20px',
        background: 'var(--surface-2)',
        border: '1px solid var(--border)',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'space-between',
        flexWrap: 'wrap',
        gap: '12px'
      }}>
        <div>
          <h2 style={{ fontSize: '18px', fontWeight: 500, color: 'var(--text-primary)' }}>
            设置
          </h2>
          <p style={{ fontSize: '13px', color: 'var(--text-secondary)', marginTop: '2px' }}>
            常用项直接修改，进阶项展开底层配置编辑。所有改动点「保存」后立即生效。
          </p>
        </div>

        <div style={{ display: 'flex', gap: '8px', alignItems: 'center' }}>
          {dirty && <span style={{ fontSize: '12px', color: 'var(--warning, #d97706)' }}>有未保存的改动</span>}
          <button onClick={loadConfig} className="btn-ghost" disabled={loading}>
            <RefreshCw size={13} aria-hidden="true" className={loading ? "animate-spin" : ""} /> 重载
          </button>
          <button onClick={handleSave} className="btn-primary" disabled={saving || !dirty}>
            <Save size={13} /> {saving ? "保存中..." : "保存配置"}
          </button>
        </div>
      </div>

      {/* 常用设置表单 */}
      {QUICK_GROUPS.map(group => (
        <div key={group.title} style={{
          background: 'var(--surface-2)',
          border: '1px solid var(--border)',
          padding: '18px 20px'
        }}>
          <div style={{
            display: 'flex',
            alignItems: 'center',
            gap: '8px',
            marginBottom: '14px',
            paddingBottom: '10px',
            borderBottom: '1px solid var(--border)'
          }}>
            <Settings size={15} style={{ color: 'var(--text-secondary)' }} />
            <span style={{ fontSize: '14px', fontWeight: 500, color: 'var(--text-primary)' }}>{group.title}</span>
          </div>

          <div style={{
            display: 'grid',
            gridTemplateColumns: 'repeat(auto-fit, minmax(320px, 1fr))',
            gap: '16px'
          }}>
            {group.items.map(item => {
              const raw = quickValues[item.key] ?? '';
              return (
                <div key={item.key} style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '2px', fontSize: '13px', color: 'var(--text-primary)' }}>
                    <label htmlFor={fieldId(item.key)} style={{ cursor: 'default' }}>
                      {item.label}
                    </label>
                    {item.unit && <span style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>({item.unit})</span>}
                    <InfoTooltip title={item.label} text={item.text} hint={item.hint} />
                  </div>

                  {item.type === 'boolean' ? (
                    <button
                      id={fieldId(item.key)}
                      aria-pressed={raw === 'true'}
                      onClick={() => updateQuick(item, raw === 'true' ? 'false' : 'true')}
                      style={{
                        alignSelf: 'flex-start',
                        padding: '5px 14px',
                        fontSize: '12px',
                        border: '1px solid var(--border)',
                        background: raw === 'true' ? 'var(--accent, #2563eb)' : 'var(--surface-1)',
                        color: raw === 'true' ? '#fff' : 'var(--text-secondary)',
                        cursor: 'pointer'
                      }}
                    >
                      {raw === 'true' ? '已开启' : '已关闭'}
                    </button>
                  ) : (
                    <input
                      id={fieldId(item.key)}
                      type={item.type === 'number' ? 'number' : 'text'}
                      aria-label={item.label ?? item.key}
                      value={raw}
                      onChange={(e) => updateQuick(item, e.target.value)}
                      style={{
                        padding: '7px 10px',
                        fontSize: '13px',
                        fontFamily: 'var(--font-mono)',
                        border: '1px solid var(--border)',
                        background: 'var(--surface-1)',
                        color: 'var(--text-primary)'
                      }}
                    />
                  )}
                </div>
              );
            })}
            {group.title === '服务与访问' && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '2px', fontSize: '13px', color: 'var(--text-primary)' }}>
                  <span>当前访问地址</span>
                  <InfoTooltip
                    title="当前访问地址"
                    text="由浏览器自动识别，订阅直链和分享链接都按它生成。"
                    hint="后台自己拉组间引用时走 127.0.0.1 加监听端口，不经过这个域名。"
                  />
                </div>
                <span style={{ padding: '7px 10px', fontSize: '13px', fontFamily: 'var(--font-mono)', border: '1px solid var(--border)', background: 'var(--surface-0)', color: 'var(--text-primary)', wordBreak: 'break-all' }}>
                  {window.location.origin}
                </span>
              </div>
            )}
          </div>
        </div>
      ))}

      {/* 进阶：YAML 编辑器折叠区 */}
      <div style={{
        background: 'var(--surface-2)',
        border: '1px solid var(--border)',
        display: 'flex',
        flexDirection: 'column'
      }}>
        <button
          onClick={() => setShowAdvanced(v => !v)}
          style={{
            padding: '12px 16px',
            background: 'var(--surface-1)',
            border: 'none',
            borderBottom: showAdvanced ? '1px solid var(--border)' : 'none',
            display: 'flex',
            alignItems: 'center',
            gap: '8px',
            fontSize: '13px',
            color: 'var(--text-secondary)',
            cursor: 'pointer',
            textAlign: 'left'
          }}
        >
          {showAdvanced ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}
          <Code2 size={14} aria-hidden="true" />
          <span>进阶：直接编辑 config.yaml</span>
          <span style={{ fontSize: '11px', opacity: 0.7 }}>（全部 {yamlContent.split('\n').length} 行）</span>
        </button>

        {showAdvanced && (
          <textarea
            rows={26}
            aria-label="直接编辑 config.yaml 内容"
            value={yamlContent}
            onChange={(e) => { setYamlContent(e.target.value); setDirty(true); }}
            spellCheck={false}
            style={{
              width: '100%',
              boxSizing: 'border-box',
              fontFamily: 'var(--font-mono)',
              fontSize: '13px',
              lineHeight: '1.6',
              padding: '16px',
              border: 'none',
              background: 'var(--surface-1)',
              color: 'var(--text-primary)',
              resize: 'vertical'
            }}
          />
        )}
      </div>
    </div>
  );
};