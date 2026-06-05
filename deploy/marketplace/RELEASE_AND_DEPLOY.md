# Marketplace 镜像发布与部署流程

本文档只说明镜像仓库流程：本地构建并上传多架构镜像、在服务器拉取镜像、运行容器。这里不要求上传 GitHub 代码仓库。

示例固定使用：

- GitHub 用户名：`xnvf`
- 镜像仓库：`ghcr.io/xnvf/marketplace`
- GitHub Token 占位：`xx`
- 本地项目目录：`/root/marketplace`
- 服务器部署目录：`/opt/marketplace-deploy`

不要把真实 token 写入文档、脚本或 git 历史。下面所有 `xx` 都是占位符。

## 1. 当前已上传的镜像

已经上传到 GHCR：

```bash
ghcr.io/xnvf/marketplace:1.0.0
ghcr.io/xnvf/marketplace:latest
```

当前远端 digest：

```bash
sha256:7a33e79e2d842dd91c6b00205f3d0466140de58770647814793bd11136ac8854
```

该镜像是多架构镜像，包含：

```text
linux/amd64
linux/arm64
```

所以在 x86_64/amd64 服务器和 arm64 服务器上都可以直接拉取，不需要手动指定 `--platform`。

## 2. 本地登录 GHCR

在本地构建机执行：

```bash
echo "xx" | docker login ghcr.io -u xnvf --password-stdin
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `echo "xx"` | 把 GitHub Token 传给 Docker。实际使用时把 `xx` 换成真实 token。 |
| `docker login ghcr.io -u xnvf --password-stdin` | 登录 GitHub Container Registry，后续才能上传或拉取私有镜像。 |

Token 权限要求：

| 场景 | Token 权限 |
| --- | --- |
| 上传镜像 | `write:packages` |
| 拉取私有镜像 | `read:packages` |
| 删除镜像 | `delete:packages` |

## 3. 本地构建并上传多架构镜像

在本地项目目录执行：

```bash
cd /root/marketplace
docker run --privileged --rm tonistiigi/binfmt --install amd64,arm64
docker buildx inspect marketplace-multi >/dev/null 2>&1 || docker buildx create --name marketplace-multi --driver docker-container --bootstrap
docker buildx use marketplace-multi
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
docker buildx build \
  --builder marketplace-multi \
  --platform linux/amd64,linux/arm64 \
  --build-arg VERSION=1.0.0 \
  --build-arg BUILD_TIME="$BUILD_TIME" \
  -t ghcr.io/xnvf/marketplace:1.0.0 \
  -t ghcr.io/xnvf/marketplace:latest \
  --push .
docker buildx imagetools inspect ghcr.io/xnvf/marketplace:1.0.0
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `cd /root/marketplace` | 进入本地项目目录，Dockerfile 和源码都在这个目录下。 |
| `docker run --privileged --rm tonistiigi/binfmt --install amd64,arm64` | 安装跨架构构建支持，让一台机器可以构建 amd64 和 arm64 镜像。 |
| `docker buildx inspect marketplace-multi ... || docker buildx create ...` | 如果 builder 不存在就创建，存在则跳过。 |
| `docker buildx use marketplace-multi` | 切换到多架构 builder。 |
| `BUILD_TIME=...` | 生成 UTC 构建时间，写入程序版本信息。 |
| `docker buildx build --platform linux/amd64,linux/arm64 ... --push .` | 同时构建 amd64 和 arm64 镜像，并直接上传到 GHCR。 |
| `-t ghcr.io/xnvf/marketplace:1.0.0` | 发布固定版本 tag，生产建议使用固定版本。 |
| `-t ghcr.io/xnvf/marketplace:latest` | 同步更新 latest tag，适合测试环境拉最新版本。 |
| `docker buildx imagetools inspect ...` | 检查远端镜像 manifest，确认包含 amd64 和 arm64。 |

验证输出里应该能看到：

