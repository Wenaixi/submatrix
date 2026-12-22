package app

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
)

// StatusData 包含当前检测的所有状态信息
type StatusData struct {
	IsChecking     bool
	StepName       string
	ProxyCount     int64
	Processed      int64
	Available      int64
	Progress       int64
	ETASuffix      string
	LastCheckTime  string
	LastTotal      int64
	LastAvailable  int64
	ProcessResults bool
}

// GetCurrentState 提取状态逻辑，供 API 和 GUI 共同调用
func (app *App) GetCurrentState() StatusData {
	// 1. 安全地读取和断言 StepName (处理 atomic.Value 返回 any 的问题)
	var stepName string
	if val := check.CurrentStepName.Load(); val != nil {
		if str, ok := val.(string); ok {
			stepName = str
		}
	}

	etaSec := check.ETASeconds.Load()
	// ETA 后缀：-1=计算中, 0=完成/空闲不显示, >0=剩余时间
	etaSuffix := ""
	switch {
	case etaSec == -1:
		etaSuffix = " ETA: --:--"
	case etaSec > 0:
		etaSuffix = " ETA: " + check.FormatEta(etaSec)
	}

	// 2. 将 uint32 强转为 int64
	data := StatusData{
		IsChecking:     app.checking.Load(),
		StepName:       stepName,
		ProxyCount:     int64(check.ProxyCount.Load()),
		Processed:      int64(check.Processed.Load()),
		Available:      int64(check.Available.Load()),
		Progress:       int64(check.Progress.Load()),
		ETASuffix:      etaSuffix,
		ProcessResults: check.ProcessResults.Load(),
	}

	if t, ok := app.lastCheck.time.Load().(time.Time); ok && !t.IsZero() {
		data.LastCheckTime = t.Format(LogTimeFormat)
	}

	// 注意：如果 app.lastCheck 里面的变量也是 uint32 导致报错，请在此处给它们加上 int64() 强转
	data.LastTotal = app.lastCheck.Total.Load()
	data.LastAvailable = app.lastCheck.available.Load()

	return data
}

// IsChecking 返回当前是否正在执行检测任务
func (app *App) IsChecking() bool {
	return app.checking.Load()
}

// GetLastCheckResult 返回最后一次检测的结果（格式化好的单行字符串）
// 供 GUI 直接在菜单栏展示
func (app *App) GetLastCheckResult() string {
	val := check.LastCheckResultStr.Load()
	// 进行类型断言，安全地转换成 string
	if str, ok := val.(string); ok {
		return str
	}
	return "" // 如果为空或刚启动还没数据，返回空字符串
}

// getTheme 获取当前主题
func (app *App) getTheme(c *gin.Context) {
	app.themeMu.RLock()
	t := app.currentTheme
	app.themeMu.RUnlock()
	if t == "" {
		t = "auto"
	}
	c.JSON(http.StatusOK, gin.H{"theme": t})
}

