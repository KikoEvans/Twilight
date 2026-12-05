<div align="center">

![Twilight Logo](Twilight%20Logo.png)

# Twilight 暮光

**Emby / Jellyfin 用户与服务管理面板**

[安装部署](docs/guides/install.md) · [文档](docs/README.md) · [问题反馈](https://github.com/KikoEvans/Twilight/issues)

</div>

Twilight 提供用户与账号管理、注册码、工单、求片、Telegram Bot 与系统运维能力。后端为 Go（`cmd/twilight`），WebUI 为 Next.js（`webui/`），业务状态存储在 PostgreSQL。

## 主要功能

- 用户注册、账号状态、Emby/Jellyfin 绑定与线路管理
- 注册码、续期、签到积分与邮箱验证
- Telegram 绑定、登录、通知与管理员工具
- 工单、公告、媒体搜索与求片
- 设备/IP 审查、操作审计、运行日志、定时任务与数据库备份迁移

## 快速开始（Linux + systemd）

需要 Go 1.26.10+ 与 PostgreSQL。完整步骤、反向代理与配置说明见[安装部署指南](docs/guides/install.md)。

```bash
git clone https://github.com/KikoEvans/Twilight.git
cd Twilight
cp config.production.toml config.toml
# 编辑 config.toml：设置 PostgreSQL、管理员和需要的集成密钥
go build -o bin/twilight ./cmd/twilight
sudo bash deploy/setup-systemd.sh --no-build
```

首次启动前准备 PostgreSQL，并通过 `Admin.uids` / `Admin.usernames` 指定管理员，或按安装指南启用一次性初始化向导。

## Docker（本地构建）

> ⚠️ Docker 方案由社区整理，非官方推荐；使用前请自行测试并备份数据。

```bash
cp deploy/docker/.env.example .env   # 至少设置 POSTGRES_PASSWORD
docker compose up -d --build
```

启动后访问 `http://localhost:3000`；配置、上传与备份持久化在 `./data/`。详细说明见 [Docker 指南](docs/guides/docker.md)。

## 开发

```bash
go test ./...
cd webui && pnpm install --frozen-lockfile && pnpm dev
```

## 许可证

项目采用 [GNU AGPL v3](LICENSE)，额外说明见 [NOTICE](NOTICE)。
