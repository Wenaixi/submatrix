// Package assets 嵌入的资产文件
package assets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-json"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/klauspost/compress/zstd"
	"github.com/oschwald/maxminddb-golang/v2"
)

// 下载与校验判据。
//
// 下载端此前用 http.Get（无 Timeout）且直接写正式路径，于是：
//  1. 对端半开就永久挂住更新 goroutine，而此刻线上库已经被改名挪走；
//  2. 下载窗口内进程被杀（容器重建 / OOM / Ctrl+C）就留下截断文件，
//     OpenMaxMindDB 只要文件存在就跳过解压，地区识别从此长期为空。
const (
	mmdbDownloadTimeout = 300 * time.Second
	mmdbMaxBytes        = 200 << 20
)

// mmdbPublishMu 只串行化 publish 段（单次 rename 发布）与打开/解压短段，
// 不覆盖下载，也不覆盖等待读者松手的退避睡眠（见 publishMMDBAtomically）——
// 下载最长 300s、退避最长 5s，持锁等待会把其它发布与解压全堵住。
// checking 状态信号不在本包可达，待 app 集成。
var mmdbPublishMu sync.Mutex

// mmdbRenameRetryInterval 是 Windows 目标被 Reader 打开时等读者松手的退避。
var mmdbRenameRetryInterval = 200 * time.Millisecond

// mmdbRenameAttempts 是发布段 rename 的总尝试次数；每次尝试之间在锁外退避。
const mmdbRenameAttempts = 25

// mmdbRenameFn 是发布段的 rename 实现；声明为变量只为让测试在临界区内注入阻塞替身。
var mmdbRenameFn = os.Rename

// mmdbMinBytes 是「这不像一个 GeoLite2 库」的下限。
// 声明为变量只为让测试用小文件验证判据。
var mmdbMinBytes int64 = 1 << 20

type githubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// OpenMaxMindDB 使用指定路径或默认路径打开 MaxMind 数据库
// 自定义路径同样纳入 mmdbPublishMu 全程持锁打开：外部文件只读打开是慢路径
// （386 架构下要整文件读入内存），持锁可接受；这样自定义路径的打开不会与
// 并发 publish 的 rename 交错（publish 的退避重试已保证目标仍是上一版完整库）。
func OpenMaxMindDB(dbPath string) (*maxminddb.Reader, error) {
	if dbPath != "" {
		mmdbPublishMu.Lock()
		defer mmdbPublishMu.Unlock()
		return openDBWithArch(dbPath)
	}
	mmdbPath, err := resolveDBPath()
	if err != nil {
		return nil, err
	}

	// 「缺失解压 / 损坏隔离-重建-打开」短段纳入 mmdbPublishMu 全程串行，
	// 与并发 publish 不再交错（否则误删好库或把刚发布的新版回退成内嵌版）；
	// 内嵌解压非 300s 慢下载，持锁可接受，慢下载与退避睡眠仍在锁外。
	mmdbPublishMu.Lock()
	defer mmdbPublishMu.Unlock()
	return openMaxMindDBLocked(mmdbPath)
}

