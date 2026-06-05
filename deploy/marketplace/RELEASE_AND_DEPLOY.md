# Marketplace 多架构镜像发布与部署流程

本文档用于把 Marketplace 项目上传到 GitHub 仓库、把多架构镜像上传到 GHCR，并在另一台服务器从仓库拉取后启动完整平台。

示例固定使用：

- GitHub 用户名：`xnvf`
- 代码仓库：`https://github.com/xnvf/marketplace.git`
- 镜像仓库：`ghcr.io/xnvf/marketplace`
- GitHub Token 占位：`xx`
- 部署目录：`deploy/marketplace`

> 不要把真实 token 写入文档、脚本或 git remote。下面所有 `xx` 都是占位符。

## 1. 本地上传代码到 GitHub 仓库

在本地项目根目录执行：

```bash
cd /root/marketplace
git status --short
git branch --show-current
git remote add origin https://github.com/xnvf/marketplace.git
git push -u origin master
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `cd /root/marketplace` | 进入本地 Marketplace 项目根目录。 |
| `git status --short` | 检查是否还有未提交改动。发布前建议保持输出为空。 |
| `git branch --show-current` | 确认当前分支名。当前项目使用 `master`。 |
| `git remote add origin https://github.com/xnvf/marketplace.git` | 给本地仓库绑定 GitHub 远程仓库地址。只需要执行一次。 |
| `git push -u origin master` | 把本地 `master` 分支推送到 GitHub，并设置默认上游分支。 |

如果 `origin` 已存在，改用：

```bash
cd /root/marketplace
git remote set-url origin https://github.com/xnvf/marketplace.git
git push -u origin master
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `git remote set-url origin ...` | 修改已有 `origin` 地址，避免重复添加 remote 报错。 |
| `git push -u origin master` | 推送代码并绑定默认上游分支。 |

如果 GitHub 仓库是私有仓库，推送时用户名填 `xnvf`，密码填 GitHub Token，也就是这里的 `xx`。

如果需要非交互推送私有仓库，可以临时使用：

```bash
cd /root/marketplace
GITHUB_TOKEN="xx"
git push "https://xnvf:${GITHUB_TOKEN}@github.com/xnvf/marketplace.git" master
unset GITHUB_TOKEN
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `GITHUB_TOKEN="xx"` | 临时设置 GitHub Token。实际使用时把 `xx` 换成真实 token。 |
| `git push "https://xnvf:${GITHUB_TOKEN}@github.com/xnvf/marketplace.git" master` | 使用 token 把当前 `master` 分支推送到 GitHub 私有仓库。 |
| `unset GITHUB_TOKEN` | 清理当前 shell 里的 token 变量。 |

## 2. 本地登录 GHCR 镜像仓库

在本地构建机执行：

```bash
echo "xx" | docker login ghcr.io -u xnvf --password-stdin
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `echo "xx"` | 把 GitHub Token 作为标准输入传给 Docker。实际使用时把 `xx` 换成真实 token。 |
| `docker login ghcr.io -u xnvf --password-stdin` | 登录 GitHub Container Registry，后续才能 push/pull 私有镜像。 |

Token 至少需要：

- 上传镜像：`write:packages`
- 拉取私有镜像：`read:packages`
- 私有代码仓库：`repo`

## 3. 本地构建并上传多架构镜像

在本地项目根目录执行：

```bash
cd /root/marketplace
docker run --privileged --rm tonistiigi/binfmt --install amd64,arm64
docker buildx inspect marketplace-multi >/dev/null 2>&1 || docker buildx create --name marketplace-multi --driver docker-container
docker buildx use marketplace-multi
docker buildx inspect --bootstrap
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
| `cd /root/marketplace` | 进入项目根目录，确保 Dockerfile、源码、前端静态文件都在构建上下文内。 |
| `docker run --privileged --rm tonistiigi/binfmt --install amd64,arm64` | 安装跨架构构建所需的 QEMU/binfmt 支持。宿主机只要支持其中一个架构，另一个架构可通过模拟构建。 |
| `docker buildx inspect marketplace-multi ... || docker buildx create ...` | 如果专用 builder 不存在就创建，存在则跳过，保证命令可重复执行。 |
| `docker buildx use marketplace-multi` | 切换到 Marketplace 专用 builder。 |
| `docker buildx inspect --bootstrap` | 启动并检查 builder，确认 BuildKit 可用。 |
| `BUILD_TIME=...` | 生成 UTC 构建时间，写入二进制版本信息。 |
| `docker buildx build --platform linux/amd64,linux/arm64 ... --push .` | 同时构建 amd64 和 arm64 镜像，并推送为同一个多架构镜像 tag。 |
| `-t ghcr.io/xnvf/marketplace:1.0.0` | 发布固定版本 tag，生产部署建议使用这个。 |
| `-t ghcr.io/xnvf/marketplace:latest` | 同步更新 latest tag，方便测试环境拉最新版本。 |
| `docker buildx imagetools inspect ...` | 查看远端镜像 manifest，确认包含 `linux/amd64` 和 `linux/arm64`。 |

