package app

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/save/method"
)

// maskShareCode 分享码日志掩码：仅前 4 位 + 长度（如 Ab3x…(12)），
// 完整码永不落日志——/api/logs 以会话或 api-key 可读，
// 明文等于持任意凭据即可枚举/拉取他人分享。
func maskShareCode(code string) string {
	if code == "" {
		return ""
	}
	if len(code) <= 4 {
		return "***(" + fmt.Sprint(len(code)) + ")"
	}
	return code[:4] + "…(" + fmt.Sprint(len(code)) + ")"
}

// ---------- 数据模型 ----------

// Share 是一个按组分发项，独立于组配置存在（可增删/开关）。
// 分享码即 URL 中的 code，12 字符 base62，不可枚举。
type Share struct {
	ID        string    `json:"id"`
	GroupName string    `json:"group"`
	Enabled   bool      `json:"enabled"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"` // 零值 = 永不过期
	Files     []string  `json:"files"`      // 空 = 全部文件
	// Default 标记该分享为所属组的默认链接：每个组由 EnsureDefaultShares 保证恰好一条，
	// 永不过期、全文件、只能停用不能删除（删除会让「每组都有默认链接」的承诺失效）。
	// 组改名时由 MigrateGroupName 跟随迁移，分享码保持不变，因此已发出去的链接不会失效。
	Default bool `json:"default"`
}

// IPHit 单次拉取记录（IP 脱敏后展示）。
type IPHit struct {
	IP   string    `json:"ip"`
	Time time.Time `json:"time"`
	File string    `json:"file"`
	UA   string    `json:"ua"` // 请求 User-Agent，最长 maxUALength 字节（见 truncateUA）
}

// ShareStats 分享项的拉取统计。
type ShareStats struct {
	ShareID   string         `json:"share_id"`
	TotalHits int            `json:"total_hits"`
	UniqueIPs int            `json:"unique_ips"` // 窗口唯一IP：与 IPHistory 保留窗口一致（见 RecordHit/load 重建逻辑）
	LastHit   time.Time      `json:"last_hit"`
	PerFile   map[string]int `json:"per_file"`
	IPHistory []IPHit        `json:"ip_history"` // 环形，上限 maxIPHistory
	seenIPs   map[string]struct{} // 内存态：唯一 IP 集合（按 IPHistory 窗口重建，不做全生命周期累计）
}

// 常量
const (
	shareCodeLen = 12
	maxIPHistory = 500
	// maxSeenIPs 是 seenIPs（唯一IP去重集合）的上限。
	// seenIPs 只靠“首次出现”累加会无限增长；超过上限后按 IPHistory 窗口重建，
	// 让“唯一IP”口径与 IPHistory 的保留窗口一致，避免无界内存占用。
	maxSeenIPs = maxIPHistory
	// maxUALength 是单条 UA 的字节上限。UA 来自请求头，服务端允许近 1MB 的头，
	// 不截断时 500 条 IPHistory 可达数百 MB，Flush 持写锁序列化期间会阻塞全部分享请求。
	// 正常浏览器/客户端 UA 远小于此值。
	maxUALength  = 256
	shareFileMax = 4096 // 码生成最大尝试次数，防随机失败死循环
)

// ShareStore 管理分享项与统计的内存态 + 落盘。
type ShareStore struct {
	mu        sync.RWMutex
	shares    map[string]*Share // id → share
	stats     map[string]*ShareStats
	path      string // shares.json 路径
	statsPath string // share_stats.json 路径
	dirty     bool
	// statsDirty 单独标记 share_stats.json 的变化（拉取命中）。
	// 与 dirty 分开是因为两者写的是不同文件、体量也不同：每次命中都置 dirty
	// 会让 30 秒定时器把全部分享与最多 500 条/分享的 IP 历史整份重写，
	// 哪怕 shares 本身一个字没变。只有真正改过的一方才会落盘。
	statsDirty bool
	// loadFailed 表示磁盘上的分享数据没能读进来（JSON 损坏、跨版本格式变化、
	// 权限不足等）。置位后所有写盘路径一律拒绝，运行在只读降级状态。
	//
	// 为什么必须在**写侧**拦：load 静默失败本身不覆盖文件，真正动手的是后续
	// 任意一次 save（启动时的 EnsureDefaultShares、保存组配置时的
	// SyncSharesWithGroups、Flush）。只修 load 会让将来新增的写路径重演同一覆盖。
	loadFailed bool
}