// openMaxMindDBLocked 是「初始解压/打开 + 损坏隔离-重建-打开」无锁内层：
// 调用方必须已持 mmdbPublishMu，只走 Locked 助手（只加一层，不自锁）。
func openMaxMindDBLocked(mmdbPath string) (*maxminddb.Reader, error) {
	// 如果数据库不存在，先解压生成
	if _, err := os.Stat(mmdbPath); os.IsNotExist(err) {
		if err := decompressEmbeddedMMDBLocked(mmdbPath); err != nil {
			return nil, err
		}
	}

	db, err := openDBWithArch(mmdbPath)
	if err == nil {
		return db, nil
	}
	// 第一次失败可能只是瞬时资源错误（句柄/内存），重试一次再下结论。
	if retryDB, retryErr := openDBWithArch(mmdbPath); retryErr == nil {
		return retryDB, nil
	} else {
		err = retryErr
	}

	// 只有「疑似库文件损坏/截断」才动磁盘上的库。
	// EMFILE/ENOMEM/权限不足等是环境问题：删库重建既解决不了环境错误，
	// 还会把在线更新过的好库静默换成旧的内嵌库，且重建本身同样会失败。
	if !isSuspectedMMDBCorruption(mmdbPath, err) {
		return nil, err
	}

	// 「文件存在即信任」是历史缺陷的另一半：只在缺失时解压，
	// 解压中途被杀留下的截断文件永远不会重建，只能人工删。
	// 隔离而不是删除：重建失败时还能把上一版完整库恢复回来。
	badPath := mmdbPath + ".bad"
	_ = os.Remove(badPath) // 清理上次隔离的残留，rename 才能成功
	if renameErr := os.Rename(mmdbPath, badPath); renameErr != nil {
		return nil, err
	}
	slog.Warn("内嵌 MaxMind 数据库损坏，已隔离并重新解压", "error", err, "isolated", badPath)
	if derr := decompressEmbeddedMMDBLocked(mmdbPath); derr != nil {
		if restoreErr := os.Rename(badPath, mmdbPath); restoreErr != nil {
			slog.Error("重建 MaxMind 数据库失败且无法恢复原库", "error", derr, "restore_error", restoreErr)
		}
		return nil, derr
	}
	_ = os.Remove(badPath)
	return openDBWithArch(mmdbPath)
}

// isSuspectedMMDBCorruption 判断打开失败更像「库文件损坏/截断」而不是
// 句柄耗尽（EMFILE/ENFILE）、内存不足或权限问题。
//
// 只有前者才允许隔离并重建：环境类错误下重建既无效，又会把在线更新过的
// 好库换成旧内嵌库。判据取正向证据（解析器报非法库、读到意外 EOF、零字节
// 残骸），未知错误一律按环境问题保守处理，不动磁盘上的库。
func isSuspectedMMDBCorruption(mmdbPath string, err error) bool {
	var invalid maxminddb.InvalidDatabaseError
	if errors.As(err, &invalid) {
		return true
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	// 零字节文件是「解压/下载中途被杀」的典型残骸，库本身只会报 "file is empty"。
	if st, statErr := os.Stat(mmdbPath); statErr == nil && st.Size() == 0 {
		return true
	}
	return false
}

// 根据 GOARCH 选择合适的打开方式
func openDBWithArch(path string) (*maxminddb.Reader, error) {
	if runtime.GOARCH == "386" {
		return openFromBytes(path)
	}
	db, err := maxminddb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("maxmind数据库打开失败: %w", err)
	}
	return db, nil
}

// GLUE-7：与 app/atomicfile.go 同序同语义的原子发布。
// 同目录唯一临时文件 → 写 → Sync → 在临时文件上 validate → Rename → 目录 Sync。
// 此前两条路径共用固定 .tmp 名且无 Sync，cron 更新与检测打开/重建可重叠互覆，
// validate 通过的 A 字节可能 rename 发布 B 的混合体；rename 后断电又丢目录项。
func publishMMDBAtomically(tmpPath, targetPath string) error {
	// 重试在锁外进行：每次 rename 只短暂持锁。
	// Windows 下目标被 Reader 打开时 Rename 会失败，而 Reader 的生命周期不受
	// 本包控制；若像旧实现那样在锁内退避 25×200ms，整把锁被占满 5 秒，
	// 其它 Open / 解压 / 发布全部排队。锁外退避时每轮之间都给它们让路，
	// 全部失败也只是保留上一版完整库，等下一轮 cron 再试。
	var lastErr error
	for attempt := 0; attempt < mmdbRenameAttempts; attempt++ {
		mmdbPublishMu.Lock()
		err := publishMMDBLocked(tmpPath, targetPath)
		mmdbPublishMu.Unlock()
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt < mmdbRenameAttempts-1 {
			time.Sleep(mmdbRenameRetryInterval)
		}
	}
	return lastErr
}

