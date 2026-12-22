import type { SidebarsConfig } from '@docusaurus/plugin-content-docs';

// 顶部入口 + 功能分类 + 运维分类 + 其他资源
const sidebars: SidebarsConfig = {
  mainSidebar: [
    {
      type: 'doc',
      id: 'Home',
      label: '首页',
      className: 'sidebar-icon sidebar-icon-home',
    },
    {
      type: 'doc',
      id: 'Deployment',
      label: '安装与部署',
      className: 'sidebar-icon sidebar-icon-deploy',
    },
    {
      type: 'doc',
      id: 'Cloudflare-Tunnel',
      label: 'CF Tunnel（外网访问）',
      className: 'sidebar-icon sidebar-icon-cf',
    },
    {
      type: 'doc',
      id: 'Notifications',
      label: '配置通知渠道',
      className: 'sidebar-icon sidebar-icon-apprise',
    },

    {
      type: 'category',
      label: '功能与使用',
      collapsible: false,
      items: [
        { type: 'doc', id: 'Subscriptions', label: '订阅使用方法' },
        { type: 'doc', id: 'Rules', label: '规则模板与预设' },
        { type: 'doc', id: 'System-Proxy', label: '系统与 GitHub 代理' },
        {
          type: 'category',
          label: '保存方法',
          link: { type: 'doc', id: 'Storage' },
          items: [
            { type: 'doc', id: 'method-r2', label: 'R2' },
            { type: 'doc', id: 'method-gist', label: 'Gist' },
            { type: 'doc', id: 'method-webdav', label: 'WebDAV' },
          ],
        },
        { type: 'doc', id: 'android', label: '安卓手机（Termux）运行' },
      ],
      className: 'sidebar-icon sidebar-icon-settings',
    },

    {
      type: 'category',
      label: '运维与安全',
      collapsible: false,
      items: [
        { type: 'doc', id: 'Security', label: '鉴权、凭据与访问控制' },
        { type: 'doc', id: 'subctl', label: 'subctl 无头运维' },
      ],
    },

    {
      type: 'category',
      label: '其他',
      collapsible: false,
      items: [
        { type: 'doc', id: 'Features-Details', label: '功能与性能详情' },
        { type: 'doc', id: 'Speedtest', label: '自建测速地址' },
        { type: 'link', label: '仓库 README', href: 'https://github.com/Wenaixi/submatrix' },
      ],
    },
  ],
};

export default sidebars;
