// Package proxies 负责从各类订阅源获取、解析并去重代理节点。
//
// 生产入口为 [FetchGroupProxies]（按组拉取）与 [ProbeGroupSources]（预检）。
//
//   - group_fetch.go：按组拉取与本地导入、预检汇总
//   - fetch.go：网络 I/O 层（FetchSubsDataWithProxy、fetchOnce、连接池管理）
//   - parse/：订阅格式解析
package proxies
