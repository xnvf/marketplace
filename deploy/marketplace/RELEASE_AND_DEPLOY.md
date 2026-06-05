# Marketplace 镜像发布与部署流程

本文档只说明镜像仓库流程：本地构建并上传多架构镜像、服务器拉取镜像、运行容器。这里不要求上传 GitHub 代码仓库。

示例固定使用：

- GitHub 用户名：`xnvf`
- 镜像仓库：`ghcr.io/xnvf/marketplace`
- GitHub Token 占位：`xx`
- 本地项目目录：`/root/marketplace`
- 服务器部署目录：`/opt/marketplace-deploy`
- 服务器数据目录：`/opt/marketplace-data`

不要把真实 token 写入文档、脚本或 git 历史。下面所有 `xx` 都是占位符。

## 1. 数据库与数据保留

Marketplace 使用两个数据库，各自职责不同：

| 组件 | 类型 | 职责 |
| --- | --- | --- |
| PostgreSQL | 关系型业务数据库 | 用户、密钥、渠道、模型资产、余额、充值、账单、使用记录等强一致商业数据。 |
| ClickHouse | 分析型数据库 | 高吞吐运行指标、模型健康度、看板采样等分析数据。 |

商业数据默认永久保存。账单、充值订单、余额流水、使用记录、请求日志不会被“运行指标保留天数”自动清理。

运行指标保留天数可以在前端改：`系统设置 -> 运维 -> 运行指标 -> 指标保留天数`。

| 值 | 含义 |
| --- | --- |
| `0` | 永久保留运行指标。默认值。 |
| `N > 0` | 只清理超过 N 天的运行指标采样。 |

Docker 容器自身 stdout/stderr 日志轮转不是应用内数据，不能在前端热修改；它属于容器运行参数，需要改 `.env` 后重建容器。

Compose 生产部署默认使用宿主机 bind mount，不使用 opaque Docker named volume。业务数据和运行数据默认落在：

| 宿主机目录 | 容器目录 | 数据 |
| --- | --- | --- |
| `/opt/marketplace-data/postgres` | `/var/lib/postgresql/data` | PostgreSQL 业务数据：用户、密钥、渠道、模型资产、余额、充值、账单、使用记录等。 |
| `/opt/marketplace-data/clickhouse` | `/var/lib/clickhouse` | ClickHouse 分析数据：运行指标、模型健康度、看板采样等。 |
| `/opt/marketplace-data/downloads` | `/app/downloads` | 平台运行生成或下载的文件。 |

如果服务器有独立数据盘，改 `.env` 的 `MARKETPLACE_DATA_DIR` 即可，例如 `/data/marketplace`。

旧版部署如果使用过 Docker named volume，新的 `deploy.sh` 会检测旧 volume。当旧 volume 存在、但 `MARKETPLACE_DATA_DIR/postgres` 还没有初始化时，脚本会中止，避免升级后连接到空数据库。不要在数据库运行时直接复制 `/var/lib/docker/volumes/.../_data`；迁移应先停服务并做数据库备份/恢复。确认是全新安装时，可以临时设置 `MARKETPLACE_IGNORE_LEGACY_VOLUMES=1` 跳过保护。

## 2. 并发能力边界

PostgreSQL 和 ClickHouse 都能支撑生产级负载，但万人、十万人级并发不是靠单个数据库硬扛。

生产扩展应同时做：

| 层级 | 做法 |
| --- | --- |
| Marketplace 应用 | 无状态多副本、负载均衡、连接池、超时和限流。 |
| PostgreSQL | 独立高性能实例、足够连接数、索引、慢查询治理、必要时读副本。 |
| ClickHouse | 独立磁盘和内存资源、分区/TTL/批量写入、必要时集群化。 |
| 日志与指标 | 异步写入、批量写入、降采样、限流保护。 |
| 攻击流量 | 前置 WAF/CDN/网关限流，平台内 IP 黑名单和风控作为第二层。 |

Compose 一机三容器适合测试、小规模生产或单机部署。十万人级并发应把数据库拆到独立实例或托管数据库，并横向扩容 Marketplace 应用。

## 3. 当前镜像