// shareStore 全局单例（进程内唯一）。
var shareStore *ShareStore

// GetShareStore 返回全局分享存储（懒加载）。
func GetShareStore() *ShareStore {
	if shareStore == nil {
		shareStore = NewShareStore()
	}
	return shareStore
}

// NewShareStore 创建并加载分享存储。
func NewShareStore() *ShareStore {
	base := outputDir()
	ss := &ShareStore{
		shares:    make(map[string]*Share),
		stats:     make(map[string]*ShareStats),
		path:      filepath.Join(base, "shares.json"),
		statsPath: filepath.Join(base, "share_stats.json"),
	}
	ss.load()
	return ss
}

// outputDir 计算输出目录（与 save 包一致）。
func outputDir() string {
	if saver, err := method.NewLocalSaver(); err == nil {
		return saver.OutputPath
	}
	return "output"
}

// ---------- 分享项 CRUD ----------

// List 返回全部分享项（按创建时间倒序）。
func (s *ShareStore) List() []*Share {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Share, 0, len(s.shares))
	for _, sh := range s.shares {
		cp := *sh
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// Get 按 id 取分享项。
func (s *ShareStore) Get(id string) (*Share, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sh, ok := s.shares[id]
	if !ok {
		return nil, false
	}
	cp := *sh
	return &cp, true
}

// Create 创建新分享；group 必须非空；返回生成的分享（含随机码）。
// 落盘失败回滚内存态并返回 error，绝不假报成功。
func (s *ShareStore) Create(group, note string, expiresAt time.Time, files []string) (*Share, error) {
	if group == "" {
		return nil, fmt.Errorf("分享必须指定组")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadFailed {
		return nil, fmt.Errorf("分享数据载入失败，当前为只读降级，无法创建分享（请先修复 shares.json）")
	}
	code, err := s.genShareCodeLocked()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	sh := &Share{
		ID:        code,
		GroupName: group,
		Enabled:   true,
		Note:      note,
		CreatedAt: now,
		ExpiresAt: expiresAt,
		Files:     files,
	}
	s.shares[code] = sh
	s.stats[code] = &ShareStats{
		ShareID: code,
		PerFile: make(map[string]int),
		seenIPs: make(map[string]struct{}),
	}
	s.dirty = true
	s.statsDirty = true
	if err := s.save(); err != nil { // 持锁态调用（save 已改为无锁内部版）
		delete(s.shares, code)
		delete(s.stats, code)
		return nil, err
	}
	slog.Info("分享已创建", "id", maskShareCode(code), "组", group)
	// 返回值必须是值拷贝：map 里那份会被 Toggle / MigrateGroupName 在写锁下改，
	// 而调用方（shares_api.go）是在锁外序列化的。List/Get 早就这么做了，
	// 只有 Create 漏掉 —— 创建响应与并发停用/改名同时发生就是 data race。
	cp := *sh
	cp.Files = append([]string(nil), sh.Files...)
	return &cp, nil
}

// ---------- 默认分享（每组一条永久链接） ----------

// DefaultShareNote 是默认分享的备注，用户可在面板上看到这条标记。
const DefaultShareNote = "默认分享（永久）"

// hasDefaultFor 判断某组是否已有默认分享。调用方必须已持有写锁。
func (s *ShareStore) hasDefaultFor(group string) bool {
	for _, sh := range s.shares {
		if sh.Default && sh.GroupName == group {
			return true
		}
	}
	return false
}

// EnsureDefaultShares 保证每个给定组恰好有一条默认分享（永久、全文件）。
//
// 幂等：已有默认分享的组不会被重复创建，返回本次新建的条数。
// 已被用户停用的默认分享保持停用——停用是显式选择，不擅自重新启用，
// 否则「只能停用不能删除」这个开关就成了摆设。
//
// 挂载时机：进程启动、以及每次保存组配置之后（新增的组当场补齐）。
func (s *ShareStore) EnsureDefaultShares(groups []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadFailed {
		// 载入失败时连默认分享都不补：补出来的链接写完也存不下，
		// 却会让面板显示一批重启后就消失的分享。
		slog.Error("分享数据载入失败，跳过默认分享补齐（只读降级）")
		return 0, fmt.Errorf("分享数据载入失败，当前为只读降级（请先修复 shares.json）")
	}
	var added []string
	for _, g := range groups {
		g = strings.TrimSpace(g)
		if g == "" || s.hasDefaultFor(g) {
			continue
		}
		code, err := s.genShareCodeLocked()
		if err != nil {
			slog.Error("为组创建默认分享失败", "组", g, "err", err)
			continue
		}
		s.shares[code] = &Share{
			ID:        code,
			GroupName: g,
			Enabled:   true,
			Note:      DefaultShareNote,
			CreatedAt: time.Now(),
			// ExpiresAt 留零值 = 永不过期；Files 留空 = 全部分文件。
			Default: true,
		}
		s.stats[code] = &ShareStats{
			ShareID: code,
			PerFile: make(map[string]int),
			seenIPs: make(map[string]struct{}),
		}
		added = append(added, code)
		slog.Info("默认分享已创建", "id", maskShareCode(code), "组", g)
	}
	if len(added) > 0 {
		s.dirty = true
		s.statsDirty = true
		if err := s.save(); err != nil {
			for _, code := range added {
				delete(s.shares, code)
				delete(s.stats, code)
			}
			return 0, err
		}
	}
	return len(added), nil
}

// MigrateGroupName 把某组的默认分享改挂到新组名，分享码保持不变。
//
// 只动 Default 项：用户手动创建的分享不跟随改名，因为它们可能被有意
// 命名/引用，改名组与它们无关。分享码不变意味着已发出去的链接继续有效。
func (s *ShareStore) MigrateGroupName(oldName, newName string) (bool, error) {
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if oldName == "" || newName == "" || oldName == newName {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var changed []*Share
	for _, sh := range s.shares {
		if sh.Default && sh.GroupName == oldName {
			changed = append(changed, sh)
		}
	}
	// 目标组已有默认分享时显式拒绝：继续迁移会让同一组出现两条默认分享，
	// 而 Ensure 又认「已有」不再补齐，重复项只能靠人工清理。
	// 正常链路不会走到这里（前端已拒绝共享节点的改名链），这是纵深防御。
	if len(changed) > 0 && s.hasDefaultFor(newName) {
		slog.Warn("拒绝把默认分享迁移到已有默认分享的组", "旧组", oldName, "新组", newName)
		return false, fmt.Errorf("目标组 %q 已有默认分享，拒绝迁移", newName)
	}
	for _, sh := range changed {
		sh.GroupName = newName
		slog.Info("默认分享跟随组改名", "id", maskShareCode(sh.ID), "旧组", oldName, "新组", newName)
	}
	if len(changed) > 0 {
		s.dirty = true
		if err := s.save(); err != nil {
			for _, sh := range changed {
				sh.GroupName = oldName
			}
			return false, err
		}
	}
	return len(changed) > 0, nil
}

// PruneDefaults 删除所属组已不存在的默认分享，返回删除条数。
//
// 只删 Default 项。手动分享即使组没了也保留在列表里——那是用户自己建的东西，
// 不替他做决定。必须在改名迁移之后调用，否则「改名」会被误看成「删旧组+加新组」。
func (s *ShareStore) PruneDefaults(groups []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadFailed {
		slog.Error("分享数据载入失败，跳过默认分享清理（只读降级）")
		return 0, fmt.Errorf("分享数据载入失败，当前为只读降级（请先修复 shares.json）")
	}
	keep := make(map[string]bool, len(groups))
	for _, g := range groups {
		if g = strings.TrimSpace(g); g != "" {
			keep[g] = true
		}
	}
	if len(keep) == 0 {
		// 【修复 2026-12-12】空列表绝不能当成「所有组都被删了」：
		// 请求体不合法、调用方传错参数、配置尚未加载都会走到这里，
		// 一 prune 就是把全部默认分享（已发出去的订阅链接）删干净。
		slog.Warn("分组列表为空，跳过默认分享清理，避免误删全部分享")
		return 0, nil
	}
	type removedItem struct {
		sh *Share
		st *ShareStats
	}
	var removed []removedItem
	for id, sh := range s.shares {
		if !sh.Default || keep[sh.GroupName] {
			continue
		}
		removed = append(removed, removedItem{sh: sh, st: s.stats[id]})
		delete(s.shares, id)
		delete(s.stats, id) // 统计一并清除，避免孤儿数据累积
		slog.Info("默认分享跟随组删除", "id", maskShareCode(id), "组", sh.GroupName)
	}
	if len(removed) > 0 {
		s.dirty = true
		s.statsDirty = true
		if err := s.save(); err != nil {
			for _, r := range removed {
				s.shares[r.sh.ID] = r.sh
				if r.st != nil {
					s.stats[r.sh.ID] = r.st
				}
			}
			return 0, err
		}
		if err := s.saveStats(); err != nil {
			// r8appweb-1 取舍同 Delete：shares 已落盘不回滚，内存保持「已删」，
			// 只恢复统计孤儿并置 dirty 待下次 Flush 对齐，不制造内存/磁盘分叉。
			for _, r := range removed {
				if r.st != nil {
					s.stats[r.sh.ID] = r.st
				}
			}
			s.statsDirty = true
			slog.Warn("清理默认分享时统计落盘失败，shares 已提交不回滚，统计待下次 Flush 对齐", "err", err)
			return 0, err
		}
	}
	return len(removed), nil
}

// ---------- 与组配置的联动 ----------

// groupNames 返回当前配置里全部组的名称。
// 用于默认分享的补齐、带外删除判定（组被删了，它的默认分享也该跟着走）。
func groupNames() []string {
	if config.Current() == nil {
		return nil
	}
	cfg := currentConfig()
	out := make([]string, 0, len(cfg.Groups))
	for _, g := range cfg.Groups {
		if n := strings.TrimSpace(g.Name); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// GroupRename 是一次明确的「旧组名 → 新组名」变更。
//
// 为什么要显式清单而不是后端自己推断：删掉 A、加上 B 在数据上与「A 改名为 B」
// 完全同形。猜错就是把 A 的分享链接改挂到 B 上，已发出去的链接指向了错误的组。
// 因此只在用户确实在抽屉里改了组名时才携带这条信息。
type GroupRename struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// SyncSharesWithGroups 在组配置保存成功后做分享联动。
//
// 执行顺序是必须的：先按显式清单迁移改名，再剔除已删组的默认分享，
// 最后为（新增的）组补齐默认分享。顺序颠倒会把一次改名拆成
// 「删掉旧组默认分享 + 新建一条默认分享」——链接码换了，老链接死掉。
//
// 每条改名都必须先过真伪校验，原因见 validRename：
// 伪造的 renames 能把一个仍在使用的组的默认分享劫持到别的组，
// 表现为老链接开始返回另一个组的内容（跨组数据泄漏）。
func (s *ShareStore) SyncSharesWithGroups(groups []string, renames []GroupRename) error {
	live := make(map[string]bool, len(groups))
	for _, g := range groups {
		if g = strings.TrimSpace(g); g != "" {
			live[g] = true
		}
	}
	for _, r := range renames {
		if why := validRename(r, live); why != "" {
			slog.Warn("拒绝执行的组改名", "旧组", r.Old, "新组", r.New, "原因", why)
			continue
		}
		if _, err := s.MigrateGroupName(r.Old, r.New); err != nil {
			return err
		}
	}
	if n, err := s.PruneDefaults(groups); err != nil {
		return err
	} else if n > 0 {
		slog.Info("已清理随组删除的默认分享", "count", n)
	}
	if n, err := s.EnsureDefaultShares(groups); err != nil {
		return err
	} else if n > 0 {
		slog.Info("已补齐默认分享", "count", n)
	}
	return nil
}

// validRename 校验一条改名是否可信，返回空串表示可信，否则返回拒绝原因。
//
// 两条判据都来自「改名」的定义：
//  1. 旧组必须已经从配置里消失。若旧组仍然存在，那它就不是改名——
//     要么是前端算错了，要么是有人构造了伪造清单想把它的默认分享劫走。
//     放行的后果：老链接开始返回另一个组的内容，跨组数据泄漏。
//  2. 新组必须真的在配置里。改名到一个不存在的组，只会把分享挂成孤儿。
func validRename(r GroupRename, live map[string]bool) string {
	oldN := strings.TrimSpace(r.Old)
	newN := strings.TrimSpace(r.New)
	if oldN == "" || newN == "" {
		return "旧组名或新组名为空"
	}
	if oldN == newN {
		return "新旧组名相同"
	}
	if live[oldN] {
		return "旧组仍在配置中，不是改名（拒绝劫持）"
	}
	if !live[newN] {
		return "新组不在配置中"
	}
	return ""
}

// Delete 删除分享项（统计数据一并删除）。loadFailed 时一律拒绝，
// 与 Create/Ensure/Prune 对齐：只读降级下删内存态只会造成「面板看不见但磁盘还在」。
// 落盘失败回滚内存态并返回 error，调用方回 500，不得假报成功。
//
// 双文件取舍（r8appweb-1）：shares.json 与 share_stats.json 是两个文件，
// 无法单次原子写完。第一步 save 已成功落盘后，若第二步 saveStats 失败，
// 内存必须与「shares 已删、stats 未删」这一已落盘事实一致：不回滚 shares
// （回滚会制造「内存以为还在、磁盘已删」的分叉，重启后那份分享直接消失），
// 只把统计恢复为残留孤儿并记 Warn，下次 Flush 会把孤儿统计重新落盘对齐。
// 方向选「向前对齐」而非「回滚」：shares 是凭据清单，宁可先删、后对齐统计。
func (s *ShareStore) Delete(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadFailed {
		return false, fmt.Errorf("分享数据载入失败，当前为只读降级，无法删除分享（请先修复 shares.json）")
	}
	sh, ok := s.shares[id]
	if !ok {
		return false, nil
	}
	stat := s.stats[id]
	delete(s.shares, id)
	// 连带删除统计，避免删分享后 stats 残留（含 IP 历史）在内存/磁盘无限积累
	delete(s.stats, id)
	s.dirty = true
	s.statsDirty = true
	if err := s.save(); err != nil {
		s.shares[id] = sh
		if stat != nil {
			s.stats[id] = stat
		}
		return false, err
	}
	if err := s.saveStats(); err != nil {
		// shares 已提交：不回滚 shares，只把 stats 恢复回内存对齐「已删」，
		// 并置 dirty 让下次 Flush 重试落盘（见函数头取舍注释）。
		if stat != nil {
			s.stats[id] = stat
		}
		s.statsDirty = true
		slog.Warn("删除分享时统计落盘失败，shares 已提交不回滚，统计待下次 Flush 对齐", "id", maskShareCode(id), "err", err)
		return false, err
	}
	slog.Info("分享已删除", "id", maskShareCode(id))
	return true, nil
}

// Toggle 开关分享。loadFailed 时一律拒绝，与 Create/Ensure/Prune 对齐；
// 落盘失败回滚 Enabled 并返回 error，调用方回 500，不得假报成功。
func (s *ShareStore) Toggle(id string, enabled bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadFailed {
		return false, fmt.Errorf("分享数据载入失败，当前为只读降级，无法开关分享（请先修复 shares.json）")
	}
	sh, ok := s.shares[id]
	if !ok {
		return false, nil
	}
	prev := sh.Enabled
	sh.Enabled = enabled
	s.dirty = true
	if err := s.save(); err != nil {
		sh.Enabled = prev
		return false, err
	}
	return true, nil
}

// ---------- 统计 ----------

// truncateUA 把 UA 截到 maxUALength 字节以内，且不切断 UTF-8 多字节字符。
func truncateUA(ua string) string {
	if len(ua) <= maxUALength {
		return ua
	}
	cut := maxUALength
	for cut > 0 && !utf8.RuneStart(ua[cut]) {
		cut--
	}
	return ua[:cut]
}

// RecordHit 记录一次拉取（内存累加，落盘由 Flush 或定时器触发）。
func (s *ShareStore) RecordHit(shareID, ip, file, ua string) {
	ua = truncateUA(ua)
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.stats[shareID]
	if !ok {
		st = &ShareStats{ShareID: shareID, PerFile: make(map[string]int), seenIPs: make(map[string]struct{})}
		s.stats[shareID] = st
	}
	now := time.Now()
	st.TotalHits++
	st.LastHit = now
	st.PerFile[file]++
	if _, seen := st.seenIPs[ip]; !seen {
		st.seenIPs[ip] = struct{}{}
	}
	st.IPHistory = append(st.IPHistory, IPHit{IP: ip, Time: now, File: file, UA: ua})
	trimmed := false
	if len(st.IPHistory) > maxIPHistory {
		st.IPHistory = st.IPHistory[len(st.IPHistory)-maxIPHistory:]
		trimmed = true
	}
	// seenIPs 只靠“首次出现”累加会无限增长。超过上限或历史窗口发生裁剪时，
	// 基于 IPHistory（固定窗口）重建去重集合：实现简单、线程安全（仍在 s.mu 下），
	// 且唯一IP口径与保留的访问历史窗口保持一致（窗口唯一IP）。
	if len(st.seenIPs) > maxSeenIPs || trimmed {
		rebuilt := make(map[string]struct{}, len(st.IPHistory))
		for _, hit := range st.IPHistory {
			rebuilt[hit.IP] = struct{}{}
		}
		st.seenIPs = rebuilt
	}
	st.UniqueIPs = len(st.seenIPs)
	// 只标统计脏：shares.json 没变，不该被 30 秒定时器连带整份重写。
	s.statsDirty = true
}

// GetStats 取某分享的统计。
func (s *ShareStore) GetStats(shareID string) (*ShareStats, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.stats[shareID]
	if !ok {
		return nil, false
	}
	cp := *st
	cp.PerFile = make(map[string]int, len(st.PerFile))
	for k, v := range st.PerFile {
		cp.PerFile[k] = v
	}
	cp.IPHistory = append([]IPHit(nil), st.IPHistory...)
	return &cp, true
}

// ListStats 取全部统计（用于管理页）。
func (s *ShareStore) ListStats() map[string]*ShareStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]*ShareStats, len(s.stats))
	for id, st := range s.stats {
		cp := *st
		cp.PerFile = make(map[string]int, len(st.PerFile))
		for k, v := range st.PerFile {
			cp.PerFile[k] = v
		}
		cp.IPHistory = append([]IPHit(nil), st.IPHistory...)
		out[id] = &cp
	}
	return out
}

// ---------- 持久化 ----------

// ensureDir 确保输出目录存在。
func ensureDir(dir string) error {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return os.MkdirAll(dir, 0o755)
	}
	return nil
}

// atomicWriteFile 原子写：委托 writeFileAtomic（唯一临时名+fsync+目标权限）。
// shares.json 含分享码（凭据），权限固定 0600；此前固定 .tmp 名 + 0644，
// 并发写会互覆且文件可被同机其他用户读取。
func atomicWriteFile(path string, data []byte) error {
	if err := ensureDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}
	return writeFileAtomic(path, data, 0o600)
}

