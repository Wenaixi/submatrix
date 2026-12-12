# SubMatrix 胶水层只读审查 (main/init/stdout/assets/webui embed/Dockerfile/CI/utils/cmd/subctl)

审查方式：只读，未改源码；每条结论先追调用点（app/app.go、proxy/group_fetch.go、save/method/local.go、.github/workflows/docker.yml）再定性。
共 15 条：P0=0 / P1=2 / P2=9 / P3=4

## glue-01 [P1] 检测进行中收到 SIGTERM 只置停止标志，容器编排的优雅停机退化为 SIGKILL

- 位置：`utils/signal.go:41`
- 置信度：high

```go
	for sig := range ctrlCSigChan {
		slog.Debug("收到中断信号", "sig", sig)

		if checking.Load() {
			if ctrlCOccurred.CompareAndSwap(false, true) {
				forceClose.Store(true)
				slog.Warn("已发送停止检测信号，正在等待结果收集。再次按 Ctrl+C 将立即退出程序")
				continue
			}
		}
```

**为什么是问题**：同一分支无差别处理 SIGINT 与 SIGTERM（signal.Notify 在第 35 行同时订阅了两者）。SIGTERM 来自 docker stop / systemd / k8s 驱逐，语义是「现在退出」；但 checking=true 时它只 forceClose.Store(true) 后 continue，既不 close(stop) 也不武装第 63 行的 5 秒强制退出定时器。编排方（docker 默认 10 秒）随后 SIGKILL，正在跑的那一轮检测、尚未 SaveGroup 的组结果、可能写到一半的组 YAML 全部丢失，日志里连「被强杀」的线索都没有。

**触发条件**：容器或 systemd 里检测进行中执行 docker stop / systemctl stop / k8s 驱逐（发 SIGTERM）。

**最小修复**：把「第一次中断只停检测」的语义限定在 SIGINT：第 44 行判断改为 `if sig == syscall.SIGINT && checking.Load() {`，SIGTERM 直接落入退出分支（ShutdownHook + close(stop) + 武装 5 秒定时器）。

## glue-02 [P1] ShutdownHook 同步执行且排在强制退出定时器之前，hook 阻塞时进程永久卡住

- 位置：`utils/signal.go:53`
- 置信度：high

```go
		// 立即调用 ShutdownHook
		if ShutdownHook != nil {
			ShutdownHook()
		}
		select {
		case <-stop:
		default:
			close(stop)
		}

		// 保险：5s 后强制退出,如果二次ctrl+c,会直接退出
		time.AfterFunc(5*time.Second, func() {
			if BeforeExitHook != nil {
				BeforeExitHook() // 调用 app 注册的清理逻辑
			}
			os.Exit(0)
		})
```

**为什么是问题**：ShutdownHook（app/app.go:232 注册为 app.Shutdown + os.Exit）在信号 goroutine 里被同步调用，而 close(stop) 与 time.AfterFunc(5s) 都排在它返回之后。只要 app.Shutdown 内部等在途 HTTP 请求、等检测收尾或撞上一把被占用的锁，这两步永不执行：app.Run 的 select 等不到 stopCh，强退定时器也没被武装，进程既不能优雅退出也不会强退，只能 kill -9。第二次 Ctrl+C 同样走这条路径，再按几次也无用（ctrlCOccurred 已为 true，不进入 stop 检测分支）。

**触发条件**：非检测期间按一次 Ctrl+C，或检测期间按第二次 Ctrl+C，且 app.Shutdown 阻塞。

**最小修复**：先武装兜底再调 hook：把 close(stop) 与 time.AfterFunc 提到 ShutdownHook() 之前，hook 本身放进 `go func(){ ShutdownHook() }()`，让 5 秒定时器始终能兜住。

## glue-03 [P2] UpdateSubs 用无超时的 http.DefaultClient，且每组都调一次，可冻住整条检测流水线

- 位置：`utils/updatesubs.go:32`
- 置信度：high

```go
func makeRequest(client httpClient, method, url string) ([]byte, error) {
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+config.GlobalConfig.MihomoAPISecret)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("执行请求失败: %w", err)
	}
	defer resp.Body.Close()
```