完整平台运行时只从 `ghcr.io/xnvf` 拉取镜像，不依赖 Docker Hub。当前发布版本：

```bash
ghcr.io/xnvf/marketplace:1.0.1
ghcr.io/xnvf/marketplace:latest
ghcr.io/xnvf/marketplace-postgres:16-alpine
ghcr.io/xnvf/marketplace-clickhouse:24-alpine
```

这些镜像只同步生产部署需要的两个架构：

```text
linux/amd64
linux/arm64
```

所以在 x86_64/amd64 服务器和 arm64 服务器上都可以直接拉取，不需要手动指定 `--platform`。

## 4. 本地登录 GHCR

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

## 5. 本地构建并上传多架构镜像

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
  --build-arg VERSION=1.0.1 \
  --build-arg BUILD_TIME="$BUILD_TIME" \
  -t ghcr.io/xnvf/marketplace:1.0.1 \
  -t ghcr.io/xnvf/marketplace:latest \
  --push .
docker buildx imagetools inspect ghcr.io/xnvf/marketplace:1.0.1
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `cd /root/marketplace` | 进入本地项目目录，Dockerfile 和源码都在这个目录下。 |
| `docker run --privileged --rm tonistiigi/binfmt --install amd64,arm64` | 安装跨架构构建支持。 |
| `docker buildx inspect ... || docker buildx create ...` | 如果 builder 不存在就创建，存在则跳过。 |
| `docker buildx use marketplace-multi` | 切换到多架构 builder。 |
| `BUILD_TIME=...` | 生成 UTC 构建时间，写入程序版本信息。 |
| `docker buildx build --platform linux/amd64,linux/arm64 ... --push .` | 同时构建 amd64 和 arm64 镜像，并直接上传到 GHCR。 |
| `-t ghcr.io/xnvf/marketplace:1.0.1` | 发布固定版本 tag，生产建议使用固定版本。 |
| `-t ghcr.io/xnvf/marketplace:latest` | 同步更新 latest tag，适合测试环境拉最新版本。 |
| `docker buildx imagetools inspect ...` | 检查远端镜像 manifest，确认包含 amd64 和 arm64。 |

## 6. 同步数据库镜像

数据库镜像不打进应用镜像，原因是 PostgreSQL 和 ClickHouse 需要独立数据卷、独立健康检查、独立升级和恢复策略。生产部署保持三容器隔离，但镜像都放在你的 GHCR 下。

只同步生产需要的两个架构：`linux/amd64` 和 `linux/arm64`。