验证输出里应该能看到：

```text
Platform:    linux/amd64
Platform:    linux/arm64
```

## 4. 新服务器从 GitHub 拉取项目

在新服务器执行：

```bash
cd /opt
git clone https://github.com/xnvf/marketplace.git marketplace
cd /opt/marketplace
git checkout master
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `cd /opt` | 进入服务器上统一存放服务代码的目录。也可以换成 `/srv` 或其他运维约定目录。 |
| `git clone https://github.com/xnvf/marketplace.git marketplace` | 从 GitHub 拉取 Marketplace 项目代码到 `/opt/marketplace`。 |
| `cd /opt/marketplace` | 进入新拉取的项目根目录。 |
| `git checkout master` | 切换到发布分支。当前项目使用 `master`。 |

如果代码仓库是私有仓库，可以临时使用：

```bash
cd /opt
GITHUB_TOKEN="xx"
git clone "https://xnvf:${GITHUB_TOKEN}@github.com/xnvf/marketplace.git" marketplace
unset GITHUB_TOKEN
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `GITHUB_TOKEN="xx"` | 临时设置 GitHub Token。实际使用时把 `xx` 换成真实 token。 |
| `git clone "https://xnvf:${GITHUB_TOKEN}@github.com/xnvf/marketplace.git" marketplace` | 用 token 拉取私有仓库代码。 |
| `unset GITHUB_TOKEN` | 清理当前 shell 里的 token 变量，减少泄露面。 |

## 5. 新服务器启动完整平台

完整平台依赖 Marketplace 应用、PostgreSQL、ClickHouse，推荐使用本目录的 Docker Compose。

部署目录：

```bash
/opt/marketplace/deploy/marketplace
```

执行命令：

```bash
cd /opt/marketplace/deploy/marketplace
cp .env.example .env
nano .env
echo "xx" | docker login ghcr.io -u xnvf --password-stdin
docker compose --env-file .env pull
docker compose --env-file .env up -d
docker compose --env-file .env ps
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `cd /opt/marketplace/deploy/marketplace` | 进入部署目录。这里包含 `docker-compose.yml` 和 `.env.example`。 |
| `cp .env.example .env` | 生成本机运行配置文件。`.env` 不应该提交到 Git。 |
| `nano .env` | 修改管理员密码、PostgreSQL 密码、ClickHouse 密码、端口、日志上限、保留天数等配置。 |
| `echo "xx" \| docker login ghcr.io -u xnvf --password-stdin` | 登录 GHCR。如果镜像包是私有的，需要登录后才能拉取。实际使用时把 `xx` 换成真实 token。 |
| `docker compose --env-file .env pull` | 按 `.env` 里的 `MARKETPLACE_IMAGE` 拉取镜像，并拉取 Postgres/ClickHouse 镜像。 |
| `docker compose --env-file .env up -d` | 后台启动完整平台。 |
| `docker compose --env-file .env ps` | 查看容器运行状态和健康检查状态。 |

`.env` 里最少要确认这些配置：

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

配置作用：