**为什么是问题**：http.NewRequest 没有 context，调用方（第 66/74/80 行）一律传 http.DefaultClient，而 DefaultClient 没有 Timeout。app/app.go:593 在「每组检测结束」的 for 循环里同步调用 utils.UpdateSubs()，一次不可达即让整条流水线停摆：后续组不再开始、全局报告不写、通知与回调不执行，用户只看到进度条卡住。半开连接（TCP 建连成功但对端不回响应）比直接拒绝更常见，且不会触发任何 error 分支。

**触发条件**：配置了 mihomo-api-url 但该地址黑洞/半开/被限流挂住；或该口的 HTTP 服务卡死。

**最小修复**：给请求挂 context 超时：`ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second); defer cancel(); req, err := http.NewRequestWithContext(ctx, method, url, nil)`（或把调用方换成 `&http.Client{Timeout: 15*time.Second}`）。

## glue-04 [P2] 回调脚本执行无 context 与超时，脚本挂起会阻塞检测收尾且 Ctrl+C 管不住

- 位置：`utils/callback.go:126`
- 置信度：high

```go
	// 设置环境变量，传递成功节点数量
	cmd.Env = append(os.Environ(), fmt.Sprintf("SUCCESS_COUNT=%d", successCount))

	// 执行命令
	output, err := cmd.CombinedOutput()
	if err != nil {
		slog.Error(fmt.Sprintf("执行回调脚本失败: %v, 输出: %s", err, string(output)))
		return
	}
	slog.Info("回调脚本执行成功")
```

**为什么是问题**：cmd 由 exec.Command 构造（第 104/108/111/118 行），全程没有 CommandContext，CombinedOutput 会一直等到子进程自己退出。ExecuteCallback 由 app/app.go:620 在检测流程末尾同步调用：脚本里一个交互式 read、一个死循环或一次等锁，整轮检测就永远不结束。此时按 Ctrl+C 只会 forceClose（不影响已启动的子进程），ShutdownHook 里也没有 kill 这个子进程，最终仍然要 kill -9。

**触发条件**：output/ 下的回调脚本等待标准输入、进入死循环、或等待一个永不满足的条件。

**最小修复**：改用 exec.CommandContext 并给显式超时：`ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute); defer cancel(); cmd = exec.CommandContext(ctx, realScript)`；超时时 CombinedOutput 会杀掉子进程并返回 error。

## glue-05 [P2] 内嵌 MMDB 解压非原子、无截断、无校验，中断后文件永久损坏且永不重建

- 位置：`assets/maxmind_db_process.go:77`
- 置信度：high

```go
	defer zstdDecoder.Close()

	file, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("maxmind数据库文件创建失败: %w", err)
	}
	defer file.Close()

	if err := zstdDecoder.Reset(bytes.NewReader(EmbeddedMaxMindDB)); err != nil {
		return err
	}

	if _, err := io.Copy(file, zstdDecoder); err != nil {
		return fmt.Errorf("maxmind数据库文件解压失败: %w", err)
	}

	return nil
```

**为什么是问题**：解压直接写目标路径：没有 O_TRUNC、没有临时文件、没有大小或版本校验。而第 44 行的存在性判断只 `os.Stat` 一下就认为「数据库已就绪」。首次启动解压途中进程被 SIGKILL（容器启动超时强杀、OOM、用户 Ctrl+C 后 kill）、或磁盘写满，都会留下一个「文件存在但内容截断」的 GeoLite2-Country.mmdb；此后每次启动都跳过解压，maxminddb.Open 失败，地区识别与报告里的地区分布长期为空，恢复只能人工删除该文件。image 升级后内嵌 zst 变小也属同一类（残留尾部字节）。

**触发条件**：首次运行解压 MMDB 期间进程被杀 / 磁盘满 / 目录只读中途失败；或内嵌 DB 版本变小。

**最小修复**：写临时文件后原子替换并截断：`tmp := targetPath + ".tmp"; f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)`，`io.Copy` 成功后 `f.Close()` 再 `os.Rename(tmp, targetPath)`；出错路径补 `os.Remove(tmp)`。