// publishMMDBLocked 是 publish 段无锁内层：调用方必须已持 mmdbPublishMu。
// 只做一次 rename + 目录同步；需要等待读者松手的在线更新路径由
// publishMMDBAtomically 在锁外退避重试。OpenMaxMindDB 的「隔离-重建-打开」
// 短段在同一把锁内复用本助手，只加一层，避免 Go Mutex 不可重入的自锁；
// 该路径下目标已被隔离，单次 rename 足够。慢下载（最长 300s）始终在锁外。
func publishMMDBLocked(tmpPath, targetPath string) error {
	if err := mmdbRenameFn(tmpPath, targetPath); err != nil {
		return fmt.Errorf("maxmind数据库文件替换失败: %w", err)
	}
	if d, derr := os.Open(filepath.Dir(targetPath)); derr == nil {
		if serr := d.Sync(); serr != nil && runtime.GOOS != "windows" {
			slog.Warn("MaxMind 数据库目录同步失败", "error", serr)
		}
		_ = d.Close()
	} else if runtime.GOOS != "windows" {
		slog.Warn("MaxMind 数据库目录打开失败", "error", derr)
	}
	return nil
}

// 解压内置的 MaxMind 数据库到指定路径
//
// 先写同目录唯一临时文件再 rename：
// 直接写目标路径时，解压途中被杀会留下「文件存在但内容截断」的 mmdb，
// 而存在性检查会认为它已就绪，此后每次启动都打不开且不会自愈。
func decompressEmbeddedMMDB(targetPath string) error {
	mmdbPublishMu.Lock()
	defer mmdbPublishMu.Unlock()
	return decompressEmbeddedMMDBLocked(targetPath)
}

// decompressEmbeddedMMDBLocked 是解压段无锁内层：调用方必须已持 mmdbPublishMu。
// OpenMaxMindDB 在持锁段内直接用本助手发布，与 publishMMDBLocked 共用同一把锁。
func decompressEmbeddedMMDBLocked(targetPath string) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建数据库目录失败: %w", err)
	}

	zstdDecoder, err := zstd.NewReader(nil)
	if err != nil {
		return fmt.Errorf("zstd解码器创建失败: %w", err)
	}
	defer zstdDecoder.Close()

	file, err := os.CreateTemp(dir, filepath.Base(targetPath)+".tmp-*")
	if err != nil {
		return fmt.Errorf("maxmind数据库文件创建失败: %w", err)
	}
	tmpPath := file.Name()
	// rename 成功后 tmp 已不存在，这里删不到东西；失败路径靠它清理半截文件
	defer os.Remove(tmpPath)

	if err := zstdDecoder.Reset(bytes.NewReader(EmbeddedMaxMindDB)); err != nil {
		file.Close()
		return err
	}

	if _, err := io.Copy(file, zstdDecoder); err != nil {
		file.Close()
		return fmt.Errorf("maxmind数据库文件解压失败: %w", err)
	}

	if err := file.Sync(); err != nil {
		file.Close()
		return fmt.Errorf("maxmind数据库文件同步失败: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("maxmind数据库文件写入失败: %w", err)
	}

	// 与在线更新同口径：落盘前按目标文件名做族校验，挡住「内嵌资产被换成
	// ASN 库/错误页」这类持久损坏——OpenMaxMindDB 只会信任能打开的文件，
	// 族不对的文件能打开却查不到地区，静默产出空结果。
	if err := validateMMDBForPath(tmpPath, targetPath); err != nil {
		return fmt.Errorf("内嵌数据库校验失败: %w", err)
	}

	return publishMMDBLocked(tmpPath, targetPath)
}

