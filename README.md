# Dockery

自托管 Docker Registry。一个可执行文件运行 Distribution 3.1.0、Dockery API 和 React Web UI，通过同一端口提供服务。

[English](./README_EN.md) · [部署指南](./docs/deployment.md) · [设计文档](./docs/dockery-design.md) · [变更日志](./CHANGELOG.md)

## 特性

- 📦 推送 / 拉取 / 浏览 OCI + Docker v2 镜像
- 🔐 CLI 与 Web UI 共用账户：三档角色（`admin` / `write` / `view`）+ per-user glob 仓库模式
- 🔑 Ed25519 短命 registry JWT（默认 5 分钟，registry 通过 JWKS 验签）
- 🛡️ 可动态启用 Tag 防覆盖：现有 tag 不得移动到不同 digest（默认关闭）
- 🌐 React 19 UI：登录、角色守卫、用户 & 权限管理、改密
- 📁 单个可执行文件、单个公开端口，SQLite 和镜像默认保存在数据目录

**v0.1 不做**：镜像扫描、cosign 签名、复制、多租户、HA、代理缓存。

## 界面预览

<table>
<tr>
<td colspan="2" valign="top" align="center"><img src="./docs/screenshots/02-catalog.png" alt="Catalog 首页" /><br/><sub>首页:所有仓库一览,支持搜索</sub></td>
</tr>
<tr>
<td width="50%" valign="top"><img src="./docs/screenshots/03-tag-list.png" alt="Tag 列表" /><br/><sub>Tag 列表:排序、批量多选、多架构、分页</sub></td>
<td width="50%" valign="top"><img src="./docs/screenshots/04-tag-detail.png" alt="Tag 详情" /><br/><sub>Tag 详情抽屉:pull 命令、config、layer 历史、多架构 digest</sub></td>
</tr>
<tr>
<td valign="top"><img src="./docs/screenshots/05-admin-users.png" alt="用户管理" /><br/><sub>用户管理:角色、启停、per-user 仓库 glob 模式</sub></td>
<td valign="top"><img src="./docs/screenshots/06-admin-maintenance.png" alt="维护 / GC" /><br/><sub>维护:触发 Garbage Collection,回收悬空 blob</sub></td>
</tr>
<tr>
<td valign="top"><img src="./docs/screenshots/07-admin-audit.png" alt="审计日志" /><br/><sub>审计日志:登录 / 令牌 / 管理操作,可按 actor / action / 时间过滤</sub></td>
<td valign="top"><img src="./docs/screenshots/01-login.png" alt="登录" /><br/><sub>登录页</sub></td>
</tr>
</table>

## 快速开始

从源码构建需要 Go 1.25+ 和 Node.js 24。也可以解压 Release 中与系统和 CPU 架构匹配的归档。

```bash
make build
./bin/dockery
```

首次启动会创建 `~/.dockery/config.yml`。默认在 `127.0.0.1:6000` 监听，镜像写入 `~/.dockery/data/`，SQLite 写入 `~/.dockery/meta.db`。如果没有提供 `DOCKERY_ADMIN_PASSWORD`，用 `~/.dockery/admin-password` 中生成的密码登录 `admin`。完成改密后可删除初始密码文件。

多数浏览器会阻止直接访问 HTTP 端口 6000。Docker CLI 可以直接连接。开发时可通过下文的 Vite 端口 5173 访问 UI，部署时可在浏览器可用的端口上配置反向代理。

macOS 开机启动可运行 `deploy/macos/install-service.sh`。脚本会安装到 `/usr/local/bin/dockery` 并注册以当前用户运行的系统 LaunchDaemon，需要管理员授权。

容器部署使用 `/data`，可以复用已有 SQLite、密钥和镜像卷。切换前先停止旧实例。

### 推送镜像

```bash
docker login localhost:6000
docker tag hello-world localhost:6000/demo/hello:1
docker push localhost:6000/demo/hello:1
```

## 正式部署