## glue-06 [P2] CI 只 build 镜像：不构建前端、不跑 go test/vet，旧前端产物可以全绿发布

- 位置：`.github/workflows/docker.yml:43`
- 置信度：high

```go
      - name: Build and push multi-arch image
        uses: docker/build-push-action@v7
        with:
          context: .
          platforms: linux/amd64,linux/arm64
          push: true
          tags: ${{ steps.meta.outputs.tags }}
          labels: ${{ steps.meta.outputs.labels }}
          build-args: |
            GITHUB_SHA=${{ github.sha }}
            VERSION=${{ github.ref_name }}
```

**为什么是问题**：镜像里的前端完全来自 go:embed 的 webui/static/dist（webui/embed.go:9-10），而 workflow 只有 checkout → buildx → push：没有 frontend 构建步骤，没有 go test / go vet，也没有「dist 是否与 src 同步」的守卫。只改 frontend/src 忘记 npm run build 时 CI 依然全绿，发布的镜像跑旧界面；Go 代码的 vet/测试红灯同理不会拦住镜像。这是纯胶水层的风险：构建成功不等于产物正确。

**触发条件**：提交了 frontend/src 改动但未重建 webui/static/dist，或 Go 侧有 vet/测试失败，然后 push 到 master / 打 tag。

**最小修复**：在 build 之前插入：`- uses: actions/setup-node@v4`（node-version 20）、`- run: cd frontend && npm ci && npm run build`、`- run: git diff --exit-code webui/static/dist`，再补一步 `- run: go vet ./... && go test ./utils/ ./cmd/...`。

## glue-07 [P2] 基础镜像 golang:1.24 与 go.mod 的 go 1.27.0 不一致，构建依赖运行期联网下载工具链

- 位置：`Dockerfile:2`
- 置信度：high

```go
# 适配 Glibc 动态链接与 CGO
FROM golang:1.24-bookworm AS builder

# 安装 CGO 编译工具链（换阿里云源，国内网络）
RUN apt-get update -o Acquire::Check-Valid-Until=false -o Acquire::http::Timeout=60 -o Acquire::Retries=5 && apt-get install -y gcc g++ && rm -rf /var/lib/apt/lists/*

WORKDIR /src
ENV HTTP_PROXY= HTTPS_PROXY= http_proxy= https_proxy= ALL_PROXY= all_proxy=
ENV NO_PROXY=localhost,127.0.0.1
ENV GOTOOLCHAIN=auto
ENV GOPROXY=https://goproxy.cn,direct
```

**为什么是问题**：go.mod:3 要求 go 1.27.0，基础镜像只有 1.24，靠第 10 行的 GOTOOLCHAIN=auto 在构建期联网下载 1.27 工具链。第 14 行的 `go mod download -x 2>&1 | tail -20` 用管道掩盖了首个失败，真正的失败往往只剩一句含糊的 toolchain 下载错误；GOPROXY 不可达、或构建机把代理清空（本仓 10-11 月多次踩到）时构建直接失败。另外镜像内编译器版本由运行期决定，与本地 `go build` 未必一致，「本地能编、镜像编不过」时无从对照。

**触发条件**：构建环境访问不到 goproxy.cn / 工具链下载被阻断；或镜像 tag 被上游推移导致版本漂移。

**最小修复**：固定基础镜像版本：把第 2 行改为 `FROM golang:1.27-bookworm AS builder`（与 go.mod 对齐后可保留 GOTOOLCHAIN=local 以防再漂移）。

## glue-08 [P2] 孤儿包 utils/utils 只剩一个 !windows 文件，Windows 上 go build ./... 直接失败

- 位置：`utils/utils/memlimit_other.go:1`
- 置信度：high

```go
//go:build !windows

package utils

// detectSystemMemoryPlatform 在 Linux/macOS 上不通过此路径探测：
// Linux 走 detectCgroupLimit；macOS 暂未实现，返回 0 回退到用户配置。
func detectSystemMemoryPlatform() int64 {
	return 0
}
```

