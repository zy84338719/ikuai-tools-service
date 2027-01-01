# ikuai-tools-service

> iKuai 路由器统一管理服务：多路由器管理、防火墙/分流规则编排、定时同步、Prometheus 监控、Web 管理界面。基于 [ikuai-api](https://github.com/zy84338719/ikuai-api) v4-only SDK（仅支持 iKuai v4 + 个人 API 令牌）。

## 特性

- **多路由器管理**: 一套服务管理多台 iKuai，路由器配置持久化到 DB，通过 API 增删改查热生效（无需重启）
- **RESTful 多实例 API**: 所有资源按 `/api/v1/ikuai/:router_id/...` 寻址，每台路由器资源独立
- **鉴权与审计**: API Key 鉴权（`Authorization: Bearer` / `X-API-Key`），所有写操作记录到审计表
- **分流自动化**: custom_isp / stream_domain 定时同步，按路由器隔离执行，执行历史持久化（变更/失败/耗时）
- **可观测性**: 结构化日志（oekit/logx + 请求 ID 链路）、内嵌 Prometheus exporter（带 router 标签）、真实健康探针（含 Nacos 注册状态）
- **Web 管理界面**: 内嵌 `/ui`，路由器切换、规则查看、手动触发同步、路由器增删
- **全栈技术**: CloudWeGo Hertz + Kitex + GORM（SQLite/MySQL/PostgreSQL）+ Redis + oekit（bootstrap/logx/timertask/middleware）

## 快速开始

```bash
# 1. 准备配置
cp configs/config.yaml.example configs/config.yaml
# 编辑 configs/config.yaml：设置 auth.api_key，ikuai.token（或留空后续通过 API 添加路由器）

# 2. 运行（SQLite 免外部依赖，表会自动迁移）
make run
# 或：CONFIG_PATH=configs/config.yaml go run ./cmd/server

# 3. 访问
#   Web 界面:  http://<host>:9997/ui
#   健康:      http://<host>:9997/ready
#   指标:      http://<host>:9100/metrics
```

### 添加一台路由器

```bash
# 通过 API 添加路由器（设了 auth.api_key 时带 Bearer）
curl -X POST http://localhost:9997/api/v1/routers \
  -H "Authorization: Bearer <your-api-key>" \
  -H "Content-Type: application/json" \
  -d '{"name":"office","base_url":"https://192.168.1.1","token":"<router-api-token>"}'

# 之后所有操作带上 router_id
curl -H "Authorization: Bearer <your-api-key>" \
  http://localhost:9997/api/v1/ikuai/office/system/status
```

> 个人 API 令牌在路由器管理界面：**系统设置 → 个人令牌**。

## 主要 API

> 以下路径均省略 `/api/v1/ikuai/:router_id` 前缀。除标注只读外，均为完整 CRUD。

| 分组 | 路径 | 说明 |
|------|------|------|
| **路由器管理** | `/api/v1/routers` | CRUD（不区分 router_id） |
| **系统监控** | `monitoring/{interfaces-traffic,downstream,switch,network,app-traffic-summary,clients-traffic-summary}` | 流量/拓扑（只读） |
| **系统状态** | `system/{status,interfaces,devices}` | CPU/内存/接口/设备（只读） |
| **系统运维** | `system/{backup,upgrade,reboot,remote-access,disks,web-admin}` | 备份恢复/固件升级/定时重启/远程访问/磁盘/账号 |
| **日志** | `log/{notice,system,auth,dhcp,pppoe,arp,ddns,web-activity,wireless}` | 9 类设备日志（只读） |
| **防火墙** | `firewall/{acl,dnat,ip-group,ipv6-group,mac-objects,custom-isp,stream-domain,stream-ipport,conn-limit,mac-rules}` | 规则增删改查 |
| **对象组** | `objects/{mac,domain,port,protocol,time}` | 对象组 CRUD（ACL/分流规则引用底座） |
| **网络** | `network/{wan,lan,dhcp/*,dns/static,route/static,dmz,nat,qos/ip,qos/mac,vlan}` | 网络配置 |
| **VPN** | `vpn/{pptp,l2tp}` | VPN 客户端 |
| **多WAN/分流** | `routing/{load-balance,app-protocols}` | 负载均衡/应用分流 |
| **同步任务** | `sync/{status,custom-isp,stream-domain}` | 分流任务状态/手动触发 |
| 鉴权 | `/api/v1/auth/login` | API Key 换 token |
| 健康 | `/health` `/live` `/ready` `/ping` `/version` | 探针（public） |

覆盖 SDK 151 个端点中的 ~90 个，横跨全部 12 个分组。

---

## 项目结构

```
ikuai-tools-service/
├── cmd/server/                    # 程序入口 + bootstrap（路由注册、中间件、依赖装配）
├── configs/                       # config.yaml(.example)
├── gen/                           # Hz 生成的 HTTP 路由/模型（health/common）— 勿手改
├── idl/                           # Hertz IDL（proto）定义
├── internal/
│   ├── ikuai/                     # 多路由器连接 Registry（核心）
│   ├── job/                       # 定时同步任务（custom_isp/stream_domain）+ 执行历史
│   ├── app/router/                # 路由器 CRUD service
│   ├── conf/                      # 配置结构与校验
│   ├── pkg/                       # logger / resp / errors / ctxkey
│   ├── repo/                      # db（GORM 模型/DAO）、redis
│   └── transport/http/            # handler（业务）+ middleware（auth/audit/cors/logger/recovery）
├── Dockerfile                     # 从 monorepo 根构建（见下）
└── Makefile
```

### 分层架构

```
HTTP 请求 → middleware（Recovery→Logger→CORS→Auth→Audit）
         → handler（按 :router_id 解析 Manager）
         → ikuai.Registry（取对应路由器的 *Client）
         → ikuai-api SDK（v4 REST / ActionCall 逃生舱）
         → 路由器

job（定时）→ Registry.Names() 遍历每台路由器 → SyncCustomISP/SyncStreamDomain → job_runs 落库
```

## 安全

- **鉴权**：`auth.api_key` 设置后，所有非 public 请求需带 `Authorization: Bearer <key>` 或 `X-API-Key: <key>`。**release 模式下空 key 会拒绝启动**；debug 模式允许无鉴权（仅限可信内网）。
- **审计**：所有写操作（POST/PUT/PATCH/DELETE）记录到 `audit_logs`（actor/method/path/router_id/status/req_id/ip）。
- **CORS**：`server.cors_origins` 配置允许的来源白名单，默认 `*`（可信内网）；公网部署应收紧。
- 路由器 token 明文存库（`routers.token`，API 响应已脱敏为 `has_token`），请保护数据库访问。

## 配置

完整配置项见 `configs/config.yaml.example`（含逐项注释）。关键项：

| 项 | 说明 |
|----|------|
| `server.mode` | `release` 强制鉴权；`debug` 允许无鉴权 |
| `server.cors_origins` | CORS 白名单，默认 `*` |
| `auth.api_key` | API Key，release 模式必填 |
| `ikuai.*` | 默认路由器（legacy；推荐用 `/api/v1/routers` API 管理） |
| `metrics.*` | 内嵌 Prometheus exporter（独立 9100 端口） |
| `jobs.*` | 定时同步任务（custom_isp / stream_domain） |
| `nacos.*` | Nacos 注册发现 + 远程配置（oekit registry/nacos），空 `addr` 关闭 |

## Nacos 服务发现

配置 `nacos.addr` 后（配置结构直接内嵌 oekit `registry/nacos.Bootstrap`，支持 `NACOS_ADDR` 等环境变量覆盖）：

- **服务注册**（oekit `bootstrap/nacos` NNS）：HTTP API 按 `app.name` 注册到 `server.port`，Kitex AgentGateway 按 `agent_gateway.service_name` 注册到 `agent_gateway.port`；注册在 server 就绪（`app.Ready()`）之后执行，关停时先反注册。注册状态经 `/health` 的 `nacos` 检查项暴露（注册失败报 degraded，不摘流）。
- **远程配置**：同时配置 `nacos.data_id` 时，启动期用 oekit `registry/nacos.LoadAndMerge` 将该 Nacos 配置合并覆盖本地文件（远端优先；拉取失败中止启动，避免用过期配置静默跑）。
- **配置热更新**：启动后经 oekit `registry/nacos.ListenCtx` 监听 `data_id` 变更，推送即生效——`auth.api_key`（免重启轮换）、`log.level`（即时调级）、`jobs.*` 等运行时读取的配置直接生效；`server`/`database`/`redis`/`nacos` 等启动期接线的段变更会记录 WARN 提示需重启。非法推送（校验失败）被拒绝，保持当前配置继续运行。
- **agent 侧发现**：ikuai-agent 配置同款 `nacos.addr` 后，通过 NNS 解析 `agent.service_name`（默认 `ikuai-agent-gateway`）选择健康实例连接，`agent.server_addr` 作为注册中心故障时的静态兜底（实测注册中心宕机时自动回退直连）。

## 部署

### Docker

单仓库标准构建（依赖 ikuai-api v1.7.0 / ikuai_exporter v1.0.1 / oekit 均从 module proxy 按正式版本解析）：

```bash
docker build -t ikuai-tools-service .

# 运行（挂载真实配置 + 数据库卷）
docker run -d -p 9997:9997 -p 9100:9100 \
  -v $PWD/config.yaml:/app/configs/config.yaml \
  -v ikuai-data:/app/data \
  -e CONFIG_PATH=/app/configs/config.yaml \
  ikuai-tools-service
```

> 默认 SQLite 数据库落在 `/app`；如用 MySQL/PostgreSQL，在 config 里配 `database.*`。

### 本地开发

仓库的 `go.mod` 只引用正式发布版本；本地联调未发布的 sibling 改动时，用 Go workspace（`go.work` 已 gitignore）：

```bash
cat > go.work <<'EOF'
go 1.27.5

use .

replace github.com/zy84338719/ikuai-api => ../ikuai-api
replace github.com/zy84338719/ikuai_exporter => ../ikuai_exporter
EOF
```

## 技术栈

- [CloudWeGo Hertz](https://github.com/cloudwego/hertz) — HTTP 框架
- [CloudWeGo Kitex](https://github.com/cloudwego/kitex) — AgentGateway 双向流 RPC
- [ikuai-api](https://github.com/zy84338719/ikuai-api) — iKuai v4 SDK
- [GORM](https://gorm.io/) — ORM（SQLite/MySQL/PostgreSQL）
- [oekit](https://oekit.github.io/) — 应用基建（bootstrap 生命周期 / logx 日志 / timertask 定时任务 / registry Nacos 注册发现 / middleware 中间件栈）
- [Prometheus client_golang](https://github.com/prometheus/client_golang) — 指标

## 代码生成（IDL 驱动）

health/common 的路由由 Hz 从 `idl/` 生成到 `gen/`（已提交，开箱即用）。新增 HTTP 接口时：

```bash
make gen-http-update IDL=<proto>   # 更新；详见 Makefile
```

> 业务 handler（`internal/transport/http/handler/ikuai_*.go`）和路由注册（`bootstrap.go`）是手写的，不受代码生成影响。

---

## License

MIT