```text
Platform:    linux/amd64
Platform:    linux/arm64
```

## 4. 服务器拉取镜像

如果镜像是私有包，先登录 GHCR：

```bash
echo "xx" | docker login ghcr.io -u xnvf --password-stdin
```

拉取固定版本镜像：

```bash
docker pull ghcr.io/xnvf/marketplace:1.0.0
```

检查镜像架构和版本：

```bash
docker image inspect ghcr.io/xnvf/marketplace:1.0.0 --format '{{.RepoDigests}} {{.Architecture}} {{.Os}}'
docker run --rm ghcr.io/xnvf/marketplace:1.0.0 ./marketplace -version
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `docker login ghcr.io ...` | 登录 GHCR，私有镜像必须登录后才能拉取。 |
| `docker pull ghcr.io/xnvf/marketplace:1.0.0` | 拉取固定版本镜像。Docker 会按服务器 CPU 架构自动选择 amd64 或 arm64。 |
| `docker image inspect ...` | 查看本机实际拉取的镜像 digest、架构和系统。 |
| `docker run --rm ... ./marketplace -version` | 不启动服务，只运行版本命令，确认镜像可执行。 |

## 5. 单容器运行命令

单容器运行需要你已有外部 PostgreSQL 和 ClickHouse。适合已有数据库的生产环境。

```bash
docker run -d \
  --name marketplace-app \
  --restart unless-stopped \
  -p 28083:28083 \
  --read-only \
  --tmpfs /tmp \
  --log-opt max-size=100m \
  --log-opt max-file=5 \
  -e MARKETPLACE_WEB_ROOT=/app/web/marketplace \
  -e MARKETPLACE_CONFIG=/app/configs/marketplace.json \
  -e MARKETPLACE_AUTH_PASSWORD='替换成强密码' \
  -e MARKETPLACE_POSTGRES_DSN='host=postgres-host port=5432 user=marketplace password=替换成数据库密码 dbname=marketplace sslmode=disable' \
  -e MARKETPLACE_CLICKHOUSE_URL='http://clickhouse-host:8123' \
  -e MARKETPLACE_CLICKHOUSE_DB=marketplace \
  -e MARKETPLACE_CLICKHOUSE_USER=marketplace \
  -e MARKETPLACE_CLICKHOUSE_PASSWORD='替换成ClickHouse密码' \
  -e MARKETPLACE_RETENTION_DAYS=30 \
  ghcr.io/xnvf/marketplace:1.0.0
