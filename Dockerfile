FROM node:26-alpine@sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5 AS builder1

WORKDIR /build
COPY ./web .
RUN npm ci && npm run build


FROM golang:1.27.5@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS builder2
ENV GO111MODULE=on \
    CGO_ENABLED=0 \
    GOOS=linux

WORKDIR /build
ADD go.mod go.sum ./
RUN go mod download
COPY . .
# builder1 的 `npm run build` 产出在 /build/dist，复制到 go:embed 读取的目录。
#
# 注意 COPY . . 会把宿主机的 cmd/adapter-service/dist/ 也带进来（如果本地构建过），
# 所以这一行是**覆盖**而不是「补上」；体积上也只可能变小（宿主的可能含旧哈希文件）。
COPY --from=builder1 /build/dist ./cmd/adapter-service/dist

# 构建期自证：go:embed 缺文件时 go build 依然 exit 0（只是嵌入空目录），
# 失败会被推迟到运行时 —— 镜像能启动、访问任何页面返回 503。
# 这里在编译前就把它变成构建失败，避免发布一个前端为空的镜像。
RUN test -f cmd/adapter-service/dist/index.html \
 && grep -q 'id="app"' cmd/adapter-service/dist/index.html \
 && echo "嵌入前端产物：$(find cmd/adapter-service/dist -type f | wc -l) 个文件"

RUN go build -ldflags "-s -w -extldflags '-static'" -o tiku-adapter ./cmd/adapter-service \
 && go build -ldflags "-s -w" -o container-gateway ./cmd/container-gateway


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
# 这个 exe 是 PyInstaller 打的**单文件 Windows PE**（约 14.8 MB，自带 Python
# 运行时与 SQLite3MC 原生扩展），管理员下载到本机双击即可用，无需装 Python。
# 服务端从不执行它，只把它原样发出去（controller/user_exam_tool.go:137
# `http.ServeContent`），所以宿主是 alpine/Linux 也不影响。
#
# 它**不进 git**：.gitignore:56 排除 tools/userexam-crypto/dist/*（15 MB 的
# 二进制放进去会永久污染历史，且每次重建都产生新 blob）。因此镜像构建前必须
# 先在宿主机跑一次 `tools/userexam-crypto/build-exe.ps1` 产出该文件。
#
# 缺失时的处置由 ARG WITH_USEREXAM_TOOL 决定（默认 1 = 要求存在）：
#
#   1（默认，本地/发布构建）→ 缺 exe 直接失败，不产出「管理台显示未部署」的假成功镜像。
#   0（CI 的 docker 作业）  → 跳过内嵌，镜像照常构建，管理台如实显示「未部署脱机工具」。
#
# 为什么需要 0：exe 由 PyInstaller 在 **Windows** 上构建（build-exe.ps1 明确要求
# 64 位 CPython 3.11 + PyInstaller 6.x），Linux runner 造不出来；而 exe 又被
# .gitignore 排除，checkout 后必然不存在。若只有「必须有」一种行为，CI 的 docker
# 作业会永久红 —— 那是假红，比跳过更糟（会训练人忽略这条）。
ARG WITH_USEREXAM_TOOL=1

# COPY 不能条件化，所以用 shell 完成三件事：判断、复制、权限。
# 目录先建好，保证 ARG=0 时 ENV 指向的路径存在性检查不会误报（文件仍不存在的语义正确）。
RUN --mount=type=bind,source=tools/userexam-crypto/dist,target=/src,ro \
    if [ "$WITH_USEREXAM_TOOL" = "1" ]; then \
        test -s /src/userexam-crypto.exe || { \
            echo "缺少脱机工具：请先运行 tools/userexam-crypto/build-exe.ps1 生成 dist/userexam-crypto.exe，" >&2; \
            echo "或显式声明 --build-arg WITH_USEREXAM_TOOL=0 以跳过内嵌（管理台会如实显示未部署）。" >&2; \
            exit 1; \
        }; \
        mkdir -p /app && cp /src/userexam-crypto.exe /app/userexam-crypto.exe \
        && chmod 0755 /app/userexam-crypto.exe; \
    else \
        echo "WITH_USEREXAM_TOOL=0：跳过内嵌脱机工具，管理台将显示「未部署脱机工具」。" >&2; \
    fi

# USEREXAM_TOOL_PATH 指向镜像内路径后，管理台「未部署脱机工具（未配置
# USEREXAM_TOOL_PATH）」的提示消失，变为「已部署 + 版本号 + SHA-256」。
# 运维仍可用 `-e USEREXAM_TOOL_PATH=/…` 覆盖成自己构建的 exe
# （controller/user_exam_tool.go:35 里 os.Getenv 优先，环境变量覆盖有效）。
# 这里不需要让路径跟着 WITH_USEREXAM_TOOL 走：
#
# describeUserExamTool（controller/user_exam_tool.go:116-131）的判定是
#   路径为空        → Reason="未配置 USEREXAM_TOOL_PATH"，Available=false
#   os.Open 失败    → Reason="脱机工具不可读"，Available=false
# 两种情况都是 Available=false，前端都会如实显示「未部署」。所以 ARG=0 时
# 路径指向不存在的文件**不会**造成假「已部署」——判定读的是文件本身，不是路径非空。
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

# 创建数据目录用于持久化数据库文件
RUN mkdir -p /app/data

EXPOSE 8060 8680 9043
WORKDIR /app

# 声明数据卷用于持久化
VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=15s --start-period=30s --retries=3 CMD ["/app/container-gateway", "--healthcheck"]
ENTRYPOINT ["/app/container-gateway"]