```bash
docker buildx imagetools create \
  -t ghcr.io/xnvf/marketplace-postgres:16-alpine \
  public.ecr.aws/docker/library/postgres:16-alpine@sha256:79950da386bda7fcc9d57aa9aa9be6c6d7407596a9b8f68014b09a778a9ab316 \
  public.ecr.aws/docker/library/postgres:16-alpine@sha256:294516b12cfe0d9457858a3115e9aa70d19ea1cb6148d3ed5dd5914394deefa0

docker buildx imagetools create \
  -t ghcr.io/xnvf/marketplace-clickhouse:24-alpine \
  mirror.gcr.io/clickhouse/clickhouse-server:24-alpine@sha256:5b296e0ba1da74efea3143c773ddd60245f249fb7c72eb1d866c2d6ebc759fbe \
  mirror.gcr.io/clickhouse/clickhouse-server:24-alpine@sha256:3193c2102b1e85e909bcf292a668ec59323acda34a440f1ed203e714280456cd

docker buildx imagetools inspect ghcr.io/xnvf/marketplace-postgres:16-alpine
docker buildx imagetools inspect ghcr.io/xnvf/marketplace-clickhouse:24-alpine
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `docker buildx imagetools create -t ghcr.io/xnvf/marketplace-postgres:16-alpine ...` | 将 PostgreSQL 的 amd64/arm64 两个 manifest 同步到你的 GHCR。 |
| `docker buildx imagetools create -t ghcr.io/xnvf/marketplace-clickhouse:24-alpine ...` | 将 ClickHouse 的 amd64/arm64 两个 manifest 同步到你的 GHCR。 |
| `docker buildx imagetools inspect ...` | 验证远端镜像只包含 `linux/amd64` 和 `linux/arm64`。 |

## 7. 服务器拉取镜像

如果镜像是私有包，先登录 GHCR：

```bash
echo "xx" | docker login ghcr.io -u xnvf --password-stdin
```

拉取固定版本镜像：

```bash
docker pull ghcr.io/xnvf/marketplace:1.0.1
```

检查镜像架构和版本：

```bash
docker image inspect ghcr.io/xnvf/marketplace:1.0.1 --format '{{.RepoDigests}} {{.Architecture}} {{.Os}}'
docker run --rm ghcr.io/xnvf/marketplace:1.0.1 ./marketplace -version
```

## 8. 一键部署完整平台

完整平台包含 Marketplace、PostgreSQL、ClickHouse。PostgreSQL 和 ClickHouse 只在 Docker 内部网络通信，不对宿主机暴露端口；因此 compose 默认不需要你填写 Postgres/ClickHouse 密码。

部署文件已经统一放在项目的 `deploy/marketplace` 目录：

```text
deploy/marketplace/docker-compose.yml
deploy/marketplace/.env.example
deploy/marketplace/deploy.sh
deploy/marketplace/README.md
deploy/marketplace/RELEASE_AND_DEPLOY.md
```

另一台服务器只需要拉取仓库、修改 `.env`、执行脚本：

```bash
cd /opt
git clone https://github.com/xnvf/marketplace.git marketplace
cd /opt/marketplace/deploy/marketplace
cp .env.example .env
nano .env
GHCR_TOKEN="xx" ./deploy.sh
```

如果镜像是公开包，或者服务器已经登录过 GHCR，可以直接执行：

```bash
./deploy.sh
```

镜像内已经包含默认 `configs/marketplace.json`；运行期设置会写入数据库，并可在前端系统设置里维护。

编辑 `.env`：

```bash
nano /opt/marketplace/deploy/marketplace/.env
```

至少确认：

```bash
MARKETPLACE_IMAGE=ghcr.io/xnvf/marketplace:1.0.1
MARKETPLACE_POSTGRES_IMAGE=ghcr.io/xnvf/marketplace-postgres:16-alpine
MARKETPLACE_CLICKHOUSE_IMAGE=ghcr.io/xnvf/marketplace-clickhouse:24-alpine
MARKETPLACE_AUTH_PASSWORD=replace-with-long-random-admin-password
MARKETPLACE_PORT=28083
MARKETPLACE_RETENTION_DAYS=0
MARKETPLACE_DATA_DIR=/opt/marketplace-data
MARKETPLACE_DOCKER_LOG_MAX_SIZE=100m
MARKETPLACE_DOCKER_LOG_MAX_FILE=5
```

配置作用：

| 配置 | 作用 |
| --- | --- |
| `MARKETPLACE_IMAGE` | 应用镜像版本。生产建议固定版本号。 |
| `MARKETPLACE_POSTGRES_IMAGE` | PostgreSQL 镜像，默认从你的 GHCR 拉取。 |
| `MARKETPLACE_CLICKHOUSE_IMAGE` | ClickHouse 镜像，默认从你的 GHCR 拉取。 |
| `MARKETPLACE_AUTH_PASSWORD` | 管理员密码，必须换成强密码。 |
| `MARKETPLACE_PORT` | 对外 Web/API 端口。 |
| `MARKETPLACE_RETENTION_DAYS` | 运行指标保留天数，`0` 表示永久。该配置启动时生效，运行中可在前端系统设置里改。 |
| `MARKETPLACE_DATA_DIR` | 生产数据宿主机根目录。默认 `/opt/marketplace-data`，下面会自动创建 `postgres`、`clickhouse`、`downloads`。 |
| `MARKETPLACE_DOCKER_LOG_MAX_SIZE` | Docker 容器 stdout/stderr 单日志文件大小。 |
| `MARKETPLACE_DOCKER_LOG_MAX_FILE` | Docker 容器 stdout/stderr 日志文件保留数量。 |

`deploy.sh` 会执行下面这些动作：

| 步骤 | 作用 |
| --- | --- |
| 检查 Docker Compose | 确认服务器有 Docker 和 `docker compose` 插件。 |
| 创建 `.env` | 如果 `.env` 不存在，从 `.env.example` 复制并要求你先编辑。 |
| 校验 `.env` | 强制要求替换 `MARKETPLACE_AUTH_PASSWORD`，并确认镜像来自 `ghcr.io/xnvf`。 |
| 创建数据目录 | 自动创建 `MARKETPLACE_DATA_DIR/postgres`、`MARKETPLACE_DATA_DIR/clickhouse`、`MARKETPLACE_DATA_DIR/downloads`。 |
| 检测旧数据卷 | 如果发现旧 Docker named volume 且新数据目录未初始化，会中止并提示先迁移。 |
| 登录 GHCR | 如果提供 `GHCR_TOKEN`，脚本会执行 `docker login ghcr.io -u xnvf --password-stdin`。 |
| 渲染配置 | 执行 `docker compose --env-file .env config`，提前发现 compose 配置错误。 |
| 拉取镜像 | 执行 `docker compose pull`，拉取应用、PostgreSQL、ClickHouse 镜像。 |
| 启动平台 | 执行 `docker compose up -d`，后台启动完整平台。 |
| 健康检查 | 轮询 `/api/health`，确认服务可访问。 |

脚本等价的手工命令是：

```bash
docker compose --env-file .env -f docker-compose.yml pull
docker compose --env-file .env -f docker-compose.yml up -d
docker compose --env-file .env -f docker-compose.yml ps
```

启动后访问：

```text
http://服务器IP:28083
```

确认数据目录：

```bash
grep '^MARKETPLACE_DATA_DIR=' .env
ls -ld /opt/marketplace-data/postgres /opt/marketplace-data/clickhouse /opt/marketplace-data/downloads
```

## 9. 单容器运行命令

单容器运行需要你已有外部 PostgreSQL 和 ClickHouse。适合数据库已经独立部署的生产环境。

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
  -e MARKETPLACE_POSTGRES_DSN='host=postgres-host port=5432 user=marketplace dbname=marketplace sslmode=disable' \
  -e MARKETPLACE_CLICKHOUSE_URL='http://clickhouse-host:8123' \
  -e MARKETPLACE_CLICKHOUSE_DB=marketplace \
  -e MARKETPLACE_CLICKHOUSE_USER=default \
  -e MARKETPLACE_RETENTION_DAYS=0 \
  ghcr.io/xnvf/marketplace:1.0.1
```