// setTheme 保存主题
func (app *App) setTheme(c *gin.Context) {
	var req struct {
		Theme string `json:"theme"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	if req.Theme != "dark" && req.Theme != "light" && req.Theme != "auto" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid theme"})
		return
	}
	app.themeMu.Lock()
	app.currentTheme = req.Theme
	app.themeMu.Unlock()
	c.JSON(http.StatusOK, gin.H{"theme": req.Theme})
}

// CheckPortConflict 检查HTTP和sub-store端口冲突
//
// 需先初始化配置加载
//
// err := app.InitConfigLoad()
//
// 返回 (可用, 加载错误)：加载失败时 error 非 nil，调用方必须据此报
// 「加载失败」而非「端口占用」。本路径禁止整结构替换全局配置快照
// （rollbackConfigFromDisk 会把全局配置整份换掉），只允许：
//   - 已加载配置的 ListenPort 非空 → 直接探端口；
//   - 为空 → 在临时副本上判 loadConfig 结果（不回写全局）。
func (app *App) CheckPortConflict() (httpPortAvailable bool, err error) {
	port := config.Current().ListenPort
	if port == "" {
		loaded, lerr := app.loadConfigIntoTemp()
		if lerr != nil {
			return false, fmt.Errorf("加载配置失败（端口冲突预探）: %w", lerr)
		}
		port = loaded.ListenPort
	}

	if port != "" {
		listenAddr := normalizeListenAddr(port)
		return checkPortFree(listenAddr), nil
	}
	return true, nil
}

// SetPorts 更新端口配置。
//
// listen-port 必填：空值（含全空白或仅冒号）直接拒错，不改内存、不写盘。
// sub-store-port 随 Sub-Store 移除已无运行时行为（config 默认即为空），
// 空值视为「不涉及」：不报错、不改内存，也不会把废弃键写回配置；
// 非空时保持原有校验与双端口写盘行为。签名不变，供仓外 GUI 外壳调用。
func (app *App) SetPorts(httpPort, subStorePort string) error {
	var err error
	if httpPort, err = normalizePort(httpPort); err != nil {
		return err
	}
	if subStorePort, err = normalizePort(subStorePort); err != nil {
		return err
	}

	if httpPort == "" {
		return fmt.Errorf("listen-port 不能为空")
	}

	// 一次 Load 取同一版本的旧值，避免两次读取之间恰好热重载导致回滚错值。
	prev := config.Current()
	oldHTTP := prev.ListenPort
	oldSubStore := prev.SubStorePort

	// 持久化到 YAML 文件（保留注释和格式）
	if err := app.savePortsToYAML(httpPort, subStorePort); err != nil {
		// 写盘失败：内存保持旧值。
		//
		// 此前内存先改、写盘失败只记 Warn，结果是「本进程在新端口上跑、
		// 重启后回到旧端口」的分裂状态，且 SetPorts 仍返回 nil，
		// 调用方（GUI 外壳）根本不知道失败。既然已经返回 error 的签名，
		// 就应当让失败可见并回滚。
		config.Mutate(func(c *config.Config) {
			c.ListenPort = oldHTTP
			c.SubStorePort = oldSubStore
		})
		return err
	}

	config.Mutate(func(c *config.Config) {
		c.ListenPort = listenAddrWithPort(oldHTTP, httpPort)
		// 空 sub-store-port 是「不涉及」而非「清空」：内存保持旧值，
		// 与不写盘同一口径，避免调用方误以为废弃字段被重置。
		if subStorePort != "" {
			c.SubStorePort = subStorePort
		}
	})
	return nil
}

// listenAddrWithPort 把新端口合并到旧监听地址的主机部分。
//
// SetPorts 只接收端口，但内存里的 ListenPort 可能带主机前缀
// （127.0.0.1:8199）。直接回写裸端口后，normalizeListenAddr 会补成
// ":18080"（全网卡），而磁盘上 savePortsToYAML 保留着 IP 前缀
// （127.0.0.1:18080）——同进程的端口探测与重绑因此落到所有网卡，
// 与「只监听回环」的配置意图相反。旧地址没有主机时保持原有行为。
func listenAddrWithPort(oldAddr, port string) string {
	host, _, err := net.SplitHostPort(normalizeListenAddr(oldAddr))
	if err != nil || host == "" {
		return port
	}
	return net.JoinHostPort(host, port)
}

// normalizePort 归一化端口输入：去空白、去前缀冒号，且只接受纯数字。
//
// 带主机（127.0.0.1:18080、[::1]:18080）、多冒号或内嵌空格的输入若放行，
// 写盘时只会替换行内最后一段数字，回读必然不等于期望值（永远回滚）；
// 缺键追加时更会把 "180 80" 原样写成非法端口。因此在写盘前显式拒错。
func normalizePort(port string) (string, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(port), ":")
	if trimmed == "" {
		return "", nil
	}
	if !isAllDigits(trimmed) {
		return "", fmt.Errorf("端口只接受数字端口号: %q", port)
	}
	// 纯数字不等于合法端口：0 与 >65535 在运行期会被 normalizeListenAddr
	// 静默回落 DefaultPort，用户却以为已经换端口。这里在写盘前就拒绝，
	// 保证 SetPorts 报错时内存与磁盘都保持原样。
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("端口必须在 1-65535 之间: %q", port)
	}
	return trimmed, nil
}

// savePortsToYAML 将新端口逐行写入 YAML 配置文件，保留所有注释和格式。
//
// 【硬化 2026-12-15】此函数当前仓内零调用（GUI 外壳可能在仓外调用），
// 因此保留签名不删，只把写盘路径补齐到与 updateConfig 同级的保护：
// 与全部配置写入共用 configWriteMu 串行「读-改-写」整段、写前备份、
// YAML 预检、原子替换。此前是裸 os.WriteFile 整份覆写，
// 进程中途被杀会留半截 config.yaml，且与并发的 WebUI 保存互覆。
//
// 策略：逐行扫描，识别 listen-port / sub-store-port 行后，
// 用正则只替换行内的端口数字，保留 IP 前缀、引号、内联注释等。
func (app *App) savePortsToYAML(httpPort, subStorePort string) error {
	configPath := app.configPath
	if configPath == "" {
		return fmt.Errorf("找不到配置文件路径，无法持久化端口设置")
	}

	return app.withConfigWrite(func() error {
		raw, err := os.ReadFile(configPath)
		if err != nil {
			return fmt.Errorf("读取配置文件失败: %w", err)
		}

		updated := updatePortsInYAMLContent(string(raw), httpPort, subStorePort)

		// 无变化不写盘、不备份：与迁移侧 changed 门控一致，避免无谓改写
		// 触发热重载与 .bak 轮换。
		if updated == string(raw) {
			return nil
		}

		// 写前预检：行级替换若产生语法错误，落盘会让下次启动解析失败。
		typed := *config.OriginDefaultConfig
		if perr := yaml.Unmarshal([]byte(updated), &typed); perr != nil {
			return fmt.Errorf("端口更新后的配置无法解析，已放弃写入: %w", perr)
		}

		// 写盘前用 topLevelScalar 重读断言（对将落盘文本）：缺键/空值/
		// 引号端口静默 no-op 时在这里报错，SetPorts 回滚内存，不再假成功。
		for _, kv := range []struct{ key, want string }{
			{"listen-port", httpPort},
			{"sub-store-port", subStorePort},
		} {
			if kv.want == "" {
				continue
			}
			if got := readTopLevelPortValue(updated, kv.key); got != kv.want {
				return fmt.Errorf("端口 %s 未写入配置（期望 %q 实际 %q）", kv.key, kv.want, got)
			}
		}

		// 写前备份（与 updateConfig 同口径）：失败不阻断，但要留日志。
		if _, berr := backupConfigFile(configPath); berr != nil {
			slog.Warn("端口保存前备份失败，继续写入", "err", berr)
		}

		if err := writeFileAtomic(configPath, []byte(updated), 0o600); err != nil {
			return fmt.Errorf("写入配置文件失败: %w", err)
		}
		return nil
	})
}

// updatePortsInYAMLContent 在 YAML 文本中就地替换端口号，保留注释和格式。
//
// 支持 listen-port / listen_port 和 sub-store-port / sub_store_port 两种键名写法。
// 对每行只替换端口数字部分，IP 前缀（空/127.0.0.1/0.0.0.0）和引号原样保留。
func updatePortsInYAMLContent(content, httpPort, subStorePort string) string {
	lines := strings.Split(content, "\n")
	foundHTTP, foundSub := false, false
	for i, line := range lines {
		// 去掉行首空白和行尾 \r（Windows 换行）来做键名匹配，不改动原始行
		trimmed := strings.TrimLeft(strings.TrimRight(line, "\r"), " \t")

		switch {
		case (strings.HasPrefix(trimmed, "listen-port:") ||
			strings.HasPrefix(trimmed, "listen_port:")) && httpPort != "":
			lines[i] = replaceLinePortNum(line, httpPort)
			foundHTTP = true

		case (strings.HasPrefix(trimmed, "sub-store-port:") ||
			strings.HasPrefix(trimmed, "sub_store_port:")) && subStorePort != "":
			lines[i] = replaceLinePortNum(line, subStorePort)
			foundSub = true
		}
	}
	// 键缺失时追加而非原样写回去：旧实现静默 no-op，写盘成功却没改端口。
	// 追加在文件末尾跟随既有行尾（CRLF 文件补 \r，见第 9 节）。
	cr := ""
	for _, l := range lines {
		if strings.HasSuffix(l, "\r") {
			cr = "\r"
			break
		}
	}
	if httpPort != "" && !foundHTTP {
		lines = append(lines, "listen-port: ':"+httpPort+"'"+cr)
	}
	if subStorePort != "" && !foundSub {
		lines = append(lines, "sub-store-port: ':"+subStorePort+"'"+cr)
	}
	return strings.Join(lines, "\n")
}

// portKeyAliases 返回端口键的连字符与下划线两种写法（去重保序）。
// updatePortsInYAMLContent 两种键名都认（listen-port/listen_port），
// 回读若只认一种，替换成功也会误判未写入而回滚（安全但误拒）。
func portKeyAliases(key string) []string {
	out := []string{key}
	for _, alt := range []string{
		strings.ReplaceAll(key, "-", "_"),
		strings.ReplaceAll(key, "_", "-"),
	} {
		if alt != key {
			out = append(out, alt)
		}
	}
	return out
}

// readTopLevelPortValue 重读端口键：连字符与下划线两种键名都认，
// stripInlineComment 剥注释、Trim 引号，再取最后一个冒号后的纯数字
// 部分，与 topLevelScalar 同口径（传入实际命中的键名形态）。
func readTopLevelPortValue(content, key string) string {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimLeft(strings.TrimRight(line, "\r"), " \t")
		matched := ""
		for _, alias := range portKeyAliases(key) {
			if strings.HasPrefix(trimmed, alias+":") {
				matched = alias
				break
			}
		}
		if matched == "" {
			continue
		}
		_, v, _ := topLevelScalar(line, matched)
		if i := strings.LastIndex(v, ":"); i >= 0 {
			return v[i+1:]
		}
		return v
	}
	return ""
}

// replaceLinePortNum 替换单行 YAML 端口值中的端口号部分。
//
// 匹配规则（贪婪匹配最后一个冒号后的数字）：
//   - ":8199"          → 保留 ":"，替换 "8199"
//   - "127.0.0.1:8199" → 保留 "127.0.0.1:"，替换 "8199"
//   - "0.0.0.0:8199"   → 同上
//
// 保留行尾 \r（Windows 换行）、闭合引号、内联注释。
func replaceLinePortNum(line, newPort string) string {
	// 保留 Windows \r
	suffix := ""
	stripped := line
	if strings.HasSuffix(line, "\r") {
		suffix = "\r"
		stripped = line[:len(line)-1]
	}

	// 捕获组：
	//   1 — 一切直到最后一个冒号（含冒号），即 key + 可能的 IP 前缀
	//   2 — 紧跟冒号的端口数字
	//   3 — 端口之后（闭合引号 + 可选内联注释）
	re := regexp.MustCompile(`^(.*:)(\d+)("?\s*(?:#.*)?)$`)
	if m := re.FindStringSubmatch(stripped); m != nil {
		return m[1] + newPort + m[3] + suffix
	}

	// 旧正则只认「冒号后有数字」：纯端口字面（如 listen-port: 8199）的
	// 冒号后是空格+数字不命中、空值/只有注释也不命中，都是静默 no-op。
	// 这里按「key: value」拆开走统一重写：剥注释、剥引号、取最后一个
	// 冒号后的纯数字部分，IP 前缀与引号原样保留；空值直接补 :port。
	//
	// app-core-3：注释必须原样接回。此前先 stripInlineComment 再重拼，
	// 用户写在端口行上的说明保存一次就永久消失。
	valuePart := stripped
	comment := ""
	if idx := inlineCommentIndex(stripped); idx >= 0 {
		cut := idx
		for cut > 0 && (stripped[cut-1] == ' ' || stripped[cut-1] == '\t') {
			cut--
		}
		valuePart = stripped[:cut]
		comment = stripped[cut:]
	}
	colonIdx := strings.Index(valuePart, ":")
	if colonIdx < 0 {
		return line
	}
	keyPart := valuePart[:colonIdx+1]
	rest := strings.TrimSpace(valuePart[colonIdx+1:])
	// 值部分（可能含 IP 前缀、引号、纯数字），统一剥引号再按最后一个
	// 冒号切端口数字；无冒号且纯数字时整值即端口。
	val := strings.Trim(rest, "\"'")
	if val == "" {
		return keyPart + " ':" + newPort + "'" + comment + suffix
	}
	if i := strings.LastIndex(val, ":"); i >= 0 {
		num := val[i+1:]
		if num == "" || isAllDigits(num) {
			// 保留原引号形态：rest 前后若有引号，沿用同一种引号包回去。
			q := ""
			if len(rest) > 0 && (rest[0] == '\'' || rest[0] == '"') {
				q = string(rest[0])
			}
			return keyPart + " " + q + val[:i+1] + newPort + q + comment + suffix
		}
		return line
	}
	if isAllDigits(val) {
		q := ""
		if len(rest) > 0 && (rest[0] == '\'' || rest[0] == '"') {
			q = string(rest[0])
		}
		return keyPart + " " + q + newPort + q + comment + suffix
	}
	return line
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
