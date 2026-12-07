# Dockery 部署指南

面向自托管运维者的实战手册。覆盖从 0 到 1 的拉起、配置参考、生产加固、常见运维动作。

> 设计原理与架构细节见 [`dockery-design.md`](./dockery-design.md)。本文只讲**怎么部署和配置**。

## 目录

- [1. 前置准备](#1-前置准备)
- [2. 快速部署(三条命令)](#2-快速部署三条命令)
- [3. 首次启动:会发生什么](#3-首次启动会发生什么)
- [4. 配置参数总表](#4-配置参数总表)
  - [4.1 容器环境变量](#41-容器环境变量)
  - [4.2 dockery-api YAML 配置](#42-dockery-api-yaml-配置)
  - [4.3 distribution registry 配置(REGISTRY_*)](#43-distribution-registry-配置registry_)
  - [4.4 挂载卷与数据布局](#44-挂载卷与数据布局)
- [5. 生产部署加固](#5-生产部署加固)
- [6. 升级与回滚](#6-升级与回滚)
- [7. 运维操作](#7-运维操作)
- [8. 故障排查](#8-故障排查)
- [9. 已知限制 / 未做项](#9-已知限制--未做项)

---

## 1. 前置准备

- 原生部署使用 Release 二进制，或用 Go 1.25+ 和 Node.js 24 从源码构建。容器部署使用 Docker 和 Compose。
- 至少 **512 MB** 可用内存、**5 GB** 可用磁盘(随镜像增长)
- 一个**对外可达的 HTTPS URL**(生产)或 `localhost:2050`(开发)
- 开发模式下,Docker Daemon 需要信任本地 insecure registry:

  ```json
  // Docker Desktop → Settings → Docker Engine
  {
    "insecure-registries": ["localhost:2050"]
  }
  ```

---

## 2. 快速部署(三条命令)

**A. 原生二进制**

```bash
make build
./bin/dockery
```

如果使用 Release 二进制，解压后运行相同参数。需要在本机构建容器时可用 `make dev`。

**B. 拉 GHCR 镜像**(适合纯部署):

```bash
curl -O https://raw.githubusercontent.com/bizjs/Dockery/main/docker-compose.ghcr.yml
export DOCKERY_ADMIN_PASSWORD='change-me-on-first-boot'
export REGISTRY_AUTH_TOKEN_REALM='https://registry.example.com/token'   # 生产必改
docker compose -f docker-compose.ghcr.yml pull
docker compose -f docker-compose.ghcr.yml up -d
```

Docker CLI 使用 `docker login localhost:2050`。浏览器访问 [http://localhost:2050](http://localhost:2050) 使用 Web UI。

---

## 3. 首次启动:会发生什么

`dockery` 进程按顺序做以下操作。

1. **读取 `~/.dockery/config.yml`**，首次启动时生成文件，也可通过 `-conf` 指定 YAML。启动时锁定状态目录。
2. **打开原生 SQLite `~/.dockery/meta.db`**，镜像默认放在 `~/.dockery/data/`。容器继续使用 `/data/db/dockery.db`。`ent.Schema.Create` 自动建表(users / repo_permissions / audit_log)
3. **加载或生成 Ed25519 密钥**
   - 若 `/data/config/jwt-private.pem` 存在:读进来
   - 否则:`ed25519.GenerateKey` 生成,PKCS#8 写 `jwt-private.pem`(0600)
   - **无论新旧**,每次启动都派生 `jwt-jwks.json`(0644),tmp+rename 原子覆写
4. **`EnsureAdmin`**:users 表为空时,用 `DOCKERY_ADMIN_USERNAME` / `DOCKERY_ADMIN_PASSWORD` 建第一个 admin。
   - 原生未设密码时生成随机初始密码，写入权限为 `0600` 的 `~/.dockery/admin-password`。
   - 已有用户 → 忽略 env,走正常启动
5. **加载内嵌 Distribution**，用已有 JWKS 校验 Registry JWT。原生默认监听 `127.0.0.1:2050`，容器对外监听 `:5000`。Web UI、API 和 Registry 共用该端口。

---

## 4. 配置参数总表

### 4.1 容器环境变量

真正最常用的只有 3 个:

| 变量 | 默认 | 场景 | 备注 |
|---|---|---|---|
| `DOCKERY_ADMIN_USERNAME` | `admin` | 首次启动 | 空 DB 才生效,之后忽略 |
| `DOCKERY_ADMIN_PASSWORD` | 随机生成 | 首次启动 | 可显式覆盖，Compose 文件要求提供该变量 |
| `REGISTRY_AUTH_TOKEN_REALM` | `http://localhost:2050/token` | 总是要改 | 必须是 docker CLI 实际能访问到的 URL,例 `https://registry.example.com/token` |

`DOCKERY_PUBLIC_URL`（或 `-public-url`）用于声明对外地址并生成 Token realm。显式设置的 `REGISTRY_AUTH_TOKEN_REALM` 优先。

另有一批 distribution 原生的 `REGISTRY_*` 透传规则(见 §4.3)。

### 4.2 dockery-api YAML 配置

二进制通过 `-conf /path/to/config.yaml` 加载自定义配置。Compose 中可把文件挂载到容器后设置 `command: ["-conf", "/etc/dockery/config.yaml"]`。留空 `dockery.registry.upstream_url` 使用内嵌 Registry。设置外部 Registry URL 时启动仅 API 的兼容模式。

**完整字段表**:

| 路径 | 类型 | 默认 | 作用 |
|---|---|---|---|
| `server.http.network` | string | `tcp` | 绑定协议 |
| `server.http.addr` | string | `127.0.0.1:2050` | 原生监听端口。容器默认 `0.0.0.0:5000` |
| `server.http.timeout` | duration | `30s` | API handler 超时 |
| `data.database.driver` | string | `sqlite` | 目前只支持 sqlite(modernc) |
| `data.database.source` | string | 容器: `file:/data/db/dockery.db?cache=shared&_pragma=...` | DSN;pragma 里 WAL 日志模式 + 外键约束必须保留 |
| `dockery.keystore.private_path` | string | `/data/config/jwt-private.pem` | Ed25519 私钥路径,单一真源 |
| `dockery.keystore.jwks_path` | string | `/data/config/jwt-jwks.json` | registry 验签用的 JWKS(由私钥每次启动派生) |
| `dockery.token.issuer` | string | `dockery-api` | **必须**等于 registry `auth.token.issuer` |
| `dockery.token.audience` | string | `dockery` | **必须**等于 registry `auth.token.service` |
| `dockery.token.ttl_seconds` | int | `300` | 每次 `/token` 签发的 JWT 生命期(秒);建议保持 5 分钟 |
| `dockery.token.public_url` | string | `""` | 原生默认按监听端口计算，外网部署时填对外地址 |
| `dockery.admin.username` | string | `admin` | 首启 admin 名(env 优先) |
| `dockery.admin.password` | string | `""` | 首启 admin 密码(env 优先,**不建议写这里**) |
| `dockery.session.ttl_hours` | int | `168` | UI 会话有效期(小时),默认 7 天 |
| `dockery.session.cookie_name` | string | `dockery_session` | HttpOnly cookie 名 |
| `dockery.session.cookie_secure` | bool | `false` | **生产 HTTPS 必须改 true**,否则 cookie 走 HTTP |
| `dockery.gc.supervisorctl_bin` | string | `/usr/bin/supervisorctl` | 仅外部 Registry 兼容模式 |
| `dockery.gc.supervisord_conf` | string | `/etc/supervisord.conf` | 同上 |
| `dockery.gc.registry_bin` | string | `/usr/local/bin/registry` | 同上 |
| `dockery.gc.registry_conf` | string | `/etc/docker/registry/config.yml` | 同上 |
| `dockery.gc.service_name` | string | `registry` | supervisord `[program:registry]` 的 name |
| `dockery.gc.delete_untagged` | bool | `true` | GC 时顺便清理无 tag 的 manifest(强烈推荐保持 true) |
| `dockery.gc.registry_root_dir` | string | `/data/registry` | distribution `storage.filesystem.rootdirectory` 的镜像;GC 后扫这个目录删空 repo |
| `dockery.gc.prune_empty_repos` | bool | `true` | 是否在 GC 后清理"零 tag 但还挂着的 repo 目录"(distribution 自己不删,catalog 里会一直看到僵尸项) |
| `dockery.gc.timeout_seconds` | int | `1800` | 单次 GC 全流程硬超时;超大仓库要调高 |

### 4.3 distribution registry 配置(`REGISTRY_*`)

distribution 有**原生** env 替换机制:`REGISTRY_<A>_<B>_<C>=v` → `config.yml` 中 `a.b.c = v`。内嵌默认值来自 `apps/api/internal/embeddedregistry/config.go`。公开端口和验签配置由 Dockery 统一管理。

**最常改的**:

| 变量 | 默认 | 作用 |
|---|---|---|
| `REGISTRY_AUTH_TOKEN_REALM` | `http://localhost:2050/token` | **必改**(见 §4.1) |
| `REGISTRY_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY` | `/data/registry` | 默认 OK;容器外挂 volume |
| `REGISTRY_STORAGE_DELETE_ENABLED` | `true` | 必须为 true,否则 UI 删除不工作 |

**切到对象存储**(示例,S3):

```yaml
environment:
  REGISTRY_STORAGE: s3
  REGISTRY_STORAGE_S3_REGION: us-east-1
  REGISTRY_STORAGE_S3_BUCKET: my-registry
  REGISTRY_STORAGE_S3_ACCESSKEY: AKIA...
  REGISTRY_STORAGE_S3_SECRETKEY: ...
```

切后端后 `/data/registry/` volume 只剩空目录,别急着删 — 想回滚得留着旧 blob。

**⚠️ 不要动这几个**:

| 变量 | 原因 |
|---|---|
| `REGISTRY_HTTP_ADDR` | 内部监听由 Dockery 分配。公开端口用 `DOCKERY_LISTEN`。 |
| `REGISTRY_AUTH_TOKEN_ISSUER` | 内嵌模式下同步应用于签发和验签。外部 Registry 模式需与 API 配置一致。 |
| `REGISTRY_AUTH_TOKEN_SERVICE` | 内嵌模式下同步应用于签发和验签。外部 Registry 模式对应 `dockery.token.audience`。 |
| `REGISTRY_AUTH_TOKEN_JWKS` | 固定 `/data/config/jwt-jwks.json`,和 keystore 输出路径绑死 |

### 4.4 挂载卷与数据布局

**一个 volume,一个备份点**:

```
/data/
├── registry/              镜像 blob(filesystem driver 下)
├── db/
│   └── dockery.db         SQLite 主库 — users / repo_permissions / audit_log
└── config/
    ├── jwt-private.pem    Ed25519 私钥(0600)— 单一真源
    └── jwt-jwks.json      派生的 JWKS(每次启动覆写)
```

**备份 = `/data/` 整包打 tar**。任何时候只要保住:
- `db/dockery.db` → 用户、权限、审计日志都还在
- `config/jwt-private.pem` → 已签出去的 token 仍然能验(虽然 5 分钟就过期,但避免用户被迫重登)
- `registry/` → 镜像本身

没 `jwt-private.pem` 就等于 registry 的信任根丢了 — 所有在途 token 作废,用户被迫全员重新 `docker login`。

---

## 5. 生产部署加固

按清单走,每一项都是必做:

### 5.1 TLS 终端

Dockery 容器内**不做 TLS**(v0.1 没集成 Let's Encrypt)。外面放个反代:

```nginx
# /etc/nginx/sites-enabled/dockery
server {
    listen 443 ssl http2;
    server_name registry.example.com;

    ssl_certificate     /etc/letsencrypt/live/registry.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/registry.example.com/privkey.pem;

    # 镜像可能很大 — 取消 body 限制 + 关 buffering
    client_max_body_size 0;
    proxy_request_buffering off;
    proxy_buffering off;
    proxy_http_version 1.1;

    location / {
        proxy_pass http://127.0.0.1:2050;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 900s;
    }
}

server {
    listen 80;
    server_name registry.example.com;
    return 301 https://$host$request_uri;
}
```

对应的 docker-compose 覆盖:

```yaml
services:
  dockery:
    environment:
      REGISTRY_AUTH_TOKEN_REALM: https://registry.example.com/token
    # 把容器 :5000 只绑本地,别暴露到公网
    ports: !reset []
    ports:
      - "127.0.0.1:2050:5000"
    volumes:
      - ./cookie-secure.yaml:/etc/dockery/config.yaml:ro
```

`cookie-secure.yaml` 至少包含:

```yaml
dockery:
  session:
    cookie_secure: true     # ★ 生产强制
    cookie_name: dockery_session
    ttl_hours: 168
```

### 5.2 日志 & 监控

- Dockery API 和内嵌 Registry 写入进程日志。容器部署用 `docker logs dockery` 查看。
- **Registry 请求追踪**。设置 `DOCKERY_OTEL_ENDPOINT` 发送 OTLP/HTTP traces。

### 5.3 备份

最低频率:**每日 cron**:

```bash
# /etc/cron.daily/dockery-backup
#!/bin/sh
set -e
SNAP=/var/backups/dockery-$(date +%F).tgz
docker exec dockery sqlite3 /data/db/dockery.db '.backup /tmp/db.bak'   # 在线安全备份
docker run --rm -v dockery_dockery-data:/data -v /var/backups:/out \
  alpine tar czf /out/dockery-$(date +%F).tgz -C /data .
```

测过才算有备份 — 每月跑一次 restore 演练。

### 5.4 资源限制

```yaml
services:
  dockery:
    deploy:
      resources:
        limits:
          cpus: '2'
          memory: 2G
        reservations:
          memory: 256M
```

---

## 6. 升级与回滚

**升级**:

```bash
docker compose -f docker-compose.ghcr.yml pull
docker compose -f docker-compose.ghcr.yml up -d    # 重建 dockery 容器
```

SQLite schema 会自动 migrate（`ent.Schema.Create` 幂等且默认只增不删）。首次升级到支持动态设置的版本时只新增空的 `system_settings` 表；`registry.prevent_tag_overwrite` 缺失时业务使用默认 false，`registry.tag_overwrite_exclusions` 缺失时使用空列表，启动不会写默认行。只有管理员实际修改时才创建或更新对应 key。两项策略在事务中更新，主开关的 version 作为整个策略的乐观锁版本。旧版保存的 boolean 开关值无需转换即可读取，旧用户、权限、审计和仓库元数据不会被改写，重复启动也不会制造配置记录。密钥持久化在 volume,升级不丢。

**回滚**:

```bash
export DOCKERY_IMAGE=ghcr.io/bizjs/dockery:0.8.0
docker compose -f docker-compose.ghcr.yml up -d
```

`DOCKERY_IMAGE` 就是 `docker-compose.ghcr.yml` 里用来拉镜像的变量,不指定就是 `:latest`。**生产请锁版本**(如 `:0.9.0`,镜像 tag 不带 `v` 前缀),不要跟 `:latest`。

**schema 降级**：ent auto-migrate 只加不删，旧版本会忽略不认识的 `system_settings` 表，表和值仍保留。但功能不会随数据库一起降级兼容：若保护开启后回滚到没有 TagGuard 的旧镜像，旧版本期间会重新允许覆盖；再次升级会恢复保存的开启状态。正常回滚前应先到 Settings 关闭开关。其它不兼容字段变更会在 release note 明确标注，届时 restore 备份再启老版本。

---

## 7. 运维操作

### 7.1 用户与权限

**Web UI**(管理员菜单 → Manage users):创建 / 改角色 / 改密 / 禁用 / 删除 / 管理 repo 模式。

**CLI**(无 HTTP 即可用):

```bash
docker exec -it dockery dockery user list
docker exec -it dockery dockery user create alice write
docker exec -it dockery dockery user grant  alice 'alice/*,shared/app'
docker exec -it dockery dockery user passwd alice
docker exec -it dockery dockery user revoke 42       # permission id
docker exec -it dockery dockery user delete alice
```

系统会拒绝:
- 删或降最后一个 admin
- 删自己、禁用自己

### 7.2 垃圾回收

在 Web UI 的 **Maintenance** 页面触发 GC。Dockery 先排空正在处理的 Registry 请求，然后在进程内运行 Distribution 的 mark-and-sweep。维护期间新 Registry 请求返回 HTTP 503。GC 完成后恢复服务并重新同步镜像目录。

文件系统模式下，允许清除无标签 manifest 时也会清理无标签且无用的仓库目录。S3 等对象存储跳过目录清理。大型仓库可调整 `dockery.gc.timeout_seconds`，默认 1800 秒。

### 7.3 审计日志

Web UI(管理员菜单 → Audit log)按 actor / action / 时间段过滤,可展开看 JSON detail。覆盖 17 种动作:token / auth / user / permission / image / gc。

HTTP 直接查也行:

```bash
curl -b cookie.txt 'https://registry.example.com/api/audit?action=token.denied&limit=50'
```

---

## 8. 故障排查

| 症状 | 原因 / 排查 |
|---|---|
| `docker login` 超时 | `REGISTRY_AUTH_TOKEN_REALM` 不是 CLI 能访问的 URL;检查 DNS / 防火墙 |
| `docker push` 401 `invalid_token` | `dockery.token.issuer` / `audience` 和 registry `auth.token.issuer` / `service` 不一致;**或** `jwt-jwks.json` 丢了(重启 api 会自动重建) |
| Dockery 启动失败 | 检查启动日志和数据目录权限，确认首次启动时设置了管理员密码。 |
| UI 登录后立刻又被踢回登录页 | `cookie_secure: true` 但反代没 `X-Forwarded-Proto https` → 浏览器不回传 cookie |
| 删镜像 UI 返回 503 | Registry 正处于 GC 维护窗口。 |
| GC 提示 "already in progress" | 已有 GC 正在运行。等待完成后重试。 |
| SQLite "database is locked" | 并发大 / volume 在网络盘上;确认 volume 是本地磁盘,不要放 NFS |
| 首次管理员密码 | 读取 `~/.dockery/admin-password`，或者使用首次启动时指定的密码。 |

查日志:

```bash
docker logs dockery                           # 全部
docker logs dockery | grep dockery-api        # 后端
docker logs dockery | grep registry           # upstream
curl -fsS http://127.0.0.1:2050/readyz         # 服务就绪检查
```

---

## 9. 已知限制 / 未做项

v0.1 明确不做:

- ❌ 内置 TLS / Let's Encrypt 自动证书 — 请在前面放 nginx/Caddy/traefik
- ❌ 密钥轮换 UI(`/api/admin/rotate-signing-key` 后端是 stub) — 要轮换目前只能手动删 `jwt-private.pem` 后重启容器,这会让所有已签 token 立即失效,用户重登(正式的轮换端点在 M4 路线图)
- ❌ 镜像扫描 / cosign 签名 / 复制 / 多租户 / HA — 不在 v0.1 范围
- ❌ Session 持久化 — 目前进程内存 store,**dockery-api 重启 = 所有 UI 用户被强制重登**(docker CLI 不受影响,token 是独立的)

如果你的场景卡在上面某条,开 issue 讨论优先级。