外部数据库如果启用了密码，就在对应 DSN 或 ClickHouse 环境变量里补上密码；compose 内部部署不需要。

验证运行：

```bash
docker ps --filter name=marketplace-app
docker logs --tail=100 marketplace-app
curl -fsS http://127.0.0.1:28083/api/health
```

## 10. 后续升级镜像

本地发布新版本，例如 `1.0.2`：

```bash
cd /root/marketplace
echo "xx" | docker login ghcr.io -u xnvf --password-stdin
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
docker buildx build \
  --builder marketplace-multi \
  --platform linux/amd64,linux/arm64 \
  --build-arg VERSION=1.0.2 \
  --build-arg BUILD_TIME="$BUILD_TIME" \
  -t ghcr.io/xnvf/marketplace:1.0.2 \
  -t ghcr.io/xnvf/marketplace:latest \
  --push .
```

服务器升级：

```bash
cd /opt/marketplace/deploy/marketplace
nano .env
./deploy.sh
```

升级时把 `.env` 里的 `MARKETPLACE_IMAGE` 改为新版本 tag。PostgreSQL 和 ClickHouse 数据在 `MARKETPLACE_DATA_DIR` 中，正常 `./deploy.sh` 升级不会删除数据。

不要执行：

```bash
docker compose --env-file .env down -v
```

当前部署使用宿主机 bind mount，`down -v` 不会删除 `MARKETPLACE_DATA_DIR` 里的目录，但生产升级仍然不要使用它。真正危险的是删除或覆盖 `MARKETPLACE_DATA_DIR` 指向的目录。