| 配置 | 作用 |
| --- | --- |
| `MARKETPLACE_IMAGE` | 指定应用镜像版本。生产建议固定版本号，不建议长期使用 `latest`。 |
| `MARKETPLACE_AUTH_PASSWORD` | 管理员登录密码。必须换成强密码。 |
| `MARKETPLACE_PG_PASSWORD` | PostgreSQL 密码。 |
| `MARKETPLACE_CH_PASSWORD` | ClickHouse 密码。 |
| `MARKETPLACE_PORT` | 对外暴露的 Web/API 端口。默认 `28083`。 |
| `MARKETPLACE_RETENTION_DAYS` | 应用指标保留天数。默认 `30`。 |
| `MARKETPLACE_DOCKER_LOG_MAX_SIZE` | 单个 Docker json 日志文件最大大小。 |
| `MARKETPLACE_DOCKER_LOG_MAX_FILE` | 每个容器最多保留几个 Docker json 日志文件。 |

启动后访问：

```text
http://服务器IP:28083
```

## 6. 新服务器验证运行状态

执行：

```bash
cd /opt/marketplace/deploy/marketplace
docker compose --env-file .env ps
docker compose --env-file .env logs --tail=100 marketplace
curl -fsS http://127.0.0.1:28083/api/health
docker image inspect ghcr.io/xnvf/marketplace:1.0.0 --format '{{.RepoDigests}} {{.Architecture}} {{.Os}}'
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `docker compose --env-file .env ps` | 查看应用、Postgres、ClickHouse 是否为 running/healthy。 |
| `docker compose --env-file .env logs --tail=100 marketplace` | 查看应用最近 100 行日志。 |
| `curl -fsS http://127.0.0.1:28083/api/health` | 从服务器本机检查应用健康接口。 |
| `docker image inspect ...` | 查看本机实际拉取的镜像架构。多架构镜像会自动选择当前服务器架构。 |

## 7. 后续升级流程

本地发布新版本，例如 `1.0.1`：

```bash
cd /root/marketplace
git status --short
git add .
git commit -m "release: marketplace v1.0.1"
git push origin master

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

新服务器升级：

```bash
cd /opt/marketplace
git pull
cd /opt/marketplace/deploy/marketplace
nano .env
docker compose --env-file .env pull
docker compose --env-file .env up -d
docker compose --env-file .env ps
```

升级时在 `.env` 中把：

```bash
MARKETPLACE_IMAGE=ghcr.io/xnvf/marketplace:1.0.0
```

改为：

```bash
MARKETPLACE_IMAGE=ghcr.io/xnvf/marketplace:1.0.1
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `git pull` | 拉取最新部署文件、配置模板和代码。 |
| `nano .env` | 修改 `MARKETPLACE_IMAGE` 到新版本 tag。 |
| `docker compose --env-file .env pull` | 拉取新版本镜像。 |
| `docker compose --env-file .env up -d` | 滚动重建应用容器。Postgres/ClickHouse 数据保留在 Docker volume 中。 |
| `docker compose --env-file .env ps` | 确认升级后容器状态。 |

## 8. 常用维护命令

```bash
cd /opt/marketplace/deploy/marketplace
docker compose --env-file .env logs -f marketplace
docker compose --env-file .env restart marketplace
docker compose --env-file .env stop
docker compose --env-file .env up -d
docker compose --env-file .env down
docker volume ls | grep marketplace
```

命令作用：

| 命令 | 作用 |
| --- | --- |
| `docker compose --env-file .env logs -f marketplace` | 实时查看应用日志。 |
| `docker compose --env-file .env restart marketplace` | 只重启应用容器，不重启数据库。 |
| `docker compose --env-file .env stop` | 停止所有容器，但保留容器和数据卷。 |
| `docker compose --env-file .env up -d` | 重新后台启动服务。 |
| `docker compose --env-file .env down` | 删除容器和网络，但默认不删除数据卷。 |
| `docker volume ls \| grep marketplace` | 查看 Marketplace 相关 Docker volume。 |

不要随便执行：

```bash
docker compose --env-file .env down -v
```

这个命令会删除 Postgres 和 ClickHouse 数据卷，等同于清空生产数据。
