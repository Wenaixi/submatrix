# 前端多阶段：镜像内现场构建前端，避免本地 docker build 静默使用旧的
# webui/static/dist（CLAUDE.md §7/§20 陷阱）。下方 builder 的代理清空、
# GOTOOLCHAIN=auto、apt 安装与 ARG 既有处理一律保留，勿误删。
# 基础镜像未 pin digest（无网络查证真实 digest，不编造）：保持浮动标签，待有网络时按
# `docker buildx imagetools inspect node:22-bookworm-slim` 的 digest 钉住并同步三处镜像。
# 前端阶段只产出静态文件，与目标架构无关：固定在构建机平台，
# 避免 arm64 构建在 QEMU 里跑 npm ci / vite build。
FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS frontend
WORKDIR /src
# 代理只经自定义 build-arg（NPM_PROXY）透传，需要时由 `docker build --build-arg` 注入。
# 不要用 HTTP_PROXY 这类预定义 ARG 名：BuildKit 会把 daemon 的 proxies 配置自动注入
# 预定义参数（即使本文件声明了空默认值也压不住），而容器内的 127.0.0.1 是它自己，
# 代理必然连不上。下方 ENV 显式覆盖全部大小写代理变量（ENV 优先于同名 ARG）。
ARG NPM_PROXY=
ARG NPM_NO_PROXY=
ENV HTTP_PROXY=${NPM_PROXY} HTTPS_PROXY=${NPM_PROXY} http_proxy=${NPM_PROXY} https_proxy=${NPM_PROXY} ALL_PROXY=${NPM_PROXY} all_proxy=${NPM_PROXY}
# ARG 为空时保留默认回环 NO_PROXY，只有 build-arg 显式非空时才覆盖。
ENV NO_PROXY=${NPM_NO_PROXY:-localhost,127.0.0.1} no_proxy=${NPM_NO_PROXY:-localhost,127.0.0.1}
COPY frontend/package.json frontend/package-lock.json ./frontend/
RUN cd frontend && npm ci
COPY frontend/ ./frontend/
RUN cd frontend && npm run build

# 适配 Glibc 动态链接与 CGO
# 待 pin digest（无网络查证真实 digest，不编造）：有网络时按 imagetools inspect 结果钉住。
# go.mod 声明 go 1.27.0，此处仍是 1.24 + 下方 GOTOOLCHAIN=auto 自动补工具链：
# 无网络无法证实 golang:1.27-bookworm 标签存在，盲改会让构建直接失败；
# 有网络时先 `docker manifest inspect golang:1.27-bookworm` 确认再升级。
FROM golang:1.24-bookworm AS builder