**为什么是问题**：utils/utils/ 目录下只有这一个文件，package 名是 utils（不是 utils/utils 的子模块语义），全仓无任何 import 引用它；真正的实现是 utils/memlimit_other.go（build tag 为 `!windows && !linux`）、utils/memlimit_linux.go、utils/memlimit_windows.go。由于该目录在 Windows 下没有任何可编译文件，`go build ./...`、`go vet ./...`、`go test ./...` 都会报 `build constraints exclude all Go files in .../utils/utils`，把整仓最常用的三条验证命令直接打断；在 Linux 上它又只是一个永远不会被导入的空包。

**触发条件**：Windows 环境执行 go build ./... / go vet ./... / go test ./...（本仓的日常验证命令）。

**最小修复**：删除整个 utils/utils/ 目录即可（等价实现已在 utils/memlimit_other.go 存在）。

## glue-09 [P2] 去重指纹对 server/path 没有长度上限，异常订阅可让 key 膨胀到 MB 级

- 位置：`utils/dedup.go:145`
- 置信度：medium

```go
	if path != "" {
		cleanedPath := cleanPath(path)
		if cleanedPath != "" && cleanedPath != "/" {
			sb.WriteString("path:")
			sb.WriteString(cleanedPath)
			sb.WriteByte('|')
		}
	}
```

**为什么是问题**：cleanDomain 对 SNI/Host 有 128 字节上限（第 220 行 `len(s) > 128` 直接丢弃），但 server（第 26-28 行，原样 ToLower 后写入）与 path（第 119-152 行，含 xhttp mode）没有任何上限；cleanPath 只切掉 `?` 之后的部分。一个订阅源给出数 MB 的 path 或 server 字符串时，每个节点的 key 都是 MB 级，DeduplicateNodes 的 seen map 与 NodeKey 写回节点 map 的 _dk 字段会把这些字符串长期驻留；本仓实测规模上万节点，内存放大到数十 GB，表现为检测中被 OOM SIGKILL（且现场没有任何「某个订阅源给了超长字段」的日志）。

**触发条件**：订阅源返回畸形或被投放的节点数据，path/server 为超长字符串（含 xhttp-opts.path）。

**最小修复**：在写入前截断：`if len(cleanedPath) > 256 { cleanedPath = cleanedPath[:256] }`；server 同理在第 27 行后加 `if len(serverAddr) > 256 { serverAddr = serverAddr[:256] }`。

## glue-10 [P2] subctl set 全量重写配置：注释全丢、文件里没写的键被默认值填平

- 位置：`cmd/subctl/config_cmds.go:123`
- 置信度：high

```go
		target, err := setPath(reflect.ValueOf(cfg), path, raw)
		if err != nil {
			return err
		}
		if err := saveConfig(c.String("config"), cfg); err != nil {
			return err
		}
		out, _ := yamlMarshal(target.Interface())
		fmt.Printf("已写入 %s = %s\n", path, strings.TrimSpace(out))
		return nil
```

**为什么是问题**：set 的链路是 loadConfig（`cfg := *config.OriginDefaultConfig` 默认值打底 + Unmarshal）→ 改一个字段 → saveConfig（整份 yaml.Marshal 覆盖，cmd/subctl/main.go:74）。goccy 的 Marshal 不保留注释与键序，且「配置文件中未显式写出的键」会按默认值落成显式值。main.go:49 的注释已实测：648 行 / 304 条注释的配置被改写成 253 行 / 0 条注释、40+ 个零值键。也就是说，一次 `subctl set listen-port :9000` 就永久丢失全部注释与「未设置即继承」的信息，回滚只能靠同目录不断累积的 .bak.*。

**触发条件**：对仓库或生产环境的 config.yaml 执行任意 subctl set / groups toggle。

**最小修复**：改为行级改键：只在目标键存在时替换该行的值（复用 app/config_migrate.go 的 renameKeyLine 思路），键不存在时报错提示手工添加，不整份 Marshal。

## glue-11 [P2] cgroup 限额只读根路径，非根 cgroup 场景静默回退到宿主机物理内存

