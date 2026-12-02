# Docker 部署指南

> ⚠️ **重要警告 - 请先阅读** ⚠️
>
> **开发者完全不推荐使用 Docker 部署 Twilight。**
>
> - 本 Docker 部署方案由 LLM (AI) 自动生成，**未经任何实际测试**。
> - 可能存在配置错误、安全漏洞、数据丢失风险或生产事故。
> - 开发者团队不使用也不维护 Docker 部署方式，优先方案始终是 Linux + systemd 原生部署。
> - 如执意使用：请自行完成完整的部署测试，确认功能正常、数据安全后再投入生产。
> - 数据备份务必在启用前完成，任何因 Docker 部署导致的数据丢失、服务中断开发者概不负责。
>
> **推荐部署方式**: 参见 [开发指南](development.md) 中的 Linux + systemd 部署说明。

Twilight 提供基于 Docker Compose 的部署编排，支持 PostgreSQL + Redis + Go 后端 + Next.js 前端；同时提供本地 `Dockerfile` 构建与 GitHub Actions（GHCR）在线编译两种方式。

## 目录

- [前置要求](#前置要求)
- [快速开始](#快速开始)
  - [方式 A：使用 GitHub 在线编译的 GHCR 镜像](#方式-a使用-github-在线编译的-ghcr-镜像)
  - [方式 B：使用 Dockerfile 本地构建打包](#方式-b使用-dockerfile-本地构建打包)
- [架构说明](#架构说明)
- [服务详解](#服务详解)
- [配置管理](#配置管理)
- [数据持久化](#数据持久化)
- [反向代理 (Nginx/Caddy)](#反向代理-nginxcaddy)
- [升级与维护](#升级与维护)
- [故障排查](#故障排查)
- [多进程模式 (PostgreSQL only)](#多进程模式-postgresql-only)
- [生产环境检查清单](#生产环境检查清单)

## 前置要求

| 依赖 | 最低版本 | 说明 |
|------|---------|------|
| Docker | 24.0+ | 包含 BuildKit (默认启用) |
| Docker Compose | v2.20+ | `docker compose` (非独立 `docker-compose`) |
| 磁盘空间 | ~2 GB | 镜像 + 数据库 + 上传 |

## 快速开始

### 1. 克隆项目

```bash
git clone https://github.com/KikoEvans/Twilight.git
cd Twilight
```

### 2. 准备宿主机数据目录与最小配置（可选）

Docker 版采用精简的 [deploy/docker/config.docker.toml](../../deploy/docker/config.docker.toml) 作为最小启动模板：只保留 PostgreSQL/Redis 连接与基础 API 配置，**无需预先填写 Emby、Telegram 或邮件配置**。

默认映射 `./data:/app/data`：首次启动若 `./data/config.toml` 不存在，容器入口脚本会自动从最小模板初始化 `./data/config.toml`；后续在 WebUI 初始化向导（`/setup`）或后台配置页面保存的所有修改与自动备份都会直接写入宿主机 `./data/`。

如需提前自定义配置，可手动复制：

```bash
mkdir -p data
cp deploy/docker/config.docker.toml data/config.toml
```

### 3. 设置环境变量

创建 `.env` 文件在项目根目录，设置数据库密码与密钥：

```bash
cp deploy/docker/.env.example .env
vim .env
```

`.env` 至少应修改 `POSTGRES_PASSWORD` 和 `BOT_INTERNAL_SECRET`。示例文件只使用占位符，不包含真实密钥。`POSTGRES_PASSWORD` 没有默认值，未设置时 `docker compose` 会直接报错退出。

### 4. 启动服务

#### 方式 A：使用 GitHub 在线编译的 GHCR 镜像

上游默认未发布现成 Docker 镜像，但仓库内已配置 `.github/workflows/docker.yml`。推送代码到 `main` 分支、发布 `v*` 标签或在 GitHub Actions 页面手动运行 `Docker` workflow 后，会自动在线构建 `linux/amd64`、`linux/arm64` 多架构镜像并推送至 GitHub Container Registry（GHCR）：

- `ghcr.io/<owner>/twilight-backend:latest`（本仓库为 `ghcr.io/kikoevans/twilight-backend:latest`）
- `ghcr.io/<owner>/twilight-webui:latest`（本仓库为 `ghcr.io/kikoevans/twilight-webui:latest`）

> **注意**：首次推送后，若 GitHub Packages 为私有包，需在对应 Package 的 `Package settings` 中将可见性设为 `Public`，或先在服务器上执行 `docker login ghcr.io`。如用于其他 fork，可在 `.env` 中设置 `GHCR_OWNER=你的GitHub用户名（全小写）`。

```bash
# 拉取在线编译好的镜像并启动
docker compose -f docker-compose.ghcr.yml pull
docker compose -f docker-compose.ghcr.yml up -d
```

#### 方式 B：使用 Dockerfile 本地构建打包

```bash
# 构建镜像并启动
docker compose up -d --build

# 生产环境建议叠加资源限制与多进程配置注释说明
docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d --build

# 如需单独构建后端或前端镜像
docker build -t twilight-backend:latest .
docker build -t twilight-webui:latest -f webui/Dockerfile webui/

# 查看日志
docker compose logs -f

# 查看运行状态
docker compose ps
```

> **提示**：首次启动后所有配置都可在 WebUI 初始化向导（`/setup`）及管理员后台完善，并持久化在宿主机 `./data/config.toml`。如果仅在内网通过纯 HTTP（如 `http://192.168.1.10:3000`）访问，请将 `./data/config.toml` 中的 `session_cookie_secure` 改为 `false`（走 HTTPS 反向代理时再改回 `true`）。

### 5. 初次访问

- **前端界面**: http://localhost:3000
- **后端 API**: 默认不暴露到宿主机；容器内健康检查使用 `GET /api/v1/system/health`
- **首次初始化**: 最小配置默认开启 `setup_mode = true`，首次访问前端会进入一次性初始化向导（可在此创建管理员账号，并按需跳过或填写 Emby），完成后会自动写入 `./data/config.toml` 并关闭向导；若已在 `.env` 中配置 `ADMIN_USERNAMES`，则需**第一个**注册该用户名来成为管理员。

## 架构说明

```
┌─────────────────────────────────────────────────────┐
│                    反向代理 (Nginx/Caddy)             │
│              :443 HTTPS → 内部路由                    │
├──────────────┬──────────────────┬───────────────────┤
│              │                  │                    │
│  twilight-webui   twilight-backend   postgres:5432  │
│  (Next.js :3000)  (Go API :5000)   redis:6379       │
│              │                  │                    │
│              └──────┬───────────┘                    │
│                     │                                │
│          twilight-net (bridge)                       │
└─────────────────────┴────────────────────────────────┘
```

**网络**: 所有服务通过 `twilight-net` 桥接网络通信，服务名即为 hostname。

**进程模式**: 默认使用 `all` 模式——Go 后端在一个进程中运行 API + 调度器 + Bot。这是 Docker 推荐的部署方式。

## 服务详解

### PostgreSQL (`postgres`)

- 镜像: `postgres:17-alpine`
- 存储所有状态数据（主状态单行 JSONB + audit logs + sessions + runtime logs + playback records）
- 数据库和表由 Go 后端首次启动时自动创建
- 数据卷: `twilight-postgres-data`

### Redis (`redis`)

- 镜像: `redis:7-alpine`
- 用于跨进程 session 共享和限流计数器
- 默认 maxmemory 128MB，LRU 淘汰策略
- 数据卷: `twilight-redis-data`

### Go 后端 (`twilight`)

- 运行模式: `all`（API + 调度器 + Bot 合一）
- 端口: `5000` (内部)
- 健康检查: `GET /api/v1/system/health`
- 数据目录映射: `./data:/app/data`（内部包含 `config.toml`、`uploads/` 与 `db/backups/`）
- 容器入口自动在需要时从最小模板生成 `/app/data/config.toml`，并修正权限后通过 `gosu` 降权到非 root 用户 `twilight`（UID 1001）运行，同时启用 `no-new-privileges`
- Docker 日志默认按 `10m * 3` 轮转，避免宿主机日志无限增长

### Next.js 前端 (`webui`)

- 构建: `webui/Dockerfile`，Next.js `output: "standalone"`，运行 `node server.js`（镜像内固定 `HOSTNAME=0.0.0.0`）
- 端口: 容器内 `3000`
- 浏览器直连 Go API 的客户端应用：会话走 HttpOnly Cookie，浏览器不持有后端凭据
- `NEXT_PUBLIC_API_URL` 与 `BACKEND_URL` 都会在 **Next.js 构建期**写入产物（`rewrites()` 在 `next build` 时固化）；`webui/Dockerfile` 默认把 `BACKEND_URL` 设为 `http://twilight:5000`，以适配同源 Compose 网络。如需修改，请在本地重新 `docker compose build webui` 或改由前置 Nginx/Caddy 直接分流 `/api/`。

## 配置管理

### 配置层级（由低到高优先级）

1. `config.toml` 文件（挂载到容器）
2. `config.local.toml` 文件（私密覆写，可选）
3. `TWILIGHT_*` 环境变量（最高优先级）

### Docker 特定配置

| 配置项 | Docker 值 | 说明 |
|--------|----------|------|
| `Database.driver` | `postgres` | Docker 必须用 PostgreSQL |
| `Database.postgres_host` | `postgres` | 服务名即 hostname |
| `Redis.redis_url` | `redis://redis:6379/0` | 服务名即 hostname |
| `API.host` | `0.0.0.0` | 监听所有接口 |
| `SystemUpdate.auto_update_enabled` | `false` | Docker 通过镜像更新 |

### 宿主机目录与后台配置管理

Compose 默认将宿主机 `./data` 目录整体映射到容器 `/app/data`：
- `./data/config.toml`：配置文件，WebUI 后台修改并保存时使用原子替换写回宿主机，不会遇到单文件挂载的 `EBUSY` 错误。
- `./data/uploads`：用户上传的头像、背景与工单附件。
- `./data/db/backups`：数据库备份以及 `db/backups/config` 下的历史配置自动备份。

如需备份业务配置与文件，直接备份宿主机 `./data` 目录即可（PostgreSQL 数据另外参见下方数据库备份说明）。

### 环境变量参考

支持所有 `TWILIGHT_*` 环境变量。常用:

| 环境变量 | 示例值 | 说明 |
|---------|--------|------|
| `TWILIGHT_GLOBAL_SERVER_NAME` | 暮光 | 站点名称 |
| `TWILIGHT_ADMIN_USERNAMES` | admin,root | 管理员用户名 (逗号分隔) |
| `TWILIGHT_EMBY_TOKEN` | abc123... | Emby API Token |
| `TWILIGHT_TELEGRAM_BOT_TOKEN` | 123:abc | Telegram Bot Token |
| `TWILIGHT_SMTP_HOST` | smtp.gmail.com | SMTP 服务器 |
| `TWILIGHT_RATE_LIMIT_ENABLED` | true | 限流开关 |

完整列表见 [Go 后端架构与配置](../reference/backend.md)。

## 数据持久化

### Docker 命名卷与宿主机映射

| 存储位置 | 挂载点 | 内容 |
|---------|--------|------|
| `twilight-postgres-data`（命名卷） | `/var/lib/postgresql/data` | PostgreSQL 数据 |
| `twilight-redis-data`（命名卷） | `/data` | Redis AOF 持久化 |
| `./data`（宿主机目录） | `/app/data` | `config.toml`、`uploads/` 与 `db/backups/` |

### 备份策略

```bash
# 确认后端运行正常
docker compose exec twilight twilight version

# PostgreSQL 逻辑备份
docker compose exec postgres pg_dump -U twilight twilight > backup_$(date +%Y%m%d).sql

# 宿主机应用数据（配置、备份与上传）打包备份
tar -czf twilight_data_$(date +%Y%m%d).tar.gz data/

# 恢复
docker compose exec -T postgres psql -U twilight twilight < backup_20260101.sql
```

Twilight 后台管理页面也提供可视化备份/恢复功能（路径: 系统配置 → 数据库 → 备份）。

## 反向代理 (Nginx/Caddy)

生产环境必须在前端部署反向代理来:
- 终止 HTTPS (TLS)
- 添加安全头
- 限流和访问控制
- 统一入口（前后端同域）

### Nginx 配置示例

参考 `deploy/nginx-twilight.conf`。关键配置:

```nginx
# 后端 API 反代
location /api/ {
    proxy_pass http://127.0.0.1:5000;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}

# 前端
location / {
    proxy_pass http://127.0.0.1:3000;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

Nginx 也配置了限流 zone，参考 `deploy/nginx-rate-limit.conf`。

### 前端配置

```env
HOSTNAME=0.0.0.0
PORT=3000
NEXT_PUBLIC_API_URL=
```

`NEXT_PUBLIC_API_URL` 留空表示浏览器向同源 `/api/*` 发请求，由 Next.js rewrite 代理到 `BACKEND_URL`（本 compose 里是 `http://twilight:5000`）。这种同域形态不需要为前端配置浏览器直连 API 的 `cors_origins`。若改成子域分离部署（前端与 API 不同域名），必须在**构建期**设置 `NEXT_PUBLIC_API_URL` 为后端 Origin，并在后端 `cors_origins` 里列入前端 Origin。

## 升级与维护

### 更新镜像

```bash
# 若使用 GHCR 在线编译镜像：
docker compose -f docker-compose.ghcr.yml pull
docker compose -f docker-compose.ghcr.yml up -d

# 若使用本地构建：
git pull
docker compose up -d --build

# 或仅重建特定服务
docker compose up -d --build twilight webui
```

### 日常维护

```bash
# 查看日志
docker compose logs -f --tail=100 twilight

# 重启服务
docker compose restart twilight

# 进入容器调试
docker compose exec twilight sh

# 清理旧镜像
docker image prune -a
```

### 健康检查

所有服务都配置了 Docker healthcheck：

```bash
# 检查服务健康状态
docker compose ps

# 手动检查后端（从容器网络内）
docker compose exec twilight curl -fsS http://127.0.0.1:5000/api/v1/system/health

# 预期响应为 API liveness；数据库和 Emby 健康检查仍使用独立接口。
```

Compose 已为所有服务配置 `init: true`、`stop_grace_period: 30s`、`no-new-privileges` 和 Docker JSON 日志轮转。生产覆写文件 `docker-compose.prod.yml` 额外设置了各服务的 CPU/内存上限及多进程拆分模板（因 Go 后端启动配置锁需在 `/app` 目录创建 `config.toml.write.lock`，未对后端容器开启根文件系统只读）。

## 故障排查

### 后端无法连接 PostgreSQL

```bash
# 检查 PostgreSQL 日志
docker compose logs postgres

# 确保 postgres 服务健康
docker compose ps postgres

# 测试连接
docker compose exec postgres pg_isready -U twilight
```

### 前端无法连接后端

```bash
# 检查构建进 Next.js rewrite 清单的实际 BACKEND_URL 上游（BACKEND_URL 在构建期固化）
docker compose exec webui node -e "const m=require('./.next/routes-manifest.json'); console.log(m.rewrites)"

# 从前端容器测试后端可达性
docker compose exec webui node -e "fetch('http://twilight:5000/api/v1/system/health').then(async r => console.log(r.status, await r.text()))"
```

### 容器不断重启

```bash
# 查看详细日志
docker compose logs twilight --tail=100

# 常见原因:
#  - config.toml 不存在或格式错误
#  - PostgreSQL 连接失败
#  - 端口冲突
```

### 重置数据库

```bash
# 停止所有服务
docker compose down

# 删除数据卷（警告：会清除所有数据！）
docker volume rm twilight-postgres-data twilight-redis-data

# 重新启动
docker compose up -d
```

## 多进程模式 (PostgreSQL only)

默认 `all` 模式适合大多数部署。如需将 API / 调度器 / Bot 拆分为独立容器（适合大规模或需要独立扩缩容场景），使用命令覆写:

```bash
# 方式一：启动多个 twilight 容器
docker compose up -d twilight  # 默认 API
docker compose run -d --name twilight-scheduler \
  twilight scheduler --config config.toml
docker compose run -d --name twilight-bot \
  twilight bot --config config.toml

# 方式二：使用生产覆写文件
# 编辑 docker-compose.prod.yml，取消 scheduler/bot 的注释
docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d
```

> **注意**: 拆分模式要求 `Database.driver = "postgres"`，因为多进程需要共享数据库。

## 生产环境检查清单

部署到生产环境前，确认以下项目:

- [ ] `config.toml` 中 `Database.driver` 设为 `postgres`
- [ ] PostgreSQL 密码已从默认值更改
- [ ] `bot_internal_secret` 已生成高熵随机字符串
- [ ] `session_cookie_secure` 设为 `true`（HTTPS 部署）
- [ ] `cors_origins` 策略符合部署预期：留空/`*` 为兼容模式，限制模式填写明确 HTTPS 域名
- [ ] `trusted_proxy_cidrs` 已配置可信反代 CIDR
- [ ] `SystemUpdate.auto_update_enabled` 设为 `false`（Docker 不需要）
- [ ] 反向代理已配置 HTTPS 和 HSTS
- [ ] 数据库备份已配置（pg_dump cron 或内置备份）
- [ ] 文件卷 (`uploads`, `backups`) 已规划备份
- [ ] 日志已接入外部收集系统（可选）
