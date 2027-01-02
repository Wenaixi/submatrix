# 安卓手机运行 SubMatrix 教程

本页只讲在 Termux 中运行 SubMatrix。另有独立项目 [Subs Free](https://github.com/sinspired/subs-free) 提供 Android 手机 APP，它不是本仓库的产物。

> 使用 Termux

## 前置条件

- 确保网络连接正常
- 建议使用 Android 7.0 及以上系统
- 需要能在 Termux 中执行命令并编辑配置文件

## 注意

程序是纯 Go 实现，当前构建不需要 Node.js 或 CGO（`CGO_ENABLED=0` 即可构建）。仓库保留基于 goja 的脚本算子代码，但未接入主程序的转换链路。

## 安装依赖

```bash
pkg update && pkg add ca-certificates which proot termux-exec -y
```

## 切换环境

每次打开终端运行 submatrix 前，建议进入完整的 Linux 环境：

```bash
termux-chroot
```

如遇到 DNS 问题，可修改 `/etc/resolv.conf`：

```bash
echo "nameserver 223.5.5.5" > /etc/resolv.conf
```

## 设置环境变量

```bash
# 临时设置
export SSL_CERT_FILE="/data/data/com.termux/files/usr/etc/tls/cert.pem"

# 持久设置
echo 'export SSL_CERT_FILE="/data/data/com.termux/files/usr/etc/tls/cert.pem"' >> ~/.bashrc
source ~/.bashrc
```

## 运行程序

本仓库当前不发布 Android APK 或现成二进制。在 Termux 中安装 Go 工具链后，从仓库根目录构建并运行：

```bash
CGO_ENABLED=0 go build -o submatrix .
./submatrix
```

首次运行写出默认配置并退出，再次运行才启动服务。

`go.mod` 要求 Go 1.27。如果 Termux 自带的 Go 版本较低，可设置 `GOTOOLCHAIN=auto`，让 Go 按 `go.mod` 自动拉取所需工具链。

## 常见问题

1. 证书错误：确认已正确设置 `SSL_CERT_FILE`。
2. 权限不足：执行 `chmod 755 submatrix`。
3. DNS 问题：修改 `/etc/resolv.conf`。
