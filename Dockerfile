# CH552 统一固件（Boot0 + OnlyA + Boot0Copier + 维护台）在镜像构建期从源码自动编译并校验。
# SDCC 上游仅发布 linux/amd64 二进制，因此该阶段固定为 amd64；最终镜像仍保持多架构选择。
FROM --platform=linux/amd64 ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd AS firmware-builder
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl bzip2 python3 gcc libc6-dev nodejs \
 && rm -rf /var/lib/apt/lists/*
COPY scripts/build-ch552-firmware-docker.sh /build/scripts/
COPY firmware/Ch552WebHid /build/firmware/Ch552WebHid
RUN bash /build/scripts/build-ch552-firmware-docker.sh


FROM node:26-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33 AS builder1

WORKDIR /build
COPY ./web .
RUN rm -rf ./public/firmware/ch552-webhid
COPY --from=firmware-builder /build/web/public/firmware/ch552-webhid ./public/firmware/ch552-webhid
RUN npm ci
ARG VUE_APP_SOURCE_REVISION
RUN npm run build


FROM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS builder2
ENV GO111MODULE=on \
    CGO_ENABLED=0 \
    GOOS=linux

WORKDIR /build
ADD go.mod go.sum ./
RUN go mod download
COPY . .
# builder1 的 `npm run build` 产出在 /build/dist，复制到 go:embed 读取的目录。
#
# Docker 的 COPY --from 对目标目录执行合并而非清空覆盖；即使 .dockerignore 已排除
# 宿主机 cmd/adapter-service/dist/*，此处仍先清空再复制，确保不残留旧哈希文件。
RUN rm -rf ./cmd/adapter-service/dist
COPY --from=builder1 /build/dist ./cmd/adapter-service/dist

# 构建期自证：go:embed 缺文件时 go build 依然 exit 0（只是嵌入空目录），
# 失败会被推迟到运行时 —— 镜像能启动、访问任何页面返回 503。
# 这里在编译前就把它变成构建失败，避免发布一个前端为空的镜像。
RUN test -f cmd/adapter-service/dist/index.html \
 && grep -q 'id="app"' cmd/adapter-service/dist/index.html \
 && test "$(stat -c %s cmd/adapter-service/dist/firmware/ch552-webhid/Ch552WebHid.bin)" -eq 14336 \
 && test "$(stat -c %s cmd/adapter-service/dist/firmware/ch552-webhid/Boot0Copier.bin)" -eq 1024 \
 && test -s cmd/adapter-service/dist/firmware/ch552-webhid/manifest.json \
 && test -s cmd/adapter-service/dist/firmware/ch552-webhid/flash.html \
 && echo "嵌入前端产物：$(find cmd/adapter-service/dist -type f | wc -l) 个文件"

RUN go build -ldflags "-s -w -extldflags '-static'" -o tiku-adapter ./cmd/adapter-service \
 && go build -ldflags "-s -w" -o container-gateway ./cmd/container-gateway


# Windows 管理员脱机工具（单文件 exe）在 Linux 构建机内自动编译。
#
# PyInstaller 不能交叉编译：这里用 Wine 运行真正的 Windows x64 CPython 3.11、
# PyInstaller 和 SQLite3MC，再从源码打包并运行 --selftest。最终镜像只接收生成的
# exe，不在运行时执行它。构建阶段固定为 amd64（在 arm64 构建机上需启用 amd64 模拟），
# 主镜像仍沿用下方多架构基础镜像的默认平台选择。
FROM --platform=linux/amd64 ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd AS userexam-builder
ENV DEBIAN_FRONTEND=noninteractive \
    WINEPREFIX=/opt/wineprefix \
    WINEARCH=win64 \
    WINEDEBUG=-all \
    WINEDLLOVERRIDES=mscoree,mshtml= \
    PYTHONUTF8=1

# 官方 Python 安装器需要 32 位引导程序，运行时又是 64 位；两者缺一不可。
RUN dpkg --add-architecture i386 \
 && apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl xvfb xauth wine wine64 wine32 \
 && rm -rf /var/lib/apt/lists/*

COPY scripts/build-userexam-exe-wine.sh /build/scripts/
COPY tools/userexam-crypto/userexam_crypto.py tools/userexam-crypto/userexam_crypto.spec tools/userexam-crypto/requirements.txt tools/userexam-crypto/requirements-build.txt /build/tools/userexam-crypto/
RUN bash /build/scripts/build-userexam-exe-wine.sh


FROM ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd
ENV TZ=Asia/Shanghai TIKU_BUNDLED=1
RUN apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates tzdata nginx wget \
    && update-ca-certificates \
    && rm -rf /var/lib/apt/lists/*

# Official archives include a matching JDK. Never execute ES as root.
ARG TARGETARCH
RUN set -eu; case "$TARGETARCH" in \
    amd64) arch=x86_64; sha=2c1f137ba37355f653401dfb71a761f0a20c92ac65707035c118130bc7ca6892406705f9b9d48a53dc44be41a6fa437be05c6405f357622807043b82c2d97ce4 ;; \
    arm64) arch=aarch64; sha=6f574cbf19cd2f83590f72805f37f5b0f8344fef2970a087738e1da80f4c279476fce123cfa72f017239cb17e44c4c5127d587ba2deaad8ca9bbee339c5921f5 ;; \
    *) echo "unsupported architecture: $TARGETARCH" >&2; exit 1 ;; esac; \
    wget -q -O /tmp/es.tgz "https://artifacts.elastic.co/downloads/elasticsearch/elasticsearch-8.19.26-linux-$arch.tar.gz"; \
    echo "$sha  /tmp/es.tgz" | sha512sum --check -; \
    mkdir -p /opt/elasticsearch /var/lib/tiku-elasticsearch; \
    tar -xzf /tmp/es.tgz --no-same-owner --strip-components=1 -C /opt/elasticsearch; \
    rm /tmp/es.tgz; mkdir -p /opt/elasticsearch/logs; \
    groupadd --gid 10001 elasticsearch; \
    useradd --uid 10001 --gid 10001 --home-dir /opt/elasticsearch --no-create-home elasticsearch; \
    chown -R 10001:10001 /opt/elasticsearch/config /opt/elasticsearch/logs /var/lib/tiku-elasticsearch

COPY --from=builder2 /build/tiku-adapter /app/tiku-adapter
COPY --from=builder2 /build/container-gateway /app/container-gateway
RUN mkdir -p /app/nginx-extra /etc/nginx/ssl /usr/share/nginx/html /var/log/nginx /run/tiku-gateway

# --- 考试客户端 DB 脱机工具（管理员专用）内嵌到镜像 -------------------------
#
# 由 userexam-builder 从源码自动生成：PyInstaller 单文件 Windows PE，内含
# CPython、Tkinter 与 SQLite3MC 原生扩展，约 14 MB。管理员下载到 Windows 本机
# 即可使用，无需安装 Python。服务端只读取并下发文件，不在 Linux 容器里执行它。
#
# 构建阶段已在隔离目录跑过 --selftest；这里再次校验文件非空，避免只拷贝进一个
# 空壳。exe 不进 git，也不从宿主机 tools/userexam-crypto/dist 读取旧产物。
COPY --from=userexam-builder /build/tools/userexam-crypto/dist/userexam-crypto.exe /app/userexam-crypto.exe
RUN test -s /app/userexam-crypto.exe && chmod 0755 /app/userexam-crypto.exe

# USEREXAM_TOOL_PATH 指向镜像内路径后，管理台「未部署脱机工具（未配置
# USEREXAM_TOOL_PATH）」的提示消失，变为「已部署 + 版本号 + SHA-256」。
# 运维仍可用 `-e USEREXAM_TOOL_PATH=/…` 覆盖成自己构建的 exe
# （controller/user_exam_tool.go:35 里 os.Getenv 优先，环境变量覆盖有效）。
ENV USEREXAM_TOOL_PATH=/app/userexam-crypto.exe

# --- favicon：默认用前端内嵌版本，外部覆盖需显式启用 ------------------------
#
# web/public/favicon.ico 经 `npm run build` → web/dist/favicon.ico →
# builder2 的 `//go:embed dist` 编进二进制。运行时读的是**嵌入树**，所以
# 单纯把文件挂进容器（-v）或在这里 COPY 都**不会**生效。
#
# 真正的覆盖通道是环境变量 FAVICON_PATH：服务端启动时读它，若文件可读就
# 优先返回磁盘版本（internal/api/router.go 的 serveFavicon）。默认不设置
# = 使用内嵌 favicon.ico，与「默认注释掉」的要求一致。
#
# 启用方式（取消下面两行注释并重新构建）：
#   COPY favicon.ico /app/data/favicon.ico
#   ENV FAVICON_PATH=/app/data/favicon.ico
#
# 或在运行时挂载（无需重建镜像）：
#   docker run -v /host/my-favicon.ico:/app/data/favicon.ico \
#              -e FAVICON_PATH=/app/data/favicon.ico ...
# ENV FAVICON_PATH=/app/data/favicon.ico

# 脚本租约 UDP 快速释放端口：客户端退出或闪退前发送零明文凭据的 CXEND1
# 数据报，可在 TCP/TLS 未完成前立即释放单设备槽位；若宿主机未映射 UDP 端口，
# 客户端仍会自动回退到同源 HTTPS POST /end。设为 off 可关闭该监听。
ENV SCRIPT_LEASE_END_UDP_ADDR=:8062

# 创建数据目录用于持久化数据库文件
RUN mkdir -p /app/data

EXPOSE 8060 8680 9043 8062/udp
WORKDIR /app

# 声明数据卷用于持久化
VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=15s --start-period=30s --retries=3 CMD ["/app/container-gateway", "--healthcheck"]
ENTRYPOINT ["/app/container-gateway"]