容器部署可拉预构建镜像 —— [`ghcr.io/bizjs/dockery`](https://github.com/bizjs/Dockery/pkgs/container/dockery),不要从源码构建。**生产必须钉具体版本号**,别用滚动的 `:latest`。TLS 请自挂反向代理(nginx / Caddy / Traefik);未启用 TLS 时,docker 客户端要把 `localhost:6000`(或实际地址)加进 `insecure-registries`。

### 方式 A —— `docker run`

```bash
docker run -d \
  --name dockery \
  --restart unless-stopped \
  -p 6000:5000 \
  -v /srv/dockery:/data \
  -e DOCKERY_ADMIN_PASSWORD='change-me-on-first-boot' \
  -e REGISTRY_AUTH_TOKEN_REALM='https://registry.example.com/token' \
  ghcr.io/bizjs/dockery:0.1.0
```

`-v /srv/dockery:/data` 把宿主目录 bind-mount 到容器,生产推荐(好备份)。快速尝试用 named volume(`-v dockery-data:/data`)也行。详见 [存储](#存储--data常用)。

### 方式 B —— `docker compose`

用仓库里的 [`docker-compose.ghcr.yml`](./docker-compose.ghcr.yml):

```bash
export DOCKERY_ADMIN_PASSWORD='change-me-on-first-boot'
export REGISTRY_AUTH_TOKEN_REALM='https://registry.example.com/token'
export DOCKERY_IMAGE='ghcr.io/bizjs/dockery:0.1.0'   # 钉版本

docker compose -f docker-compose.ghcr.yml pull
docker compose -f docker-compose.ghcr.yml up -d
```

首次启动会用 `DOCKERY_ADMIN_PASSWORD` 创建 admin,之后这个环境变量被忽略(改密去 UI 或用 `dockery user passwd`)。

## 用户与权限管理

**Web UI（管理员菜单 → Manage users）** —— 创建用户、改角色、改密、启用/禁用、删除，以及通过 permissions 抽屉给 `write` / `view` 用户添加/编辑/撤销仓库模式。`view` 角色登录后不会看到删除按钮。所有用户都可在头像菜单里自助改密。

**CLI 备用**（无需启动 HTTP 服务）：

```bash
docker exec -it dockery dockery user list
docker exec -it dockery dockery user create alice write
docker exec -it dockery dockery user grant  alice 'alice/*,shared/app'
docker exec -it dockery dockery user passwd alice
docker exec -it dockery dockery user revoke 42     # permission id
docker exec -it dockery dockery user delete alice
```

系统会拒绝删除或降级最后一个 admin。

## Tag 防覆盖设置

管理员可在 **Settings → Registry → Tag overwrite protection** 动态切换，无需重启。开关默认关闭，升级后继续允许覆盖，避免打断已有 CI；空库直接使用默认值且不写配置行，只有管理员实际修改时才在 SQLite 的统一 `system_settings` 表创建或更新 key。开启后首次创建 tag 和重复推送同一 digest 仍然成功，把现有 tag 移到不同 digest 则返回 Registry 原生 `409 DENIED`。需要滚动更新 `latest` 等 tag 时，可把精确 tag 名加入覆盖例外列表；列表默认空，不支持通配符。删除旧 tag 后也可重新使用该名称。

## 配置

### 环境变量

按级别分组：**必须**(否则启动不了)、**常用**(生产几乎都要改)、**其他**(高级透传项)。

**必须**

| 变量 | 说明 |
|---|---|
| `DOCKERY_ADMIN_PASSWORD` | 可选。首次启动时覆盖生成的管理员密码。Compose 文件会要求提供初始密码。 |

**常用**(生产)

| 变量 | 默认值 | 说明 |
|---|---|---|
| `DOCKERY_DATA_DIR` | 原生 `~/.dockery`，容器 `/data` | 也可通过 `-data-dir` 设置。 |
| `DOCKERY_LISTEN` | 原生 `127.0.0.1:6000`，容器 `0.0.0.0:5000` | 也可通过 `-listen` 设置。 |
| `DOCKERY_PUBLIC_URL` | 原生根据监听端口生成，容器 `http://localhost:6000` | 对外 HTTP(S) 地址。也可通过 `-public-url` 设置。 |
| `REGISTRY_AUTH_TOKEN_REALM` | `http://localhost:6000/token` | distribution 在 `WWW-Authenticate` 里告诉 docker CLI 去哪拿 JWT。**必须是 docker CLI 实际能访问到的 URL**,例 `https://registry.example.com/token`。填错 → `docker push` 401。 |
| `DOCKERY_ADMIN_USERNAME` | `admin` | 首次启动的 admin 用户名。users 表为空才生效。 |
| `DOCKERY_IMAGE` *(仅 compose)* | `ghcr.io/bizjs/dockery:latest` | 固定镜像 tag,例如 `ghcr.io/bizjs/dockery:0.1.0`。 |

**其他**(高级)

| 变量 | 说明 |
|---|---|
| `REGISTRY_STORAGE_*` | 配置 Distribution 存储,切 S3 / OSS / Azure 等存储后端。见 [distribution 配置文档](https://distribution.github.io/distribution/about/configuration/)。 |
| 其他 `REGISTRY_*` | `REGISTRY_<SECTION>_<FIELD>` 都会被 distribution 消费(日志级别、HTTP header 等)。 |
| `DOCKERY_OTEL_ENDPOINT` | OTLP/HTTP 端点，例如 `http://jaeger:4318`。设置后启用 Registry 请求追踪。 |

其余项(token TTL、issuer、session cookie 等)在 `docker/rootfs/etc/dockery/config.yaml`(打到镜像里);需要定制就挂自己的 `config.yaml` 到 `/etc/dockery/`。

### 存储 —— `/data`(常用)

所有持久化状态都在容器的 `/data` 下。生产环境**推荐用宿主目录 bind-mount**,备份和巡检就是文件系统操作:

```bash
-v /srv/dockery:/data      # docker run
```

```yaml
# docker-compose.*.yml —— 替换掉 named volume
volumes:
  - /srv/dockery:/data
```

命名 volume(快速体验示例里用的)单机也完全够用,但宿主路径更好备份、快照、迁移。

`/data` 结构:

```
/data/
├── registry/          镜像 blob(默认 filesystem driver)
├── db/dockery.db      SQLite(users / repo_permissions / audit_log)
└── config/
    ├── jwt-private.pem  Ed25519 私钥(0600),单一真源
    └── jwt-jwks.json    每次启动由私钥派生
```

**备份 = `/data` 整包**。丢 `jwt-private.pem` → 签出去的 token 全废;丢 `dockery.db` → 用户表重置。

> 用 `REGISTRY_STORAGE_*` 切 S3 / OSS / Azure 只会搬 `registry/`,`db/` 和 `config/` 仍然需要挂 `/data`。

## 架构

`dockery` 用一个公开端口托管 Web UI、`/api/`、`/token` 和 `/v2/`。Registry 在 Go 进程内验签并处理 OCI 请求。Manifest 写入先经过标签防覆盖逻辑；内部调用通过仅监听回环地址的端口访问 Registry。进程内 GC 会先排空 Registry 正在处理的请求，再扫描和清理镜像存储。

## 本地开发

```bash
DOCKERY_ADMIN_PASSWORD='change-me' make run
cd apps/web-ui && npx --yes pnpm@9 install && npx --yes pnpm@9 dev
```

前端在 `:5173` 热重载，并把 API 和 Registry 请求代理到 `:6000`。

## 发布

`v*` tag 触发 GitHub Actions，构建 macOS 和 Linux 的 amd64、arm64 二进制归档及校验和，同时推送 Linux 多架构容器镜像。

## 致谢

- [`distribution/distribution`](https://github.com/distribution/distribution) —— Dockery 内嵌的 registry 协议实现。
- [`joxit/docker-registry-ui`](https://github.com/joxit/docker-registry-ui) —— 设计 Dockery 的 catalog 与 tag 页面时参考了它的交互形态(布局、体积格式化、manifest 详情流)。Dockery 基于 React 19 完全重写,跑在自家带鉴权的 `/api/registry/*` 接口之上。

## License

见 [LICENSE](LICENSE)。贡献请先开 issue / discussion。
