<div align="center">

![Twilight Logo](Twilight%20Logo.png)

# Twilight 暮光

**Emby / Jellyfin 用户与服务管理面板**

[快速开始](#快速开始) · [Docker 部署](#docker-部署) · [功能](#主要功能) · [文档](docs/README.md) · [问题反馈](https://github.com/KikoEvans/Twilight/issues)

</div>

Twilight 提供用户与账号管理、注册码、工单、求片、Telegram Bot 和系统运维功能。项目由 Go API 与 Next.js WebUI 组成，业务状态存储在 PostgreSQL。

## 主要功能

- 用户注册、账号状态、Emby/Jellyfin 绑定与线路管理
- 注册码、续期、签到积分和邮箱验证
- Telegram 绑定、登录、通知与管理员工具
- 工单、公告、媒体搜索与求片
- 设备/IP 审查、操作审计、运行日志、定时任务及数据库备份迁移

## 快速开始

生产部署推荐 Linux + systemd。完整步骤、配置与反向代理说明见[安装部署指南](docs/guides/install.md)。

```bash
git clone https://github.com/KikoEvans/Twilight.git
cd Twilight
cp config.production.toml config.toml
# 编辑 config.toml：设置 PostgreSQL、管理员和所需的集成密钥
go build -o bin/twilight ./cmd/twilight
sudo bash deploy/setup-systemd.sh --no-build
```

首次启动前需准备 PostgreSQL，并通过 `Admin.uids` / `Admin.usernames` 指定管理员，或按安装指南启用一次性初始化向导。

## Docker 部署

> ⚠️ **注意**：生产环境官方优先推荐上方的 **Linux + systemd** 原生部署；以下 Docker 方案由社区/AI 整理维护，使用前请先自行测试并做好数据备份。

项目包含后端 [Dockerfile](Dockerfile)、前端 [webui/Dockerfile](webui/Dockerfile)、[docker-compose.yml](docker-compose.yml)（本地构建）与 [docker-compose.ghcr.yml](docker-compose.ghcr.yml)（拉取 GitHub 在线编译镜像）。详细配置、反向代理与排障请见 [Docker 部署指南](docs/guides/docker.md)。

### 方式一：使用 GitHub 在线编译的 GHCR 镜像

上游默认未提供预编译 Docker 镜像，但本仓库已配置 [GitHub Actions 工作流](.github/workflows/docker.yml)。将代码推送到 GitHub `main` 分支、打 `v*` 标签或手动触发 `Docker` workflow 后，会自动在线构建 `linux/amd64` 与 `linux/arm64` 双架构镜像并推送到：

- `ghcr.io/kikoevans/twilight-backend:latest`
- `ghcr.io/kikoevans/twilight-webui:latest`

> 若 GitHub Packages 默认为私有，请先在仓库对应 Package 设置中改为 `Public`，或先执行 `docker login ghcr.io`。

```bash
git clone https://github.com/KikoEvans/Twilight.git
cd Twilight
cp deploy/docker/.env.example .env
# 编辑 .env（必须设置 POSTGRES_PASSWORD）
docker compose -f docker-compose.ghcr.yml pull
docker compose -f docker-compose.ghcr.yml up -d
```

### 方式二：使用 Dockerfile 本地构建打包

```bash
git clone https://github.com/KikoEvans/Twilight.git
cd Twilight
cp deploy/docker/.env.example .env
# 编辑 .env（必须设置 POSTGRES_PASSWORD）
docker compose up -d --build
```

也可以单独构建镜像：

```bash
# 后端镜像
docker build -t twilight-backend:latest .

# 前端镜像（默认通过 Docker 内网 http://twilight:5000 代理 /api/*）
docker build -t twilight-webui:latest -f webui/Dockerfile webui/
```

启动后访问 `http://localhost:3000`（可在 `.env` 中通过 `WEBUI_PORT` 修改端口）：

- 首次启动会自动在宿主机 `./data/` 目录生成最小配置文件 `./data/config.toml`（默认跳过 Emby，开启一次性 `/setup` 初始化向导）。
- 所有配置文件、上传文件与数据库/配置备份均映射到宿主机 `./data/`（含 `config.toml`、`uploads/`、`db/backups/`），在 WebUI 后台修改并保存的所有配置都会直接持久化到宿主机，方便整目录备份。
- 若仅在内网通过纯 HTTP IP 访问，请将 `./data/config.toml` 中 `session_cookie_secure` 改为 `false` 后重启后端。

## 开发

```bash
go test ./...
cd webui
pnpm install --frozen-lockfile
pnpm dev
```

## 许可证

项目采用 [GNU AGPL v3](LICENSE)，额外说明见 [NOTICE](NOTICE)。