// save 落盘 shares.json（仅 dirty 时）。调用方必须已持有 s.mu。
// 返回 error 由逐层上抛：写失败不得假报成功，调用方须回滚并回 500。
func (s *ShareStore) save() error {
	if !s.dirty {
		return nil
	}
	if s.loadFailed {
		slog.Error("分享数据载入失败，拒绝用内存状态覆盖 shares.json（只读降级）", "path", s.path)
		return fmt.Errorf("分享数据载入失败，拒绝写盘（只读降级）")
	}
	list := make([]*Share, 0, len(s.shares))
	for _, sh := range s.shares {
		list = append(list, sh)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化分享配置失败: %w", err)
	}
	if err := atomicWriteFile(s.path, data); err != nil {
		slog.Error("保存分享配置失败", "err", err)
		return err
	}
	s.dirty = false
	return nil
}

// saveStats 落盘 share_stats.json（独立频控，由 Flush 调用）。
func (s *ShareStore) saveStats() error {
	if s.loadFailed {
		slog.Error("分享统计载入失败，拒绝用内存状态覆盖 share_stats.json（只读降级）", "path", s.statsPath)
		return fmt.Errorf("分享数据载入失败，拒绝写盘（只读降级）")
	}
	list := make([]*ShareStats, 0, len(s.stats))
	for _, st := range s.stats {
		list = append(list, st)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化分享统计失败: %w", err)
	}
	if err := atomicWriteFile(s.statsPath, data); err != nil {
		slog.Error("保存分享统计失败", "err", err)
		return err
	}
	// 写成功才清脏标记：失败时留着，下次 Flush 继续重试。
	s.statsDirty = false
	// stats 含 IP 历史，权限同样固定 0600（atomicWriteFile 统一保证）。
	return nil
}