// 解析数据库存放路径
func resolveDBPath() (string, error) {
	saver, err := method.NewLocalSaver()
	if err != nil {
		return "", err
	}

	if !filepath.IsAbs(saver.OutputPath) {
		saver.OutputPath = filepath.Join(saver.BasePath, saver.OutputPath)
	}

	if err := os.MkdirAll(saver.OutputPath, 0o755); err != nil {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("无法获取当前工作目录: %w", err)
		}
		saver.OutputPath = filepath.Join(cwd, "output")
		if err := os.MkdirAll(saver.OutputPath, 0o755); err != nil {
			return "", fmt.Errorf("无法创建输出目录: %w", err)
		}
	}

	maxminddbDir := filepath.Join(saver.OutputPath, "MaxMindData")

	if err := os.MkdirAll(maxminddbDir, 0o755); err != nil {
		return "", fmt.Errorf("无法创建 MaxMind 输出目录: %w", err)
	}
	return filepath.Join(maxminddbDir, "GeoLite2-Country.mmdb"), nil
}

// 32 位程序使用从内存读取的方式
func openFromBytes(path string) (*maxminddb.Reader, error) {
	runtime.GC() // 释放内存

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取文件到内存失败: %w", err)
	}

	reader, err := maxminddb.OpenBytes(data)
	if err != nil {
		return nil, fmt.Errorf("从字节数组创建reader失败: %w", err)
	}
	return reader, nil
}

// mmdbAssetDownloadURL 从 release 资产中挑选 GeoLite2-Country.mmdb 并生成下载地址。
// 启用 GitHub 代理时统一走 utils.WarpURL：优先探测命中的归一化值，未探测时回退
// 配置值，并补齐 scheme 与尾斜杠。原先直接拼全局配置.GithubProxy，
// 在「只配 ghproxy-group」「代理串缺 scheme 或尾斜杠」时会拼出错误地址（glue-1）。
func mmdbAssetDownloadURL(rel githubRelease, isGhProxy bool) string {
	for _, asset := range rel.Assets {
		if asset.Name == "GeoLite2-Country.mmdb" {
			return utils.WarpURL(asset.BrowserDownloadURL, isGhProxy)
		}
	}
	return ""
}

// UpdateGeoLite2DB 检查并更新 GeoLite2 数据库
func UpdateGeoLite2DB() error {
	dbPath, err := resolveDBPath()
	if err != nil {
		return fmt.Errorf("解析数据库路径失败: %w", err)
	}

	apiURL := "https://api.github.com/repos/mojolabs-id/GeoLite2-Database/releases/latest"

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return fmt.Errorf("创建请求失败: %w", err)
	}

	token := config.Current().GithubToken

	// GitHub 域名：使用 Token 提升速率限制 (未认证 60次/h → 认证 5000次/h)
	utils.InjectGitHubToken(req, token)

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("获取 release 信息失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub API 状态码: %d", resp.StatusCode)
	}

	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return fmt.Errorf("解析 release JSON 失败: %w", err)
	}

	isGhProxy := utils.GetGhProxy()
	downloadURL := mmdbAssetDownloadURL(rel, isGhProxy)
	if downloadURL == "" {
		return errors.New("未找到 GeoLite2-Country.mmdb 下载地址")
	}

	// 下载（重试 3 次）
	var lastErr error
	for i := 1; i <= 3; i++ {
		if err := installMMDBDownload(downloadURL, dbPath); err != nil {
			lastErr = err
			fmt.Printf("下载失败 (%d/3): %v\n", i, err)
			if i < 3 {
				time.Sleep(1 * time.Second)
			}
			continue
		}
		lastErr = nil
		break
	}

	if lastErr != nil {
		// 旧版本曾在下载前把线上库改名成 .bak；若当前正处于那种残缺状态，先补回去
		restoreStaleMMDBBackup(dbPath)
		return fmt.Errorf("下载失败，已保留原库: %w", lastErr)
	}

	_ = os.Remove(dbPath + ".bak")
	slog.Info("GeoLite2-Country.mmdb 更新完成")
	version := rel.TagName

	if config.Current().MaxMindDBUpdateNotify {
		// 使用配置控制通知开关
		utils.SendNotifyGeoDBUpdate(version)
	}

	return nil
}

