# Marketplace

独立 AI API 转发网关与模型市场平台。该项目已经从 cqyd 主控项目中拆出，可独立构建、运行和部署。

## 本地构建

```bash
go test ./cmd/marketplace ./internal/...
go build -buildvcs=false -o dist/marketplace ./cmd/marketplace
```

## 启动依赖

```bash
cp deploy/marketplace/.env.example deploy/marketplace/.env
docker compose --env-file deploy/marketplace/.env -f deploy/marketplace/docker-compose.yml up -d
```

## 启动服务

```bash
set -a
while IFS= read -r line; do
  [[ -z "$line" || "$line" == \#* || "$line" != *=* ]] && continue
  export "${line%%=*}=${line#*=}"
done < deploy/marketplace/.env
set +a
go run -buildvcs=false ./cmd/marketplace
```

默认访问地址：`http://127.0.0.1:28083/marketplace/`。

## 与 cqyd 集成

Marketplace 保留 `/api/integrations/cqyd/*` 集成接口，用于接收 cqyd 运行成功服务发布为市场模型。cqyd 只是一个外部供应商/渠道，不再是本项目的运行依赖。