// Flush 把内存态落盘（定时器/退出时调用），只写确实变化过的文件。
// 两个文件各自独立：没有拉取命中时 share_stats.json 完全不重写，
// 也就不会每 30 秒 MarshalIndent 全部分享与 IP 历史再 fsync。
func (s *ShareStore) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.dirty {
		err = s.save() // 持锁态调用
	}
	if s.statsDirty {
		if serr := s.saveStats(); err == nil {
			err = serr
		}
	}
	return err
}

// load 从磁盘加载（shares.json + share_stats.json）。
func (s *ShareStore) load() {
	// 加载分享项
	if data, err := os.ReadFile(s.path); err == nil {
		var list []*Share
		if uerr := json.Unmarshal(data, &list); uerr != nil {
			s.markLoadFailed(s.path, uerr)
		} else if i := firstNilIndex(list); i >= 0 {
			// [ac-P1] JSON 语法合法但元素是 null：[]*Share 得到 nil 指针，
			// 直接解引用会 panic（GetShareStore 在 Initialize 里同步调用，等于进程起不来），
			// 也绕过了 loadFailed 的只读降级。与解析失败同一条路径：整份视为载入失败。
			s.markLoadFailed(s.path, fmt.Errorf("shares.json 第 %d 项是 null", i+1))
		} else {
			for _, sh := range list {
				s.shares[sh.ID] = sh
			}
		}
	} else if !os.IsNotExist(err) {
		// 文件存在但读不出来（权限、占用）：同样视为载入失败，不得当成「空的」。
		s.markLoadFailed(s.path, err)
	}
	// 加载统计
	if data, err := os.ReadFile(s.statsPath); err == nil {
		var list []*ShareStats
		if uerr := json.Unmarshal(data, &list); uerr != nil {
			s.markLoadFailed(s.statsPath, uerr)
		} else if i := firstNilIndex(list); i >= 0 {
			// [ac-P1] 同 shares.json：null 元素是 nil 指针，st.IPHistory 会 panic。
			s.markLoadFailed(s.statsPath, fmt.Errorf("share_stats.json 第 %d 项是 null", i+1))
		} else {
			for _, st := range list {
				ips := make(map[string]struct{})
				for _, h := range st.IPHistory {
					ips[h.IP] = struct{}{}
				}
				st.seenIPs = ips
				if st.UniqueIPs == 0 {
					st.UniqueIPs = len(ips)
				}
				s.stats[st.ShareID] = st
			}
		}
	} else if !os.IsNotExist(err) {
		s.markLoadFailed(s.statsPath, err)
	}
}

