# 使用 bash 作为默认 shell
SHELL=/usr/bin/env bash

# 定义变量
BINARY := submatrix
COMMIT := $(shell git rev-parse --short HEAD)
COMMIT_TIMESTAMP := $(shell git log -1 --format=%ct)
VERSION := $(shell git describe --tags --abbrev=0)
GO_BIN := go

# 构建标志
CGO_ENABLED := 0
FLAGS := -trimpath
LDFLAGS := -s -w -X main.Version=$(VERSION) -X main.CurrentCommit=$(COMMIT)

# 声明伪目标
.PHONY: all build run gotool clean help check-dist \
		linux-amd64 linux-arm64 linux-arm linux-386 \
		windows-amd64 windows-arm64 windows-386 \
		darwin-amd64 darwin-arm64 \
		build-all gen-win

# 默认目标：整理代码并编译当前环境
all: build

# 公共新鲜度校验：所有发布目标依赖本目标，先构建前端再比对 dist，过期直接报错。
# 单独执行 `make check-dist` 亦可；build / 各平台 / build-all 共用，不改交叉编译逻辑。
check-dist:
	cd frontend && npm run build
	@if ! git diff --exit-code -- webui/static/dist; then \
		echo "错误：webui/static/dist 与前端构建产物不一致（dist 已过期），请先提交构建产物" >&2; \
		git status --short -- webui/static/dist >&2; \
		exit 1; \
	fi
	@if [ -n "$$(git status --porcelain -- webui/static/dist)" ]; then \
		echo "错误：webui/static/dist 存在未跟踪或未提交产物（可能是新 chunk），请提交后重试：" >&2; \
		git status --porcelain -- webui/static/dist >&2; \
		exit 1; \
	fi

# 默认构建：当前环境（前端先构建并校验 dist 新鲜度，过期直接报错）
build: check-dist
	$(GO_BIN) generate ./...
	$(GO_BIN) build -o $(BINARY) $(FLAGS) -ldflags "$(LDFLAGS)"

# 直接运行 Go 主程序
run:
	$(GO_BIN) run .

# 运行 Go 工具链：整理依赖、格式化、静态检查
gotool:
	$(GO_BIN) mod tidy
	$(GO_BIN) fmt ./...
	$(GO_BIN) vet ./...

# 清理
clean:
	@if [ -f $(BINARY) ]; then rm -f $(BINARY); fi
	@rm -rf build/

# Linux 平台 (4 个)
linux-amd64: check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=amd64 $(GO_BIN) build -o $(BINARY)_linux_amd64 $(FLAGS) -ldflags "$(LDFLAGS)"

linux-arm64: check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=arm64 $(GO_BIN) build -o $(BINARY)_linux_arm64 $(FLAGS) -ldflags "$(LDFLAGS)"

linux-arm: check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=arm GOARM=7 $(GO_BIN) build -o $(BINARY)_linux_armv7 $(FLAGS) -ldflags "$(LDFLAGS)"

linux-386: check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=386 $(GO_BIN) build -o $(BINARY)_linux_386 $(FLAGS) -ldflags "$(LDFLAGS)"

# Windows 平台需要先 go generate
gen-win:
	$(GO_BIN) generate ./...

windows-amd64: gen-win check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=windows GOARCH=amd64 $(GO_BIN) build -o $(BINARY)_windows_amd64.exe $(FLAGS) -ldflags "$(LDFLAGS)"

windows-arm64: gen-win check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=windows GOARCH=arm64 $(GO_BIN) build -o $(BINARY)_windows_arm64.exe $(FLAGS) -ldflags "$(LDFLAGS)"

windows-386: gen-win check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=windows GOARCH=386 $(GO_BIN) build -o $(BINARY)_windows_386.exe $(FLAGS) -ldflags "$(LDFLAGS)"