```

命令作用：

| 参数 | 作用 |
| --- | --- |
| `docker run -d` | 后台启动容器。 |
| `--name marketplace-app` | 设置容器名。 |
| `--restart unless-stopped` | Docker 重启后自动拉起容器，除非手动停止。 |
| `-p 28083:28083` | 将服务器 `28083` 端口映射到容器 `28083` 端口。 |
| `--read-only` | 容器根文件系统只读，降低运行期写入风险。 |
| `--tmpfs /tmp` | 给临时目录提供内存文件系统。 |
| `--log-opt max-size=100m` | Docker 日志单文件最大 100MB。 |
| `--log-opt max-file=5` | Docker 日志最多保留 5 个文件。 |
| `MARKETPLACE_AUTH_PASSWORD` | 管理员密码，必须替换成强密码。 |
| `MARKETPLACE_POSTGRES_DSN` | PostgreSQL 连接串。 |
| `MARKETPLACE_CLICKHOUSE_*` | ClickHouse 连接配置。 |
| `MARKETPLACE_RETENTION_DAYS` | 指标数据保留天数。 |

验证运行：

```bash
docker ps --filter name=marketplace-app
docker logs --tail=100 marketplace-app
curl -fsS http://127.0.0.1:28083/api/health
```

## 6. Compose 运行完整平台

如果服务器上没有现成 PostgreSQL 和 ClickHouse，用 Compose 一起启动完整平台。

部署目录：

```bash
/opt/marketplace-deploy
```

创建部署目录：

```bash
mkdir -p /opt/marketplace-deploy/configs
cd /opt/marketplace-deploy
```

需要放入两个文件：

```text
/opt/marketplace-deploy/docker-compose.yml
/opt/marketplace-deploy/configs/marketplace.json
```

如果是在当前机器，可以从项目里复制：

```bash
cp /root/marketplace/deploy/marketplace/docker-compose.yml /opt/marketplace-deploy/docker-compose.yml
cp /root/marketplace/configs/marketplace.json /opt/marketplace-deploy/configs/marketplace.json
cp /root/marketplace/deploy/marketplace/.env.example /opt/marketplace-deploy/.env
```

编辑 `.env`：

```bash
nano /opt/marketplace-deploy/.env
```

至少确认：

```bash
MARKETPLACE_IMAGE=ghcr.io/xnvf/marketplace:1.0.0
MARKETPLACE_AUTH_PASSWORD=replace-with-long-random-admin-password
MARKETPLACE_PG_PASSWORD=replace-with-long-random-postgres-password
MARKETPLACE_CH_PASSWORD=replace-with-long-random-clickhouse-password
MARKETPLACE_PORT=28083
MARKETPLACE_RETENTION_DAYS=30
MARKETPLACE_DOCKER_LOG_MAX_SIZE=100m
MARKETPLACE_DOCKER_LOG_MAX_FILE=5
```

启动：

```bash
cd /opt/marketplace-deploy
echo "xx" | docker login ghcr.io -u xnvf --password-stdin
docker compose --env-file .env pull
docker compose --env-file .env up -d
docker compose --env-file .env ps
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `mkdir -p /opt/marketplace-deploy/configs` | 创建独立部署目录。这个目录只存部署文件和配置，不依赖代码仓库。 |
| `cp ... docker-compose.yml` | 拿到完整平台的 Compose 编排文件。 |
| `cp ... marketplace.json` | 拿到应用默认配置文件。 |
| `cp ... .env.example ... .env` | 生成服务器运行环境变量文件。 |
| `nano .env` | 修改密码、端口、镜像版本、日志限制和保留天数。 |
| `docker compose --env-file .env pull` | 拉取应用、PostgreSQL、ClickHouse 镜像。 |
| `docker compose --env-file .env up -d` | 后台启动完整平台。 |
| `docker compose --env-file .env ps` | 查看容器是否 running/healthy。 |

启动后访问：

```text
http://服务器IP:28083
```

## 7. 后续升级镜像

本地发布新版本，例如 `1.0.1`：

```bash
cd /root/marketplace
echo "xx" | docker login ghcr.io -u xnvf --password-stdin
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
docker buildx build \
  --builder marketplace-multi \
  --platform linux/amd64,linux/arm64 \
  --build-arg VERSION=1.0.1 \
  --build-arg BUILD_TIME="$BUILD_TIME" \
  -t ghcr.io/xnvf/marketplace:1.0.1 \
  -t ghcr.io/xnvf/marketplace:latest \
  --push .
docker buildx imagetools inspect ghcr.io/xnvf/marketplace:1.0.1
```

服务器升级：

```bash
cd /opt/marketplace-deploy
nano .env
docker compose --env-file .env pull
docker compose --env-file .env up -d
docker compose --env-file .env ps
```

升级时把 `.env` 里的：

```bash
MARKETPLACE_IMAGE=ghcr.io/xnvf/marketplace:1.0.0
```

改为：

```bash
MARKETPLACE_IMAGE=ghcr.io/xnvf/marketplace:1.0.1
```

PostgreSQL 和 ClickHouse 数据在 Docker volume 中，正常 `up -d` 升级不会删除数据。

不要执行：

```bash
docker compose --env-file .env down -v
```

这个命令会删除数据卷，等同于清空生产数据库。