// firstNilIndex 返回指针切片里第一个 nil 元素的下标（无则 -1）。
//
// JSON 的 null 元素会被 Unmarshal 成 nil 指针：语法合法但内容非法。
// 直接解引用就是进程级 panic，因此 load 必须把它当作载入失败，
// 与 JSON 解析错误走同一条只读降级路径。
func firstNilIndex[T any](list []*T) int {
	for i, v := range list {
		if v == nil {
			return i
		}
	}
	return -1
}

// markLoadFailed 记录「载入失败」并把原文件改名保留现场。
//
// 顺序要紧：先置位 loadFailed（此后任何写盘都会被拒），再改名留现场，
// 最后才允许内存里的列表为空 —— 反过来做就是「用空列表覆盖磁盘」。
func (s *ShareStore) markLoadFailed(path string, cause error) {
	s.loadFailed = true
	backup := fmt.Sprintf("%s.corrupt.%d", path, time.Now().Unix())
	if err := os.Rename(path, backup); err != nil {
		slog.Error("分享数据载入失败，且原文件改名失败：本次运行只读降级，不覆盖磁盘",
			"path", path, "err", cause, "改名错误", err)
		return
	}
	// r8appweb-6（加固）：含分享码/统计的留存现场收紧到 0o600 再保留。
	// 改名不改权限，源文件若曾以宽松权限落盘（如 0644）会原样留存；
	// Windows 忽略该步错误同 writeFileAtomic 既有口径。
	_ = os.Chmod(backup, 0o600)
	slog.Error("分享数据载入失败：已把原文件改名保留现场，本次运行只读降级（不再写盘）",
		"path", path, "备份", backup, "err", cause)
}

