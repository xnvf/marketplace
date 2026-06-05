# Marketplace 一键部署包

这个目录就是服务器部署所需的最小文件集合：

```text
deploy/marketplace/docker-compose.yml
deploy/marketplace/.env.example
deploy/marketplace/deploy.sh
deploy/marketplace/RELEASE_AND_DEPLOY.md
```

完整平台包含 Marketplace、PostgreSQL、ClickHouse。数据库只在 Docker 内部网络通信，不暴露到宿主机。

## 新服务器部署

```bash
cd /opt
git clone https://github.com/xnvf/marketplace.git marketplace
cd /opt/marketplace/deploy/marketplace
cp .env.example .env
nano .env
GHCR_TOKEN="xx" ./deploy.sh
```

如果 GHCR 镜像是公开包，或者服务器已经登录过 GHCR，可以省略 `GHCR_TOKEN`：

```bash
./deploy.sh
```

`.env` 至少要修改：

```bash
MARKETPLACE_AUTH_PASSWORD=replace-with-long-random-admin-password
```

把它改成真实强密码。常用可选项：

```bash
MARKETPLACE_PORT=28083
MARKETPLACE_DOCKER_LOG_MAX_SIZE=100m
MARKETPLACE_DOCKER_LOG_MAX_FILE=5
MARKETPLACE_RETENTION_DAYS=0
```

启动后访问：

```text
http://服务器IP:28083
```

## 升级

修改 `.env` 里的应用镜像版本，例如：

```bash
MARKETPLACE_IMAGE=ghcr.io/xnvf/marketplace:1.0.2
```

然后执行：

```bash
./deploy.sh
```

脚本会重新拉取镜像并执行 `docker compose up -d`，不会删除 PostgreSQL/ClickHouse 数据卷。

不要执行：

```bash
docker compose --env-file .env down -v
```

这个命令会删除数据库数据卷。
