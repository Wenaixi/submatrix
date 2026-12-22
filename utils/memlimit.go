package utils

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ResolveMemoryLimit 计算最终要设置的 Go 运行时软内存上限（字节）。
//
// 优先级：
//  1. 显式 GOMEMLIMIT=off → 返回 0（Go 官方语义：关闭上限，不再探测）
//  2. 用户显式配置 configMB（>0 时直接采用，单位 MB，不受 ratio 影响）
//  3. 已设置 GOMEMLIMIT 环境变量 → 直接采用该值（用户对 Go 运行时的显式意图）
//  4. 存在 cgroup 内存限制（容器 --memory、K8s/Podman 限额，或根 cgroup 的真实边界）→ 按 ratio 打折采用
//  5. 都没有 → 探测系统物理内存，按 ratio 打折
//  6. 都探测不到 → 返回 0，调用方跳过 SetMemoryLimit，沿用 Go 运行时默认行为
//
// 容器判定刻意不参与 3/4 的门控：Docker、K8s/containerd、Podman 的
// cgroup v2 容器里 /proc/1/cgroup 往往只有 "0::/"，也不一定有 /.dockerenv，
// 靠标志文件识别会把这些容器当成裸机，转而按宿主物理内存设上限，
// 反而让容器内存限额失效（config-utils-r1）。显式环境变量与真实 cgroup
// 限额本身就不依赖「是不是容器」这个判断。
func ResolveMemoryLimit(configMB int, ratio float64) int64 {
	// off 是 Go 运行时的显式「关闭上限」：必须最先返回，
	// 否则会被下面的 cgroup/物理内存兜底重新设上限，用户的显式意图静默失效。
	if v := strings.TrimSpace(os.Getenv("GOMEMLIMIT")); strings.EqualFold(v, "off") {
		return 0
	}
	if configMB > 0 {
		return int64(configMB) << 20
	}
	if ratio <= 0 || ratio > 1 {
		ratio = 0.75
	}

	// 显式 GOMEMLIMIT 始终优先：Go 运行时启动时本就认它，这里再覆盖成
	// 别的值只会让用户的显式设置静默失效。
	if v := os.Getenv("GOMEMLIMIT"); v != "" {
		if parsed, err := parseGoMemLimit(v); err == nil && parsed > 0 {
			return parsed
		}
	}
	// cgroup 限额存在即采纳：带 cgroup namespace 的容器里根 cgroup 就是
	// 容器自己的限额；裸机根 cgroup 通常为 max（探测返回 0），不会误取。
	if cgLimit := detectCgroupLimit(); cgLimit > 0 {
		return int64(float64(cgLimit) * ratio)
	}

	if total := detectSystemMemoryPlatform(); total > 0 {
		return int64(float64(total) * ratio)
	}
	return 0
}

// detectCgroupLimit 探测 Linux cgroup v2/v1 的内存上限（字节）。
// 非 Linux 或文件不存在时直接读取失败，返回 0，不需要按平台加 build tag。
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
	return 0
}

// parseGoMemLimit 解析 GOMEMLIMIT 格式的字符串（如 "1500MiB"、"1.5GiB"、
// "800000000"），返回字节数。格式与 Go 运行时本身识别的 GOMEMLIMIT 一致。
func parseGoMemLimit(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "off") {
		return 0, fmt.Errorf("空值或 off")
	}

	units := []struct {
		suffix string
		mult   float64
	}{
		{"TiB", 1 << 40},
		{"GiB", 1 << 30},
		{"MiB", 1 << 20},
		{"KiB", 1 << 10},
		{"B", 1},
	}
	for _, u := range units {
		if before, ok := strings.CutSuffix(s, u.suffix); ok {
			f, err := strconv.ParseFloat(before, 64)
			if err != nil {
				return 0, err
			}
			return int64(f * u.mult), nil
		}
	}
	f, err := strconv.ParseFloat(s, 64) // 无单位，按字节数处理
	if err != nil {
		return 0, err
	}
	return int64(f), nil
}