- 位置：`utils/memlimit.go:66`
- 置信度：medium

```go
func detectCgroupLimit() int64 {
	// cgroup v2
	if b, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		s := strings.TrimSpace(string(b))
		if s != "max" {
			if v, err := strconv.ParseInt(s, 10, 64); err == nil && v > 0 {
				return v
			}
		}
	}
	// cgroup v1
	if b, err := os.ReadFile("/sys/fs/cgroup/memory/memory.limit_in_bytes"); err == nil {
		s := strings.TrimSpace(string(b))
		if v, err := strconv.ParseInt(s, 10, 64); err == nil && v > 0 {
			// v1 无限制时是接近 int64 上限的哨兵值，必须排除
			const noLimitThreshold = int64(1) << 52 // 4PB
			if v < noLimitThreshold {
				return v
			}
		}
	}
```

**为什么是问题**：两个路径都是 cgroup 根，不解析 /proc/self/cgroup 定位进程自身所在的 cgroup。在 cgroupns=host 的 Docker、systemd slice 限额、K8s host cgroup 这几种形态下，根层要么是 `max` 要么是不相关哨兵值，于是 detectCgroupLimit 返回 0，ResolveMemoryLimit 落到第 40 行的 detectSystemMemoryPlatform：容器内 /proc/meminfo 的 MemTotal 是宿主机内存，最终 GOMEMLIMIT 被设成宿主机内存的 75%，远高于真实上限，GC 永不提前加压，最终被 cgroup OOM Kill（SIGKILL，无 Go 堆栈）。即「内存限制看起来配了、日志也没报错，但事实上没生效」。

**触发条件**：容器/服务有内存上限，但限额不在 /sys/fs/cgroup 根（cgroupns=host、systemd slice、K8s host cgroup）。

**最小修复**：先读 /proc/self/cgroup 拿到相对路径，拼成 `/sys/fs/cgroup<rel>/memory.max`（v2）或 `/sys/fs/cgroup/memory<rel>/memory.limit_in_bytes`（v1）再读；两条都读不到时返回 0，而不是回退宿主机内存。

## glue-12 [P3] GOOS=ios/android 时 path.go 与 path_ios.go/path_android.go 重复定义，编译失败

- 位置：`utils/path.go:1`
- 置信度：high

```go
//go:build !setup

package utils

import (
	"log/slog"
	"os"
	"path/filepath"
)

// 没有 setup 标签时编译此文件 (便携模式)
func GetPrivateStorageDir() string {
	ex, err := os.Executable()
	if err != nil {
		slog.Error("获取程序路径失败", "error", err)
		return "."
	}
	return filepath.Dir(ex)
}
```

**为什么是问题**：path.go 的约束只有 `!setup`，而 utils/path_ios.go 的约束是 `ios`、utils/path_android.go 是 `android`，三者都定义 GetPrivateStorageDir / GetExternalStorageDir。GOOS=ios 或 GOOS=android 时两个文件同时入选同一个包，直接 `redeclared in this block` 编译失败；path_setup.go（`setup`）与移动端同时开启时同样冲突。当前 CI/镜像都不构建移动目标，所以现在是潜伏的构建地雷，而不是线上故障。

**触发条件**：GOOS=ios 或 GOOS=android 编译（gomobile / Wails 移动端构建）。

**最小修复**：把 path.go 第 1 行改为 `//go:build !setup && !ios && !android`；移动端两个文件的 tag 补成 `ios && !setup` / `android && !setup`。

## glue-13 [P3] getStdout 双平台实现零调用点，init.go 直接打 ANSI，Windows 传统控制台出现乱码

- 位置：`stdout_windows.go:11`
- 置信度：medium

```go
//go:build windows

package main

import (
	"io"

	"github.com/mattn/go-colorable"
)

func getStdout() io.Writer {
	return colorable.NewColorableStdout()
}
```