// installMMDBDownload 把远端库下载到临时文件，校验通过后再原子替换正式路径。
//
// 全程不动线上库：任何一步失败都只删临时文件，正式路径保持上一版完整内容。
// GLUE-7：临时文件唯一名由 downloadToUniqueTemp 创建，路径与 Sync 在此收口发布；
// 此前固定 .tmp 名下两个并发安装互相覆盖，validate 通过后 rename 的可能不是同一份字节。
func installMMDBDownload(downloadURL, dbPath string) error {
	tmpPath, err := downloadToUniqueTemp(downloadURL, dbPath)
	if err != nil {
		return err
	}
	defer os.Remove(tmpPath)

	if err := validateMMDBForPath(tmpPath, dbPath); err != nil {
		return err
	}
	if err := publishMMDBAtomically(tmpPath, dbPath); err != nil {
		return fmt.Errorf("替换数据库文件失败: %w", err)
	}
	return nil
}

// downloadToUniqueTemp 下载到同目录唯一临时文件并 Sync，返回临时路径（调用方负责 Remove）。
func downloadToUniqueTemp(downloadURL, dbPath string) (string, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, filepath.Base(dbPath)+".tmp-*")
	if err != nil {
		return "", fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpPath := f.Name()
	// downloadFile 内部会 OpenFile(path)，先关掉句柄避免 Windows 占用冲突。
	_ = f.Close()
	if err := downloadFile(downloadURL, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	// downloadFile 已 Close 写入端，这里再 Sync 一次保证数据落盘后才交给 validate/rename。
	sf, err := os.OpenFile(tmpPath, os.O_RDWR, 0)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := sf.Sync(); err != nil {
		_ = sf.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("同步临时文件失败: %w", err)
	}
	_ = sf.Close()
	return tmpPath, nil
}

// validateMMDBForPath 按目标库文件名选定期望的 DatabaseType 族后再校验：
// ASN 库要求类型归 ASN 族，其余（Country 库）要求归 Country 族。
//
// 族匹配口径（本批选定，内嵌解压与在线更新共用同一判据）：
// 上游 DatabaseType 是自由文本、非枚举（GeoLite2-Country / GeoLite2-City /
// GeoLite2-ASN 等），精确等于某一个字符串会在上游改名或换库时误拒全部下载；
// 故只断言「同族」：Country 族 = Contains "Country" 或前缀 "GeoLite2-Country"，
// ASN 族 = Contains "ASN" 或前缀 "GeoLite2-ASN"，其余空串/未知类型一律拒绝。
// 这一判据的本意只是挡「拿错库」和「错误页」，不是穷举上游命名。
func validateMMDBForPath(tmpPath, dbPath string) error {
	family := "Country"
	if filepath.Base(dbPath) == "GeoLite2-ASN.mmdb" {
		family = "ASN"
	}
	return validateMMDBFileExpected(tmpPath, family)
}

// validateMMDBFile 用三道判据确认下载到的确实是一个可用的库：
// 体积下限（挡错误页、挡截断）、真的能被 maxminddb 打开、以及
// DatabaseType 必须属于与目标库同族的类型（挡 ASN 库冒充 Country 库）。
//
// 校验和（checksum）需上游发布值配合，本批无值，不做。
func validateMMDBFile(path string) error {
	return validateMMDBFileExpected(path, "Country")
}

// mmdbDatabaseTypeInFamily 判断数据库类型字符串是否属于指定族。
// family 取 "Country" 或 "ASN"（大小写不敏感地按字面匹配族关键字）。
func mmdbDatabaseTypeInFamily(dbType, family string) bool {
	t := strings.TrimSpace(dbType)
	if t == "" {
		return false
	}
	// family 既可是族名（"Country"/"ASN"），也可可是完整类型名（"GeoLite2-Country"，
	// validateMMDBFileExpected 的旧调用方/测试按完整名传参）——两者都归一到族判据。
	switch {
	case strings.Contains(family, "ASN"):
		return strings.Contains(t, "ASN") || strings.HasPrefix(t, "GeoLite2-ASN")
	case strings.Contains(family, "Country"):
		return strings.Contains(t, "Country") || strings.HasPrefix(t, "GeoLite2-Country")
	default:
		// 未知族名：直接判不匹配，避免拼写错误静默放行。
		return false
	}
}

// validateMMDBFileExpected 校验 path 是一个 DatabaseType 属于 family 族的可用 MMDB。
// family 为空时跳过类型断言（仅体积+可打开）。
func validateMMDBFileExpected(path, family string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("校验数据库失败: %w", err)
	}
	if st.Size() < mmdbMinBytes {
		return fmt.Errorf("数据库体积异常: %d 字节，低于下限 %d", st.Size(), mmdbMinBytes)
	}
	db, err := openDBWithArch(path)
	if err != nil {
		return fmt.Errorf("数据库校验失败: %w", err)
	}
	defer db.Close()
	if family != "" && !mmdbDatabaseTypeInFamily(db.Metadata.DatabaseType, family) {
		return fmt.Errorf("数据库类型不匹配: 期望 %s 族，实际 %q", family, db.Metadata.DatabaseType)
	}
	return nil
}