WORKDIR /src
# 代理只经自定义 build-arg（GO_HTTP_PROXY）透传。先显式清空全部代理变量再跑 apt：
# BuildKit 会把 daemon 的 proxies 段注入预定义 HTTP_PROXY 等参数，而容器内的
# 127.0.0.1 是它自己，代理必然连不上并把 apt 拖死。ENV 覆盖优先于同名 ARG，
# 因此这里不声明预定义 ARG，也不写死任何回环地址。
ARG GO_HTTP_PROXY=
ARG GO_NO_PROXY=
ENV HTTP_PROXY= HTTPS_PROXY= http_proxy= https_proxy= ALL_PROXY= all_proxy=
# apt 阶段沿用什么 NO_PROXY：ARG 非空则用 build-arg，否则用默认值。
ENV NO_PROXY=${GO_NO_PROXY:-localhost,127.0.0.1} no_proxy=${GO_NO_PROXY:-localhost,127.0.0.1}
# 安装 CGO 编译工具链（换阿里云源，国内网络）——已在清代理之后执行
RUN apt-get update -o Acquire::Check-Valid-Until=false -o Acquire::http::Timeout=60 -o Acquire::Retries=5 && apt-get install -y gcc g++ && rm -rf /var/lib/apt/lists/*
# apt 完成后按透传值恢复代理，供后续 go mod download / go build 使用
ENV HTTP_PROXY=${GO_HTTP_PROXY} HTTPS_PROXY=${GO_HTTP_PROXY} http_proxy=${GO_HTTP_PROXY} https_proxy=${GO_HTTP_PROXY} ALL_PROXY=${GO_HTTP_PROXY} all_proxy=${GO_HTTP_PROXY}
# 保留前面解析出的 NO_PROXY（build-arg 非空覆盖，空则回退回环默认），不被空 ARG 清掉。
ENV NO_PROXY=${GO_NO_PROXY:-localhost,127.0.0.1} no_proxy=${GO_NO_PROXY:-localhost,127.0.0.1}
ENV GOTOOLCHAIN=auto
ENV GOPROXY=https://goproxy.cn,direct

COPY go.mod go.sum ./
RUN go mod download -x 2>&1 | tail -20; GOTOOLCHAIN=auto go mod download
COPY . .
# 用多阶段刚构建的前端产物覆盖入库 dist（COPY . . 已把 context 里的 dist
# 拷进来，必须以 frontend 阶段产物为准；先 rm -rf 清掉旧 hash 残留再 COPY --from，
# 避免已删除 chunk 的旧文件与新文件在同一层合并残留；vite emptyOutDir=true 保证无孤儿）。
RUN rm -rf webui/static/dist
COPY --from=frontend /src/webui/static/dist/ ./webui/static/dist/

# 【修复 2026-11-30】CI 传了 GITHUB_SHA / VERSION 两个 build-arg，
# 但这里原先**没有任何 ARG 声明**，build-arg 被静默丢弃；
# ldflags 也只有 -s -w，没有注入 init.go 的 Version / CurrentCommit。
# 后果：docker pull 下来的镜像永远报 `当前版本 dev-unknown`，
# /api/version 的版本号恒为空，用户无法判断是否需要更新。
# 默认值保持 dev/unknown，本地 docker build 不传参时行为不变。
ARG VERSION=dev
ARG GITHUB_SHA=unknown

RUN CGO_CFLAGS="-Os -g0" CGO_ENABLED=1 \
    go build -trimpath \
    -ldflags="-s -w -X main.Version=${VERSION} -X main.CurrentCommit=${GITHUB_SHA}" \
    -o /app/submatrix .

# 基础镜像使用带有 glibc 的 busybox
# 待 pin digest（无网络查证真实 digest，不编造）：有网络时按 imagetools inspect 结果钉住。
FROM busybox:glibc

COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /usr/share/zoneinfo/Asia/Shanghai /etc/localtime
COPY --from=builder /usr/share/zoneinfo/Asia/Shanghai /usr/share/zoneinfo/Asia/Shanghai

WORKDIR /app
ENV TZ=Asia/Shanghai
ENV RUNNING_IN_DOCKER=true
ENV HTTP_PROXY= HTTPS_PROXY= http_proxy= https_proxy= ALL_PROXY= all_proxy=

LABEL org.opencontainers.image.title="SubMatrix" \
    org.opencontainers.image.description="高性能订阅拓扑矩阵与检测筛选工具"

COPY --from=builder /app/submatrix /app/submatrix

# 非 root 运行：预建运行目录并归属 submatrix 用户，存量挂载卷须先迁移属主
# （见下方注释），否则新镜像启动后写权限不足直接失败。
RUN addgroup -g 10001 submatrix && adduser -u 10001 -G submatrix -s /bin/false -D submatrix \
    && mkdir -p /app/config /app/output \
    && chown -R submatrix:submatrix /app/config /app/output \
    && chmod 755 /app/submatrix

#
# 存量挂载卷属主迁移（从 root 镜像升级到非 root 镜像时必做）：
#   旧镜像以 root 运行，挂载进来的 config/ 与 output/ 及其全部文件均归 root 所有；
#   新镜像以 submatrix 用户运行，无法写入 root 所有的文件，启动即失败。
#   升级前任选其一处理存量卷：
#   1) 宿主机侧改属主（Linux 宿主机）：
#        chown -R 10001:10001 <宿主机 config 目录> <宿主机 output 目录>
#      或按容器内 UID/GID：docker run --rm -v <卷>:/data busybox chown -R 10001:10001 /data
#   2) 容器内一次性迁移：先以 root 启动旧镜像执行 chown，再切换到新镜像，
#      或用如下命令起一个临时容器改属主：
#        docker run --rm --user root -v <卷>:/data busybox chown -R submatrix:submatrix /data
#   Windows bind mount（Docker Desktop）不保留 Linux 属主，此步可跳过，
#   但仍建议在容器内 `id` + `touch` 验证可写性。
#   若仍以 root 挂载旧卷直接启动新镜像，表现为权限不足错误，属预期行为，
#   不是镜像损坏。

USER submatrix

EXPOSE 8199
CMD ["/app/submatrix"]