**为什么是问题**：getStdout 在 stdout_unix.go / stdout_windows.go 各有一份实现，但全仓没有任何调用点（grep 只有定义）；引入 go-colorable 的全部意义——在没有 VT 支持的 Windows 控制台上翻译 ANSI 转义——因此落空。init.go:59-66 的横幅与「重启成功」用的是 fmt.Println + 硬编码 `\033[32m`，在未开启虚拟终端处理的 cmd.exe/旧 conhost 下会显示成 `[32m...[0m` 之类的垃圾字符；同时这个未被使用的函数让 go-colorable 变成只为编译而存在的依赖。

**触发条件**：Windows 传统控制台（未启用 VT）直接运行 submatrix.exe，或设置了 SUBS_CHECK_RESTARTED=1。

**最小修复**：让彩色输出真正走封装：init.go 里用 `fmt.Fprintln(getStdout(), "\033[32m重启成功\033[0m")`（横幅同理），保持 Windows 翻译、Unix 原样直出。

## glue-14 [P3] go:embed static/* 会连同历史构建的旧 chunk 一起打包，二进制与公开静态目录持续膨胀

- 位置：`webui/embed.go:9`
- 置信度：high

```go
//go:embed templates/*
var TemplatesFS embed.FS

//go:embed static/*
var StaticFS embed.FS
```

**为什么是问题**：`static/*` 递归收纳 webui/static/dist 下的全部文件，而 dist 是提交进仓库的构建产物。当前 git 里同时存在两代 chunk：index.html 只引用 chunks/ThemeSwitch.CVRr9bsl.js、chunks/AuthShell.CxA4A0yo.js、chunks/auth.BInNKEwg.js，但目录里还留着 AuthShell.B7BQkxpW.js、ThemeSwitch.CDL22XNW.js、auth.CdD6U3YN.js 三份无人引用的旧文件。它们既进二进制（体积只增不减），也通过 /static/dist/chunks/ 对外可访问，任何人拿到旧 hash 就能取到过期前端代码；对应的 webui/templates/login.html 与 webui/static/dist/auth/login.html 也是一份内容的两个副本。

**触发条件**：每次前端重建但未清理 dist 目录就提交，累积多代带 hash 的 chunk。

**最小修复**：前端构建前清空输出目录（vite `build.emptyOutDir: true`，或构建脚本里 `rm -rf webui/static/dist/chunks`），并在 CI 里加一条「dist 目录下不允许存在未被 index.html 引用的 chunks/*.js」的检查。

## glue-15 [P3] updateSubs 恒返回 nil，全部 provider 更新失败也会打印「订阅更新完成」

- 位置：`utils/updatesubs.go:122`
- 置信度：high

```go
func updateSubs(client httpClient, names []string) error {
	for _, name := range names {
		url := config.GlobalConfig.MihomoAPIURL + "/providers/proxies/" + name
		if _, err := makeRequest(client, http.MethodPut, url); err != nil {
			// 失败时不要继续打印「成功」：成对的「失败 + 成功」日志会误导排障
			slog.Error("更新订阅失败", "name", name, "error", err)
			continue
		}
		slog.Info("成功更新订阅:", "name", name)
	}
	return nil
}
```

**为什么是问题**：循环里每个失败都只 slog.Error 后 continue，函数结尾无条件 `return nil`，于是 UpdateSubs（第 80-84 行）在 err 为 nil 时照样打印「订阅更新完成」。触发面很宽：provider 名里含空格或斜杠时 URL 拼接即失效、mihomo 口重启中、鉴权 secret 不匹配——用户看到的是「更新完成」而不是「0 个成功、N 个失败」。这与本仓此前专门修过的「失败+成功成对日志」属同一类误导，只是把误导挪到了汇总层。另外 `/providers/proxies/` + name 没有 url.PathEscape，名字含 `#` 或空格时请求本身就构造错了。

**触发条件**：所有（或部分）provider 的 PUT 请求失败，例如 mihomo 未启动、secret 不匹配、provider 名含空格。

**最小修复**：统计成功数并按结果返回：`ok := 0; ... else { ok++ }`，循环后 `if ok == 0 && len(names) > 0 { return fmt.Errorf("%d 个 provider 全部更新失败", len(names)) }`；同时把 name 用 `url.PathEscape(name)` 拼接。