// restoreStaleMMDBBackup 修复旧版本遗留的「线上库缺失、只剩 .bak」状态。
// 恢复 rename 与 Open/publish 共用 mmdbPublishMu 全程持锁：否则恢复与并发
// publish 的 rename 交错时可能把刚发布的新版覆盖回 .bak 旧版，或删掉刚恢复的库。
// 本助手只在锁内执行 rename，不再重入加锁入口（publishMMDBAtomically 自带锁）。
func restoreStaleMMDBBackup(dbPath string) {
	mmdbPublishMu.Lock()
	defer mmdbPublishMu.Unlock()
	restoreStaleMMDBBackupLocked(dbPath)
}

// restoreStaleMMDBBackupLocked 是恢复段无锁内层：调用方必须已持 mmdbPublishMu。
func restoreStaleMMDBBackupLocked(dbPath string) {
	bakPath := dbPath + ".bak"
	if _, err := os.Stat(dbPath); err == nil {
		return
	}
	if _, err := os.Stat(bakPath); err != nil {
		return
	}
	if err := mmdbRenameFn(bakPath, dbPath); err == nil {
		slog.Warn("已从 .bak 恢复线上 GeoLite2 库")
	}
}

// downloadFile 下载到指定路径，带超时、体积上限与完整性判据。
func downloadFile(url, path string) error {
	client := &http.Client{Timeout: mmdbDownloadTimeout}

	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP 状态码 %d", resp.StatusCode)
	}

	if resp.ContentLength > mmdbMaxBytes {
		return fmt.Errorf("数据库体积异常: %d 字节，超出上限 %d", resp.ContentLength, int64(mmdbMaxBytes))
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}

	// LimitReader 兜住「谎报 Content-Length 或干脆无限流」
	written, copyErr := io.Copy(out, io.LimitReader(resp.Body, mmdbMaxBytes+1))
	closeErr := out.Close()

	if copyErr != nil {
		return fmt.Errorf("下载中断: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("写入数据库文件失败: %w", closeErr)
	}
	if written > mmdbMaxBytes {
		return fmt.Errorf("下载体积超出上限 %d 字节", int64(mmdbMaxBytes))
	}
	if resp.ContentLength > 0 && written != resp.ContentLength {
		return fmt.Errorf("下载不完整: 期望 %d 字节，实际 %d 字节", resp.ContentLength, written)
	}
	return nil
}