# Darwin 平台 (2 个)
darwin-amd64: check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=darwin GOARCH=amd64 $(GO_BIN) build -o $(BINARY)_darwin_amd64 $(FLAGS) -ldflags "$(LDFLAGS)"

darwin-arm64: check-dist
	CGO_ENABLED=$(CGO_ENABLED) GOOS=darwin GOARCH=arm64 $(GO_BIN) build -o $(BINARY)_darwin_arm64 $(FLAGS) -ldflags "$(LDFLAGS)"

# 构建所有指定平台
build-all: check-dist
	@mkdir -p build
	@CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=amd64 $(GO_BIN) build -o build/$(BINARY)_linux_amd64 $(FLAGS) -ldflags "$(LDFLAGS)"; \
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=arm64 $(GO_BIN) build -o build/$(BINARY)_linux_arm64 $(FLAGS) -ldflags "$(LDFLAGS)"; \
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=arm GOARM=7 $(GO_BIN) build -o build/$(BINARY)_linux_armv7 $(FLAGS) -ldflags "$(LDFLAGS)"; \
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=386 $(GO_BIN) build -o build/$(BINARY)_linux_386 $(FLAGS) -ldflags "$(LDFLAGS)"; \
	$(MAKE) gen-win; \
	CGO_ENABLED=$(CGO_ENABLED) GOOS=windows GOARCH=amd64 $(GO_BIN) build -o build/$(BINARY)_windows_amd64.exe $(FLAGS) -ldflags "$(LDFLAGS)"; \
	CGO_ENABLED=$(CGO_ENABLED) GOOS=windows GOARCH=arm64 $(GO_BIN) build -o build/$(BINARY)_windows_arm64.exe $(FLAGS) -ldflags "$(LDFLAGS)"; \
	CGO_ENABLED=$(CGO_ENABLED) GOOS=windows GOARCH=386 $(GO_BIN) build -o build/$(BINARY)_windows_386.exe $(FLAGS) -ldflags "$(LDFLAGS)"; \
	CGO_ENABLED=$(CGO_ENABLED) GOOS=darwin GOARCH=amd64 $(GO_BIN) build -o build/$(BINARY)_darwin_amd64 $(FLAGS) -ldflags "$(LDFLAGS)"; \
	CGO_ENABLED=$(CGO_ENABLED) GOOS=darwin GOARCH=arm64 $(GO_BIN) build -o build/$(BINARY)_darwin_arm64 $(FLAGS) -ldflags "$(LDFLAGS)"

# 帮助信息
help:
# 	@chcp 65001 >nul
	@echo "make              - 整理 Go 代码并编译当前环境的二进制文件"
	@echo "make build        - 编译当前环境的二进制文件"
	@echo "make run          - 直接运行 Go 代码"
	@echo "make gotool       - 运行 Go 工具 'mod tidy', 'fmt' 和 'vet'"
	@echo "make clean        - 移除二进制文件和构建目录"
	@echo "make linux-amd64  - 编译 Linux/amd64 二进制文件"
	@echo "make linux-arm64  - 编译 Linux/arm64 二进制文件"
	@echo "make linux-arm    - 编译 Linux/armv7 二进制文件"
	@echo "make linux-386    - 编译 Linux/386 二进制文件"
	@echo "make windows-amd64 - 编译 Windows/amd64 二进制文件 (含 go generate)"
	@echo "make windows-arm64 - 编译 Windows/arm64 二进制文件 (含 go generate)"
	@echo "make windows-386  - 编译 Windows/386 二进制文件 (含 go generate)"
	@echo "make darwin-amd64 - 编译 macOS/amd64 二进制文件"
	@echo "make darwin-arm64 - 编译 macOS/arm64 二进制文件"
	@echo "make build-all    - 编译所有指定平台的二进制文件到 build/ 目录"
	@echo "make gen-win      - 执行 go generate (仅 Windows 构建需要)"
	@echo "make help         - 显示此帮助信息"