// ---------- 工具 ----------

// genShareCode 生成一个保证不与现有分享冲突的码（自行加锁的便捷包装）。
// 内部持锁的版本是 genShareCodeLocked，供已经持锁的调用方使用。
func (s *ShareStore) genShareCode() (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.genShareCodeLocked()
}

// shareReadRandom 是分享码生成的随机字节源（生产默认 crypto/rand.Read）。
// 包级 var 仅供确定性分布测试替身（喂 0..255 全字节断言拒绝采样），生产永不替换。
var shareReadRandom = rand.Read

// genShareCodeLocked 生成 12 字符 base62 随机码（crypto/rand，不可枚举）。
// 调用方必须已持有 s.mu（读锁或写锁均可），本函数不再自行加锁，
// 避免 Create / EnsureDefaultShares 在持写锁时重复加锁造成死锁。
func (s *ShareStore) genShareCodeLocked() (string, error) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	buf := make([]byte, shareCodeLen)
	for attempt := 0; attempt < shareFileMax; attempt++ {
		// R6 拒绝采样：248 = 256 - 256%62，b>=248 重抽，消除模偏（仿 auth.go randomPassword）。
		var one [1]byte
		for i := range buf {
			for {
				if _, err := shareReadRandom(one[:]); err != nil {
					return "", fmt.Errorf("生成分享码失败: %w", err)
				}
				if int(one[0]) >= 248 {
					continue
				}
				buf[i] = alphabet[int(one[0])%len(alphabet)]
				break
			}
		}
		code := string(buf)
		if _, exists := s.shares[code]; !exists {
			return code, nil
		}
	}
	return "", fmt.Errorf("生成分享码碰撞次数过多")
}

// MaskIP 对 IP 末段打码（展示用）：1.2.3.4 → 1.2.3.*；IPv6 截断。
func MaskIP(ip string) string {
	// IPv6 取前 3 段
	for i, c := range ip {
		if c == ':' {
			if i > 0 {
				return ip[:i] + ":*"
			}
		}
	}
	// IPv4 末段打码
	lastDot := -1
	for i := len(ip) - 1; i >= 0; i-- {
		if ip[i] == '.' {
			lastDot = i
			break
		}
	}
	if lastDot > 0 {
		return ip[:lastDot] + ".*"
	}
	return "unknown"
}
