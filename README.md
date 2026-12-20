# webmango：参照 webman 设计的 Go 常驻内存多进程框架（附 Rust 对照实现）

> 目标：参照 [webman 文档](https://www.workerman.net/doc/webman/) 的核心理念，用 Go 或 Rust 实现一个「最小内核 + 常驻内存 + 多 worker 进程 + 进程管理 + 完整 Web 能力」的框架，并量化比较两种语言谁更合适。
>
> **结论：主框架选择 Go。** Go 版 `webmango` 是一个可运行的完整框架（含 blog 示例应用）；Rust 版（axum + tokio）只实现同名核心 API 的最小对照，用于给出性能与成本参照。详细数据与论证见 [`docs/COMPARISON.md`](docs/COMPARISON.md)。

---

## 1. 结论摘要

| 维度 | Go（webmango 主实现） | Rust（axum 最小对照） |
| --- | --- | --- |
| 与 webman 理念贴合度 | **高**：goroutine + 多进程 supervisor + 常驻内存，模型几乎一一对应 | 中：async/tokio 生态是另一套心智模型，多进程 supervisor 需自行搭建 |
| 已实现范围 | 路由/分组/中间件/控制器/DI/事件/钩子/Session/视图/静态文件/WebSocket/SSE/自定义进程/插件/CLI/热重载/主从进程管理 + 13 个示例插件（SEO、缓存、表单、安全、备份、多语言、统计、搜索、对象存储、用户权限、AI、管理后台、demo） | 仅 5 个同名 API + CORS + 404 fallback + 优雅退出 |
| 吞吐（本机，3 个接口） | c=100 单轮 2.4 万 ~ 5.1 万 rps；c=64 三轮中位数 4.2 万 ~ 6.2 万 rps | c=100 单轮 5.4 万 ~ 6.7 万 rps；c=64 三轮中位数 5.9 万 ~ 8.6 万 rps（快约 1.4x ~ 2.7x，随接口与负载波动） |
| 单进程内存（RSS） | 约 24 ~ 28 MB（HTTP worker） | 约 6.8 ~ 7.8 MB |
| 干净构建耗时（release） | 8.8 ~ 12.9 s（示例应用） | 14.4 ~ 23.4 s |
| 增量编译 | 0.14 s | 1.9 ~ 2.9 s |
| 依赖规模 | 直接依赖 2 个（`yaml.v3`、`x/sys`），共 4 个模块 | `Cargo.lock` 53 个包 |
| 二进制体积 | 15.9 MB（blog 示例，含框架与全部能力） | 1.46 MB（仅最小对照） |
| 源码规模 | 框架 6,255 行（webman 6,112 + hooks 143）+ 示例 5,612 行（blog 685 + 13 个插件 4,927）+ 测试 5,660 行（webman 2,991 + hooks 94 + 插件 2,575） | 190 行（仅最小对照） |

**为什么是 Go：**

1. **理念同构**：webman 是「常驻内存 + 多 worker 进程 + 事件循环 + 主进程守护」。Go 的 goroutine 调度、标准库 `net/http`、`os/exec`/信号处理可以直接复刻这一模型，不需要引入重量级运行时；一个 worker 进程内天然高并发，Unix 下再叠加多进程 `SO_REUSEPORT` 就得到与 webman 一致的多进程 + 多协程结构。
2. **开发效率与可维护性**：实现同样完整的框架能力，Go 代码直白、工具链统一（`go build/test/vet/fmt` 开箱即用）；Rust 仅实现 5 个接口的对照代码就引入了 53 个 crate，完整框架（Session、视图、WebSocket、插件、进程管理、热重载）所需的 async 生命周期/所有权设计成本要高出一个量级。
3. **编译与迭代速度**：Go 增量构建 0.14 s、干净构建约 9~13 s；Rust 干净 release 14~23 s，且业务代码越大差距越明显。对「写业务为主」的 Web 框架，迭代速度直接影响生产力。
4. **生态与人才**：Go 在 Web 后端、DevOps、云原生领域生态成熟，招聘与交接成本低；Rust Web 生态（axum/tokio/serde 等）质量很高但在快速业务迭代、ORM/模板/管理后台等周边上仍不如 Go 丰富。
5. **性能差距可接受**：Rust 在本机基准中吞吐约为 Go 的 1.4~2.7 倍、内存约为 Go 的 1/4~1/3，这是真实优势；但 Go 版在 Windows 上只用了 **1 个 HTTP worker 进程**（Go 运行时内并发），在 Linux 上可开启多进程 `SO_REUSEPORT`，且业务通常受数据库/IO 限制，Rust 的裸吞吐优势并不足以抵消开发成本。
6. **务实的分工**：如果未来某个模块确实需要极限性能或极低内存（例如高频协议解析、网关热路径），可以把该模块用 Rust/CGo 或独立 Rust 服务实现，而不是用 Rust 重写整个业务框架。

---

## 2. 目录结构

> 下文命令与目录以检出目录 `D:\work\webmango` 为例；若本地检出路径不同，请替换为实际路径。

```
D:\work\webmango
├─ README.md                  本文件
├─ docs/COMPARISON.md         Go vs Rust 详细对比与基准报告
├─ bench_results_clean.txt    基准原始输出（c=100, d=8s, warmup=2s）
├─ bench_medians_raw.txt      3 轮交替基准原始输出（c=64, d=3s, warmup=1s）
├─ build_metrics.txt          编译时间/源码行数/依赖/二进制大小实测
├─ go/                        Go 版 webmango（主实现）
│  ├─ go.mod / go.sum         仅 2 个直接依赖：gopkg.in/yaml.v3、golang.org/x/sys
│  ├─ webman/                 框架内核（package webman）
│  │  ├─ app.go               应用装配、dispatch、异常恢复、插件注册
│  │  ├─ engine.go            读取 config/*.yaml 构建运行时（server/process/middleware/...）
│  │  ├─ router.go            路由树：分组、参数、正则约束、命名、路由级中间件、Fallback
│  │  ├─ context.go           请求上下文与响应助手（Bind/JSON/HTML/View/Stream/File/...）
│  │  ├─ middleware_builtin.go 内置中间件：CORS、Static、AccessLog、BodyLimit、Recover
│  │  ├─ container.go         轻量 DI 容器（Bind/Instance/Resolve/Make/Invoke + 泛型）
│  │  ├─ config.go            配置加载：YAML→命名空间、${ENV:default} 展开、热重载
│  │  ├─ errors.go            统一错误模型与 JSON/HTML 错误页
│  │  ├─ session.go           文件 Session + HMAC-SHA256 签名 Cookie
│  │  ├─ view.go              HTML 模板视图（缓存/自动转义）
│  │  ├─ logger.go            日志（控制台/文件/按天）
│  │  ├─ websocket.go         RFC 6455 WebSocket 实现（Hijack + 帧编解码）
│  │  ├─ process.go           自定义进程接口、WorkerHandle（ServeTCP/ServeWS/ServeHTTP）
│  │  ├─ master.go            主进程 supervisor：拉起/守护/重启 worker、reload、status、控制端口
│  │  ├─ worker.go            worker 子进程入口：心跳自退、优雅停机
│  │  ├─ control.go           127.0.0.1 随机端口 + token 控制面、pid/ctl 文件
│  │  ├─ plugin.go            插件模型：清单/生命周期/状态文件/设置合并/依赖与优先级
│  │  ├─ cli.go               CLI：start/stop/restart/reload/status/route:list/plugin:*/make:*
│  │  ├─ listen_unix.go       Unix：SO_REUSEPORT 监听
│  │  ├─ listen_windows.go    Windows：普通监听（单 worker 内多 Accept 循环）
│  │  └─ *_test.go            单元测试（含插件状态/优先级/依赖/CLI 测试）
│  ├─ event/                  进程内同步事件总线（On/Emit/Count，按注册顺序调用）+ 测试
│  ├─ hooks/                  WordPress 风格 Action / Filter 钩子（优先级、并发安全）+ 测试
│  ├─ tools/bench/main.go     零依赖 HTTP 压测客户端
│  └─ example/blog/           mini 博客示例应用
│     ├─ main.go              webman.Main + setup(rt)：DI、中间件、事件、插件钩子过滤器
│     ├─ route/route.go       路由注册（分组、正则、命名路由、中间件、Fallback）
│     ├─ config/*.yaml        app/server/process/middleware/session/static/view/log/exception/plugins
│     ├─ app/controller/      SiteController、ArticleController、AuthController
│     ├─ app/middleware/      Auth（Bearer/X-Demo-Token/Session）、Timing
│     ├─ app/process/         heartbeat（定时进程）、echo（独立 TCP 服务）
│     ├─ app/service/         ArticleService（常驻内存仓库）
│     ├─ app/view/            home/index.html、article/show.html
│     ├─ plugin/demo/         最小示例插件
│     ├─ plugin/seo/          SEO 插件：meta/OG/canonical/JSON-LD 注入、301 重定向、404 noindex、sitemap.xml、robots.txt
│     ├─ plugin/cache/        页面缓存插件：TTL 缓存、ETag/304、X-Cache、cache.purge、后台清理/统计
│     ├─ plugin/forms/        自定义表单插件：校验、蜜罐、限流、提交记录查询
│     ├─ plugin/security/     安全插件：安全响应头、登录接口按 IP 限流
│     ├─ plugin/backup/       备份插件：backup.collect 快照生成/列表/下载/清理 + backup.restore 恢复
│     ├─ plugin/i18n/         多语言插件：语言协商（?lang=/Cookie/Accept-Language）、消息目录、/api/i18n
│     ├─ plugin/stats/        统计插件：请求量/状态码/路径/按天、爬虫识别、PV 上报、总览接口
│     ├─ plugin/search/       全文搜索插件：内存倒排索引（中英文分词）、BM25 打分、建议词、自动重建
│     ├─ plugin/storage/      对象存储与媒体库：local / S3 兼容驱动（SigV4）、上传/列表/读取/删除
│     ├─ plugin/users/        用户与权限：注册登录、Bearer Token、RBAC、TOTP 2FA、通用 OAuth2
│     ├─ plugin/ai/           AI 内容助手：OpenAI 兼容对话/摘要接口（密钥为空自动禁用）
│     ├─ plugin/admin/        管理后台：/admin 卡片式插件控制台 + 插件列表/启停/设置 API
│     ├─ plugin/internal/     插件测试辅助包（plugintest）
│     └─ public/static/       style.css（静态文件演示）
└─ rust/                      Rust 最小对照实现（仅用于量化比较）
   ├─ Cargo.toml / Cargo.lock
   └─ src/main.rs             axum 0.8：/api/ping、/api/hello/{name}、/api/articles(GET/POST)、/api/articles/{id}、CORS、404、Ctrl-C
```

---

## 3. 快速开始

环境：Go 1.27（实测 go1.27.2 / Windows 11 amd64）；Rust 对照需要 stable cargo/rustc（实测 1.100.0）。

### 3.1 运行 blog 示例应用

```powershell
cd D:\work\webmango\go\example\blog

go build -o blog.exe .
.\blog.exe start -d        # 后台启动：主进程 + HTTP worker + echo + heartbeat
.\blog.exe status          # 查看主进程与各 worker（PID/状态/代次/运行时长）
.\blog.exe route:list      # 列出全部已注册路由（含插件注册的路由）
.\blog.exe plugin:list     # 列出全部插件及启用/安装状态
.\blog.exe reload          # 平滑重载：滚动重启 worker，重新加载配置与代码
.\blog.exe stop            # 优雅停止
```

插件管理命令（写入 `runtime/plugins.json`，`reload`/`restart` 后生效）：

| 命令 | 说明 |
| --- | --- |
| `plugin:list` | 列出已注册插件：名称、版本、优先级、启用、已安装、标签、标题 |
| `plugin:enable <name>` / `plugin:disable <name>` | 启用 / 禁用插件（运行期状态优先于 `config/app.yaml` 的 `plugins` 白名单） |
| `plugin:install <name>` | 安装并启用插件：执行插件 `Install` 回调，记录版本与安装时间（失败自动回滚） |
| `plugin:uninstall <name>` | 卸载插件：执行插件 `Uninstall` 回调并移除状态记录 |
| `make:plugin <name>` | 生成插件骨架 `plugin/<name>/plugin.go` |

也可以直接在前台启动（`.\blog.exe start`），`start` 的参数：

| 参数 | 说明 |
| --- | --- |
| `-d` | 后台守护运行（内部以 `start -d` 拉起自身守护进程，日志写入 `runtime/logs/daemon.out`） |
| `-w` / `--no-watch` | 开启 / 关闭文件监控自动重载（轮询快照对比，默认跟随 `server.watch`） |
| `--workers N` | 覆盖 HTTP worker 数量 |
| `--listen ADDR` | 覆盖监听地址，例如 `http://0.0.0.0:8787` |
| `-f` / `--foreground` | `restart` 时前台重启 |

其他命令：`restart`、`route:list`、`plugin:*`、`make:controller <Name>`、`make:middleware <Name>`、`make:plugin <name>`、`version`、`help`。

环境变量：`WEBMANGO_LISTEN`、`WEBMANGO_WORKERS`、`WEBMANGO_CONFIG_DIR`、`WEBMANGO_RUNTIME_DIR`。

### 3.2 示例接口

启动后服务监听 `http://127.0.0.1:8787`（`config/server.yaml` 的 `listen`）。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/` | 视图渲染首页（`app/view/home/index.html`） |
| GET | `/api/ping` | 健康检查，返回 pid/worker_id/worker_count/go_version 等 |
| GET | `/api/hello/{name}` | 路由参数示例 |
| GET | `/api/articles?page=1&size=10` | 分页列表（常驻内存数据） |
| GET | `/api/articles/{id:\d+}` | 文章详情（数字约束） |
| GET | `/api/articles/{id:\d+}/view` | 控制器渲染 HTML 视图 |
| POST | `/api/articles` | 创建文章（`auth` + `Timing` 中间件；`Bind` 支持 JSON/表单；触发 `article.created` 事件） |
| DELETE | `/api/articles/{id:\d+}` | 删除文章（`auth` 中间件） |
| POST | `/api/login` | 登录（`admin` / `123456`），写入签名 Session Cookie |
| POST | `/api/logout` | 退出登录（`auth`） |
| GET | `/api/me` | 当前用户与会话（`auth`） |
| POST | `/api/upload` | 上传文件到 `runtime/uploads/`（`auth`，字段名 `file`） |
| GET | `/session/set?key=name&value=webmango` | Session 写入示例 |
| GET | `/session/get?key=name` | Session 读取示例 |
| GET | `/api/plugin` | 插件 `demo` 注册的路由 |
| GET | `/sitemap.xml` | 插件 `seo`：由 `seo.sitemap` 过滤器汇总的站点地图（主应用注册了文章页面） |
| GET | `/robots.txt` | 插件 `seo`：robots + Sitemap 地址 |
| GET | `/api/forms` | 插件 `forms`：已配置的表单定义（`contact`、`feedback`） |
| POST | `/api/forms/{form}` | 插件 `forms`：提交表单（JSON 或表单编码；必填/邮箱/长度/蜜罐/限流） |
| GET | `/api/forms/{form}/submissions` | 插件 `forms`：提交记录（`X-Admin-Token: demo-forms-token`） |
| GET | `/api/cache/stats` | 插件 `cache`：命中/未命中/清空统计（`X-Admin-Token: demo-cache-token`） |
| POST | `/api/cache/purge` | 插件 `cache`：清空页面缓存（`X-Admin-Token: demo-cache-token`） |
| POST | `/api/backup/snapshot` | 插件 `backup`：生成 JSON 备份快照（`X-Admin-Token: demo-backup-token`） |
| GET | `/api/backup` | 插件 `backup`：备份列表（同上令牌） |
| GET | `/api/backup/download/{name}` | 插件 `backup`：下载备份（同上令牌） |
| POST | `/api/backup/restore/{name}` | 插件 `backup`：恢复快照（触发 `backup.restore` 过滤器；主应用会导入文章并清缓存/重建搜索索引） |
| GET/POST | `/api/i18n/locales`、`/api/i18n/messages/{locale}`、`/api/i18n/translate?key=...&lang=...` | 插件 `i18n`：语言列表、语言包、翻译查询（响应带 `Content-Language`） |
| GET | `/api/search?q=...&limit=10`、`/api/search/suggest?q=...` | 插件 `search`：全文搜索与建议词（中英文分词、BM25、摘要） |
| POST/GET | `/api/search/reindex`、`/api/search/status` | 插件 `search`：重建索引/索引状态（`X-Admin-Token: demo-search-token`） |
| GET | `/api/stats/overview` | 插件 `stats`：请求量/状态码/路径/爬虫/唯一 IP/PV 总览（`X-Admin-Token: demo-stats-token`） |
| POST | `/api/stats/pageview` | 插件 `stats`：前台 PV 上报（`{"path":"/post/1","referrer":"..."}`，爬虫忽略） |
| POST | `/api/storage/upload` | 插件 `storage`：multipart 上传（字段 `file`，可选 `key`；`X-Admin-Token: demo-storage-token`） |
| GET | `/api/storage/files?prefix=` | 插件 `storage`：对象列表（同上令牌） |
| DELETE | `/api/storage/files/{key:*}` | 插件 `storage`：删除对象（同上令牌） |
| GET | `/storage/{key:*}` | 插件 `storage`：读取对象（local 或 S3 代理） |
| POST | `/api/users/register`、`/api/users/login`、`/api/users/logout` | 插件 `users`：注册 / 登录（返回 Bearer Token）/ 退出（Authorization: Bearer） |
| GET | `/api/users/me`、`/api/users`、`/api/users/rbac` | 插件 `users`：当前用户 / 用户列表（`users.manage`）/ 角色权限表 |
| POST | `/api/users/{id:\d+}/roles` | 插件 `users`：分配角色（`X-Admin-Token` 不适用，需管理员 Bearer Token；`{"roles":["editor"]}`） |
| POST | `/api/users/2fa/setup`、`/api/users/2fa/enable`、`/api/users/2fa/disable` | 插件 `users`：TOTP 两步验证设置/开启/关闭（需登录） |
| GET | `/api/users/oauth/{provider}`、`/api/users/oauth/{provider}/callback` | 插件 `users`：通用 OAuth2 授权跳转与回调（需在 `plugins.yaml` 配置提供方） |
| GET/POST | `/api/ai/status`、`/api/ai/chat`、`/api/ai/summarize` | 插件 `ai`：状态/对话/摘要（`X-Admin-Token: demo-ai-token`；示例未配置 `api_key`，调用返回 503） |
| GET | `/admin?token=...`、`/admin/plugins/{name}/toggle` | 插件 `admin`：卡片式插件控制台（`demo-admin-token`）与启停表单 |
| GET/POST/PUT | `/api/admin/overview`、`/api/admin/plugins`、`/api/admin/plugins/{name}/settings` | 插件 `admin`：总览/插件列表（设置脱敏）/修改设置（`X-Admin-Token: demo-admin-token`） |
| GET | `/ws` | WebSocket 回显（`{"msg":"hi"}` → `{"echo":"hi","pid":...}`） |
| GET | `/sse` | SSE 流式响应（每 200ms 一条 `data: tick N`，共 3 条） |
| GET | `/redirect` | 302 重定向到 `/` |
| GET | `/request` | 回显请求方法、URI、IP、查询/表单参数、Header、Body |
| GET | `/api/missing` | 返回 `*HTTPError`，框架统一渲染为 JSON 404 |
| GET | `/api/boom` | 故意 panic，验证 worker 不退出、返回 500 JSON |
| 任意 | 未命中路径 | Fallback：404 JSON `路由不存在: METHOD PATH` |

`auth` 中间件接受 `Authorization: Bearer demo-token`、`X-Demo-Token: demo-token` 或已登录 Session。

```powershell
# 基础接口
curl.exe http://127.0.0.1:8787/api/ping
curl.exe http://127.0.0.1:8787/api/hello/world
curl.exe "http://127.0.0.1:8787/api/articles?page=1&size=2"
curl.exe http://127.0.0.1:8787/api/articles/3

# 创建文章（JSON 请求体；用文件避免 PowerShell 管道编码问题）
[IO.File]::WriteAllText("$env:TEMP\article.json", '{"title":"hello","summary":"s","content":"c"}', (New-Object System.Text.UTF8Encoding($false)))
curl.exe -X POST -H "Content-Type: application/json" -H "Authorization: Bearer demo-token" --data-binary "@$env:TEMP\article.json" http://127.0.0.1:8787/api/articles

# Session 登录后访问 /api/me（同样用文件传 JSON 请求体）
[IO.File]::WriteAllText("$env:TEMP\login.json", '{"username":"admin","password":"123456"}', (New-Object System.Text.UTF8Encoding($false)))
curl.exe -c cookies.txt -X POST -H "Content-Type: application/json" --data-binary "@$env:TEMP\login.json" http://127.0.0.1:8787/api/login
curl.exe -b cookies.txt http://127.0.0.1:8787/api/me
```

统一 JSON 响应格式：成功 `{"code":0,"message":"ok","data":...}`；错误 `{"code":<HTTP 状态码>,"message":"...","data":null}`（`/api` 前缀或 `Accept: application/json` 走 JSON，其余走 HTML 错误页，由 `config/exception.yaml` 控制）。

```powershell
# 插件体验
curl.exe -i http://127.0.0.1:8787/                       # 第 1 次 X-Cache: MISS，第 2 次 HIT；HTML 已注入 SEO meta
curl.exe http://127.0.0.1:8787/sitemap.xml               # SEO 插件：站点地图
curl.exe http://127.0.0.1:8787/robots.txt                # SEO 插件：robots.txt
curl.exe -X POST -H "Content-Type: application/json" --data-binary "@$env:TEMP\form.json" http://127.0.0.1:8787/api/forms/contact
curl.exe -H "X-Admin-Token: demo-forms-token" http://127.0.0.1:8787/api/forms/contact/submissions
curl.exe -H "X-Admin-Token: demo-cache-token" http://127.0.0.1:8787/api/cache/stats
# 创建/删除文章会触发 cache.purge 动作（DoAction），页面缓存随之失效
curl.exe -X POST -H "X-Admin-Token: demo-backup-token" http://127.0.0.1:8787/api/backup/snapshot
```

### 3.3 插件与钩子

插件是独立 Go 包（`example/blog/plugin/<name>/`），通过 `init()` 调用 `webman.RegisterPlugin` 注册清单与生命周期回调；`config/app.yaml` 的 `plugins` 白名单或 `plugin:*` 命令控制启用。设置优先级：插件 `Defaults` < `config/plugins.yaml`（`<插件名>: <键>: <值>`）< `runtime/plugins.json` 的运行期覆盖。

- **生命周期**：注册 →（启用时）`Init` 注册路由/全局中间件/钩子/服务 → `Install` / `Uninstall`（CLI 安装/卸载时执行）→ worker 退出；状态持久化在 `runtime/plugins.json`。
- **依赖与顺序**：`Priority` 升序加载（默认 10，越小越靠外）；`Requires` 中插件未启用时启动失败并报错。
- **钩子**（`webman.Hooks()`）：`AddAction/DoAction` 与 `AddFilter/ApplyFilters`，按 `priority` 升序执行，相同优先级按注册顺序；返回 ID 可 `RemoveAction/RemoveFilter`。
- **已实现扩展点**：`seo.meta`、`seo.schema`、`seo.head`、`seo.sitemap`、`seo.sitemap.generated`、`cache.purge`、`form.submitted`、`security.rate_limited`、`backup.collect`、`backup.restore`、`backup.created`、`backup.restored`、`user.registered`、`user.login`、`user.oauth`、`search.documents`、`search.reindex`。
- **插件合并映射**（把各生态代表插件的功能合并为单一插件):
  - `seo` ← Yoast SEO / Rank Math / AIOSEO + Redirection + Halo plugin-sitemap + Spatie sitemap
  - `cache` ← LiteSpeed Cache / WP Super Cache / WP-Optimize + Halo plugin-cdn-cache
  - `forms` ← Contact Form 7 / WPForms / Akismet + YznCMS 自定义表单
  - `security` ← Wordfence / Really Simple Security / Limit Login Attempts
  - `backup` ← UpdraftPlus / All-in-One WP Migration / Duplicator + Spatie laravel-backup
  - `storage` ← ThinkCMF 阿里云 OSS + YznCMS 七牛/OSS/COS + Halo alioss/s3 + Spatie medialibrary + Intervention Image
  - `search` ← Laravel Scout + WP 站内搜索 + YznCMS Xunsearch/Meilisearch
  - `stats` ← Site Kit / MonsterInsights + Halo umami + YznCMS 蜘蛛统计/百度统计
  - `users` ← webman 用户模块 + Sanctum + Spatie Permission + Socialite + Two Factor + YznCMS 第三方登录/2FA
  - `i18n` ← Polylang + Spatie translatable + DoraCMS i18n + YznCMS 多语言
  - `ai` ← webman AI 助手 + YznCMS AI 摘要/创作 + DoraCMS AI 内容发布 + WP 7.0 AI Client
  - `admin` ← webman pluginStore + Halo 插件管理 + MCMS MStore + Filament / webman-admin
  - `demo` 最小示例插件。

生态调研、合并映射、设计说明与完整用法（各插件端点、设置、钩子清单）见 [`docs/PLUGINS.md`](docs/PLUGINS.md)。

### 3.4 配置（`example/blog/config/*.yaml`，对应 webman 的 `config/*.php`）

| 文件 | 作用 | 主要字段 |
| --- | --- | --- |
| `app.yaml` | 应用信息 | `name`、`debug`、`runtime_path`、`plugins`（启用的插件名列表） |
| `server.yaml` | HTTP 服务 | `listen`、`count`、`reuse_port`、`graceful_timeout`、`watch`/`watch_interval_ms`、`read_header_timeout`、`idle_timeout`、`body_limit` |
| `middleware.yaml` | 全局中间件（洋葱顺序） | `global: [cors, access_log, static]` |
| `process.yaml` | 自定义进程 | 进程名 → `handler`、`count`、`reloadable`、`enable`、`listen`、自定义参数（如 `interval`） |
| `session.yaml` | Session | `driver: file`、`path`、`cookie`、`lifetime`、`http_only`、`same_site`、`secret`（支持 `${ENV:default}`） |
| `static.yaml` | 静态文件 | `enable`、`prefix`、`dir`、`max_age`、`not_exists` |
| `view.yaml` | 模板视图 | `dir`、`ext`、`cache` |
| `log.yaml` | 日志 | `level`、`dir`、`file`、`console`、`skip_prefixes`（访问日志跳过前缀） |
| `exception.yaml` | 异常渲染 | `json_prefixes`、`title` |
| `plugins.yaml` | 插件设置（可选） | `<插件名>: <设置项>`；示例含 13 个插件的设置与演示令牌/演示账号（仅本地示例，生产用 `${ENV:...}` 或运行期覆盖） |

配置支持 `${ENV:default}` 环境变量展开；`Config.Reload()` 与 `reload` 命令会重新读取。插件运行期状态单独保存在 `runtime/plugins.json`（`plugin:*` 命令维护）。

### 3.5 运行 Rust 对照实现

```powershell
cd D:\work\webmango\rust
cargo build --release --offline
$env:WEBMANGO_RUST_LISTEN = "127.0.0.1:8788"   # 可选，默认即 8788
.\target\release\webmango-rust.exe
```

依赖镜像已配为 `mirrors.bfsu.edu.cn`（用户级 `~/.cargo/config.toml`）；依赖已缓存，使用 `--offline` 可避免网络阻塞（如网络可用也可去掉 `--offline`）。

### 3.6 压测工具

```powershell
cd D:\work\webmango\go
go build -o tools\bench\bench.exe .\tools\bench

# 用法：-url 目标 -c 并发连接数 -d 持续时长 -warmup 预热时长 [-method GET]
.\tools\bench\bench.exe -url http://127.0.0.1:8787/api/hello/world -c 100 -d 8s -warmup 2s
```

输出示例：

```
url=http://127.0.0.1:8787/api/hello/world method=GET c=100 d=8s elapsed=8.004s
requests=406225 ok=406225 non2xx=0 errors=0 rps=50756
latency_ms avg=1.960 p50=1.001 p90=5.000 p95=6.836 p99=10.000 max=31.000
```

---

## 4. 写一个最小 webmango 应用

```go
package main

import "github.com/momochong0/webmango/go/webman"

func main() {
	webman.Main(webman.Options{
		Name:     "hello",
		Version:  "1.0.0",
		BasePath: ".", // 约定含 config/ route/ app/ public/ runtime/
		Setup: func(rt *webman.Runtime) error {
			// worker 启动时执行：注册容器服务、中间件别名、事件监听等
			webman.RegisterMiddleware("auth", func(next webman.Handler) webman.Handler {
				return func(c *webman.Context) error {
					if c.Header("X-Token") != "secret" {
						return webman.Unauthorized("未授权")
					}
					return next(c)
				}
			})
			return nil
		},
		Routes: func(r *webman.Router) {
			r.GET("/ping", func(c *webman.Context) error {
				return c.JSON(200, webman.M{"code": 0, "message": "pong"})
			})
			r.Group("/api", func(api *webman.Group) {
				api.GET("/users/{id:\\d+}", func(c *webman.Context) error {
					return c.JSON(200, webman.M{"id": c.Param("id")})
				}).Name("user.show")
				api.POST("/users", func(c *webman.Context) error {
					var req struct {
						Name string `json:"name" form:"name"`
					}
					if err := c.Bind(&req); err != nil {
						return err
					}
					return c.JSON(201, webman.M{"name": req.Name})
				}, webman.MustMiddleware("auth"))
			})
			r.Fallback(func(c *webman.Context) error {
				return webman.NotFound("路由不存在: " + c.Method() + " " + c.Path())
			})
		},
	})
}
```

`config/server.yaml` 最小示例：

```yaml
listen: http://0.0.0.0:8787
count: 4
reuse_port: true
```

---

## 5. webman 特性对照

| webman 能力 | webmango（Go）实现 | 说明 / 与 webman 的差异 |
| --- | --- | --- |
| 常驻内存、避免重复初始化 | worker 进程常驻，`Setup` 每 worker 执行一次，服务/路由/DI 单例驻留内存 | 与 webman 一致；状态天然按 worker 进程隔离 |
| 多 worker 进程 | Linux/Unix：`count` 个 HTTP worker 进程 + `SO_REUSEPORT`；Windows：单 HTTP worker 进程内多 Accept 循环 | Windows 无 `SO_REUSEPORT`，`status` 中只有 `http 0`；`worker_count` 仍反映配置值 |
| 主进程守护 / 崩溃自愈 | `master.go`：supervisor 拉起 worker、异常退出后按策略重启并计数（`异常自愈重启`） | 对应 webman 的 master + Worker 进程管理 |
| 进程管理 CLI | `cli.go`：`start [-d]`、`stop`、`restart`、`reload`、`status`、`route:list`、`plugin:list/enable/disable/install/uninstall`、`make:controller/middleware/plugin` | `reload` 滚动重启 worker：SO_REUSEPORT 平台先起新再停旧（零停机），Windows 依次重启；插件状态写入 `runtime/plugins.json` |
| 控制面 | 主进程监听 `127.0.0.1` 随机端口 + token；`runtime/webmango.ctl.json`、`runtime/webmango.pid` | 仅本机可访问；worker 心跳失联会自行退出 |
| 文件监控热重载 | `server.watch: true` 或 `start -w`：轮询快照对比，变更后触发 reload | 轮询而非 inotify/ReadDirectoryChangesW，跨平台但粒度约 `watch_interval_ms` |
| 路由 | `Router`：GET/POST/PUT/DELETE/PATCH/OPTIONS/Any、`Group` 前缀与组中间件、`{name}`/`{id:\d+}` 正则约束、`.Name()` + `Router.URL()`、路由级中间件、`Fallback` | 编译时合并全局中间件为最外层链；不同于 webman 的 `config/route.php` 数组，路由在 Go 代码中声明 |
| 控制器 | 普通 Go 方法 `func(c *webman.Context) error` | 支持 `make:controller` 生成骨架 |
| 中间件（洋葱模型） | `Middleware func(next Handler) Handler`；全局（`middleware.yaml`）+ 路由级 + 组级；内置 CORS、Static、AccessLog、BodyLimit、Recover | CORS 在 `next(c)` 前写响应头；全局链在 `Router.Compile()` 纳入每条路由最外层 |
| 全局函数/助手 | `webman.Cfg()`、`webman.Resolve[T]()` / `MustResolve[T]()`、`webman.M`、`webman.NotFound/BadRequest/Unauthorized/InternalError/...` | 对应 `config()`、`view()`、`json()` 等助手 |
| 请求/响应 | `Context`：参数/查询/表单/Header/Cookie/Body/Bind/BindJSON/BindQuery/UploadFile/ClientIP、JSON/String/HTML/XML/Blob/NoContent/Redirect/File/Download/View/Stream（SSE 示例基于 Stream） | 响应先缓冲，由框架统一 flush，便于中间件观察 |
| 异常处理 | `webman.Recover` 最外层 recover；`*HTTPError` 与普通 error 统一渲染（JSON 或 HTML 错误页，`debug` 输出堆栈） | worker 不因单请求 panic 退出 |
| 依赖注入 | `container.go`：`Bind`/`Instance`/`Get`/`Make`/`Invoke`，泛型 `Bind[T]`/`Set[T]`/`Resolve[T]`/`MustResolve[T]`/`Make[T]`；`make` 自动按构造函数参数类型解析 | 对应 webman 基于 PHP-DI 的容器 |
| 事件 | `event` 包：`On` / `Emit` / `Count`，进程内同步事件总线，按注册顺序调用，并发安全 | 示例：`article.created` |
| 钩子（扩展点） | `hooks` 包（`App.Hooks()`）：`AddAction/DoAction`、`AddFilter/ApplyFilters`、`RemoveAction/RemoveFilter`；按 `priority` 升序、同优先级按注册顺序，每 App 独立 | 借鉴 WordPress；示例：`seo.meta`、`seo.sitemap`、`cache.purge`、`backup.collect` 等 |
| Session | `file`（`runtime/session`）/ `memory` 驱动、自定义 Cookie、`lifetime`/`http_only`/`same_site`、HMAC-SHA256 签名（`secret`，支持 `${ENV:default}`） | 对应 webman `session` + 签名 Cookie；未实现 redis 等其他 driver |
| 视图 | `view.go`：`html/template`，`dir`/`ext`/`cache`，`webman.M` 数据，自动转义 | 对应 webman 的 `view()`；模板语法为 Go `html/template` 而非 PHP/Blade |
| 静态文件 | `static` 中间件：`prefix`/`dir`/`max_age`/`not_exists`，支持 `Cache-Control` | 示例跳过 `/static` 的访问日志 |
| 日志 | `logger.go`：级别、控制台/文件、按天文件名（`{date}`）、`access_log` 中间件、`skip_prefixes` | 对应 `Log::info()` 与访问日志 |
| 自定义进程 | `RegisterProcess(name, factory)` + `config/process.yaml`；`WorkerHandle` 提供 `ServeHTTP`/`ServeTCP`/`ServeWS`/`Addr`；`reloadable` 控制 reload 时是否重启 | 示例：`heartbeat` 定时进程、`echo` TCP 服务（`tcp://127.0.0.1:9101`） |
| 应用插件 | `webman.RegisterPlugin(&webman.Plugin{...})`（通常 `init()` 注册）：清单（名称/版本/作者/标签/优先级/依赖/默认设置）、生命周期（`Init`/`Install`/`Uninstall`）、状态持久化 `runtime/plugins.json`、设置三级合并（Defaults < `config/plugins.yaml` < 运行期）、插件 CLI 管理 | 对应 webman `plugin/` 应用插件 + Halo 清单/设置 + WordPress 生命周期；示例 13 个插件覆盖 SEO/缓存/表单/安全/备份/多语言/统计/搜索/对象存储/用户权限/AI/管理后台 |
| 内置示例插件（生态能力合并） | `seo`、`cache`、`forms`、`security`、`backup`、`i18n`、`stats`、`search`、`storage`、`users`、`ai`、`admin`、`demo` | 把 WordPress/Laravel/webman/Halo/YznCMS 等代表插件的常用能力合并为单一插件，详见 [`docs/PLUGINS.md`](docs/PLUGINS.md) |
| 中间件内置补充（插件） | 安全响应头 + IP 限流（`security`）、页面缓存 + ETag/304（`cache`）、SEO head 注入/重定向/noindex（`seo`）、语言协商（`i18n`）、请求统计（`stats`） | 均通过插件 `Router.Use` 纳入全局中间件链 |
| WebSocket | `Context.Hijack()` 返回 `*WSConn`，RFC 6455 握手与帧编解码，文本/二进制/ping-pong/close | 示例 `/ws` 回显 |
| 流式响应 | `Context.Stream()`，示例 `/sse` | 适用于 SSE/大响应 |
| 文件上传 | `Context.UploadFile(name)` + `SaveUploadedFile` | 示例保存到 `runtime/uploads/` |
| 测试 | `go test ./...`：路由、中间件、绑定、容器、配置、会话、视图、错误、日志、事件、钩子、插件生命周期/依赖/CLI、WebSocket、应用集成，以及 12 个带测试的示例插件包（admin/ai/backup/cache/forms/i18n/search/security/seo/stats/storage/users） | Windows 无 gcc 时 `-race` 不可用 |

---

## 6. 设计说明

### 6.1 进程模型

```
master（supervisor）
├─ 控制面：127.0.0.1 随机端口 + token（runtime/webmango.ctl.json、runtime/webmango.pid）
├─ HTTP worker（Windows 1 个进程多 Accept 循环；Unix count 个进程共享端口）
├─ 自定义进程，如 process:echo、process:heartbeat
└─ 定时读取 worker 心跳；异常退出自动重启；reload 时滚动替换 worker
```

- worker 以 `__worker` 内部角色启动，环境变量携带角色、编号、代次、控制地址与 token。
- 每个 worker 维护心跳文件/心跳上报；master 失联或停止时 worker 自行退出，避免孤儿进程。
- `start` 会等待首个 worker 就绪，启动失败则整体退出并打印原因。
- `reload`：读取新配置/重新编译路由并启动新代次 worker；在 `SO_REUSEPORT` 平台上先起新再停旧（零停机），Windows 上依次重启；`reloadable: false` 的自定义进程保持不变。

### 6.2 中间件与路由编译

- `Router.Compile()` 把全局中间件（`middleware.yaml` 的 `global`）作为每条路由链的最外层，再套组中间件、路由中间件，最后是 handler，形成标准洋葱模型。
- `CORS` 在 `next(c)` **之前**写入响应头，保证预检与错误响应也带 CORS 头。
- `Fallback` 同样经过全局中间件链。

### 6.3 平台差异

| 能力 | Unix/Linux | Windows |
| --- | --- | --- |
| HTTP 多 worker 进程 | `SO_REUSEPORT`，`count` 个进程 | 单 HTTP worker 进程 + 多 Accept 循环（Go 运行时并发调度） |
| 平滑 reload 零停机 | 支持（先起新后停旧） | 滚动重启，有短暂中断 |
| 文件监控 | 轮询快照 | 轮询快照 |
| 信号 | SIGTERM/SIGINT/SIGUSR1 等 | 控制面 RPC + 控制台事件 |
| `-race` | 可用（需 cgo/gcc） | 本机未安装 gcc 不可用 |

### 6.4 插件机制与钩子

- **加载**：`buildApp` 在 `Setup` 之后、应用路由注册之前调用 `loadPlugins`，因此插件路由先注册、插件全局中间件（`Router.Use`）位于配置全局中间件之内、`Router.Compile()` 之前。
- **启用判定**：`runtime/plugins.json` 中存在记录 → 以记录的 `enabled` 为准；否则若配置了 `app.plugins` 白名单 → 按白名单（支持 `*`）；否则全部启用。依赖缺失直接启动失败（fail fast）。
- **设置合并**：`Defaults` → `config/plugins.yaml` 的 `plugins.<name>.*` → `runtime/plugins.json` 的 `settings`；读取时会深拷贝，插件间互不污染。
- **状态写入**：`plugin:enable/disable/install/uninstall` 原子写 `runtime/plugins.json`；`install/uninstall` 在临时启用状态下构建应用执行回调，失败回滚状态。worker 已加载的插件不会热切换，需 `reload`/`restart`。
- **钩子**：`hooks.Hooks` 独立于既有 `event` 事件总线——事件用于通知（无返回值），Filter 用于加工数据（有返回值）；两者可同时使用（如 `forms` 同时触发动作与事件）。
- **插件后台接口**：统一用 `webman.AdminTokenValid(c, token)`（`X-Admin-Token` 或 `Authorization: Bearer`，常量时间比较）；未配置令牌时后台接口默认禁用。
- 详细设计、生态调研数据与插件用法见 [`docs/PLUGINS.md`](docs/PLUGINS.md)。

### 6.5 已知限制

- Windows 下实际只有 1 个 HTTP worker 进程，`server.count` 在该平台不会产生多个监听进程；这是 Go 标准库/操作系统 `SO_REUSEPORT` 语义差异导致的平台降级，Linux 上未在本机实测多进程吞吐。
- 文件监控为轮询实现，不是内核事件通知。
- Session 实现 `file` 与 `memory` 驱动；未实现 redis/database 等驱动。
- 视图使用 Go `html/template` 语法，不兼容 PHP 模板。
- `-race` 因 Windows 环境无 gcc 未执行；`go vet` 与全部单元测试通过。
- 无 ORM/数据库层：示例使用常驻内存数据，框架本身不绑定 ORM。
- 插件为编译期静态注册（Go 包 + `init()`），不支持运行时下载安装第三方二进制；插件状态存于 `runtime/plugins.json`、设置存于 YAML/JSON 文件，没有数据库设置表；`admin` 插件提供文件状态驱动的卡片式控制台与 API（修改后需 reload 生效），未实现真正的市场下载/在线安装。
- 示例插件的内存数据（表单提交、缓存、统计计数、限流窗口、搜索索引、用户/Token）按 worker 进程隔离，多 worker 部署时各自独立；用户模块为内存存储（无数据库持久化），OAuth 回调直接返回 JSON（便于 API 调试，未做浏览器重定向）。
- `storage` 的 S3 驱动（SigV4）与 `ai`、OAuth 的外部请求均通过本地假服务（httptest）验证，未连接真实云厂商账号实测；`ai` 示例默认未配置 `api_key`，接口返回 503。
- 示例配置中的演示令牌/演示账号（`demo-*-token`、`admin@example.com / demo-admin-pass`）仅用于本地演示；生产环境必须通过 `${ENV:...}` 或运行期设置替换。
- 本仓库是框架原型与语言选型评估，不是生产级发布版本（无版本化 API 承诺）。

---

## 7. 测试与验证

```powershell
cd D:\work\webmango\go
go test ./... -count=1      # 全部通过（含 app/config/container/view/session/router/websocket/event/hooks/plugin 及示例插件）
go vet ./...                # 通过
go build ./...              # 通过
gofmt -l .                  # 无输出
```

测试覆盖点：路由匹配/参数/正则/中间件链/命名 URL、配置加载与 ENV 展开/重载、DI 容器绑定与类型校验、Session 签名与读写、视图转义、错误渲染、日志文件、事件注册与触发、钩子优先级/过滤链/移除/并发、插件状态持久化/设置优先级/依赖校验/CLI 启用禁用安装卸载回滚、WebSocket 帧协议、应用集成；示例插件覆盖：SEO 注入/sitemap/robots/重定向/JSON-LD/404 noindex、缓存命中/未命中/purge/TTL/淘汰/ETag 304、表单校验/蜜罐/限流/后台查询、安全头/限流、备份生成/列表/下载/保留清理/恢复/过滤器回滚、多语言协商与语言包、统计与爬虫识别/PV 上报、搜索中英文分词/排序/摘要/前缀/事件重建、存储 local 上传/读取/列表/删除与 S3 兼容协议（SigV4、ListObjectsV2、代理读取、public_base_url）、用户注册登录/RBAC/2FA（RFC 6238 向量）/通用 OAuth2（假 IdP）、AI（假 OpenAI 服务、上游错误、未配置禁用）、管理后台 HTML/API/脱敏/启停/设置。

Rust 对照：

```powershell
cd D:\work\webmango\rust
cargo build --release --offline   # 通过，无警告
```

---

## 8. Go vs Rust 对比（摘要）

详细报告（方法、原始数据、统计口径、局限）见 [`docs/COMPARISON.md`](docs/COMPARISON.md)；原始输出见 `bench_results_clean.txt`、`bench_medians_raw.txt`、`bench_results.txt`（更早一轮复测）、`build_metrics.txt`。

测试环境：Windows 11 / Intel i5-13490F（10C16T）/ 16GB，回环 `127.0.0.1`，同一台机器共享后台负载（存在 `vmmem`、`opencode-cli` 等进程占用 CPU），压测客户端为 `go/tools/bench`（keep-alive、固定并发 c、丢弃响应体）。

**代表性结果（c=100、d=8s、warmup=2s，单轮）：**

| 接口 | Go rps | Go 平均延迟 | Go P99 | Rust rps | Rust 平均延迟 | Rust P99 | Rust / Go |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `/api/ping` | 24,186 | 4.115 ms | 25.684 ms | 65,613 | 1.513 ms | 8.332 ms | 2.71x |
| `/api/hello/world` | 50,756 | 1.960 ms | 10.000 ms | 66,950 | 1.481 ms | 10.701 ms | 1.32x |
| `/api/articles?page=1&size=10` | 21,681 | 4.595 ms | 24.613 ms | 53,816 | 1.847 ms | 8.158 ms | 2.48x |

**三轮交替中位数（c=64、d=3s、warmup=1s，第 1/3 轮 Go→Rust，第 2 轮 Rust→Go，原始数据见 `bench_medians_raw.txt`）：**

| 接口 | Go 中位数 rps（三轮） | Rust 中位数 rps（三轮） | Rust / Go | Go 中位 avg / P99 | Rust 中位 avg / P99 |
| --- | ---: | ---: | ---: | ---: | ---: |
| `/api/ping` | 47,223（56,550 / 41,679 / 47,223） | 79,570（80,445 / 76,209 / 79,570） | 1.69x | 1.346 / 6.001 ms | 0.794 / 3.372 ms |
| `/api/hello/world` | 61,657（61,657 / 59,971 / 71,147） | 85,771（89,884 / 83,822 / 85,771） | 1.39x | 1.026 / 5.000 ms | 0.737 / 3.000 ms |
| `/api/articles?page=1&size=10` | 42,898（40,230 / 43,177 / 42,898） | 58,662（60,193 / 50,269 / 58,662） | 1.37x | 1.482 / 6.139 ms | 1.080 / 4.005 ms |

- 全部请求 0 错误、0 非 2xx。
- 内存：c=100 单轮 Go HTTP worker RSS 24.4 ~ 25.0 MB、Rust 7.4 ~ 7.5 MB；三轮期间 Go 25.0 ~ 26.2 MB、Rust 6.8 ~ 7.2 MB；更早观测到 Go 最高约 28 MB。
- 波动：共享主机后台负载使同一路径不同轮次相差可达 2~3 倍（例如 Go hello 在 c=100 的两轮中分别为 50,756 与 27,034 rps），因此以两组结果的方向与中位数为主，不要把单次峰值当作绝对排名。
- 说明：Go 与 Rust 的 `ping` 响应字段/大小不同（Go 返回 RFC3339Nano 时间、`go_version` 等；Rust 返回 unix 秒、`runtime: "rust"`），`articles` 的 `created_at` 格式也不同，因此这是**端到端应用级对比**，不是纯 HTTP 内核 microbench；Go 版为完整框架 + 博客示例（Windows 下仅 1 个 HTTP worker 进程），Rust 版为单进程最小对照，因此绝对值仅用于量级判断。
- 编译/成本：Go 干净构建 8.83 ~ 12.94 s、增量 0.14 s、二进制 15.9 MB、直接依赖 2 个；Rust 干净 release 14.43 ~ 23.36 s、增量 1.94 ~ 2.89 s、二进制 1.46 MB、`Cargo.lock` 53 个包、源码 190 行（仅 5 个接口）。Go 框架 5386 行（另 2721 行测试、约 760 行示例）。
- 结论：Rust 在吞吐（中位数约 1.4x ~ 1.7x，单轮最高约 2.7x）与常驻内存（约 1/4 ~ 1/3）上占优；Go 在**功能完整度、开发效率、编译迭代速度、依赖规模、团队与生态**上全面占优，更贴合 webman 的工程模型，因此主框架选 Go，Rust 作为可选的高性能扩展语言。

---

## 9. 复现基准

```powershell
# 1) 构建并启动 Go 示例
cd D:\work\webmango\go\example\blog
go build -o blog.exe .
.\blog.exe start -d
.\blog.exe status

# 2) 构建并启动 Rust 对照
cd D:\work\webmango\rust
cargo build --release --offline
Start-Process .\target\release\webmango-rust.exe

# 3) 构建压测客户端
cd D:\work\webmango\go
go build -o tools\bench\bench.exe .\tools\bench

# 4) 对每个接口分别压测（交替运行以减少顺序偏差）
foreach ($path in @("/api/ping", "/api/hello/world", "/api/articles?page=1&size=10")) {
  .\tools\bench\bench.exe -url "http://127.0.0.1:8787$path" -c 100 -d 8s -warmup 2s
  .\tools\bench\bench.exe -url "http://127.0.0.1:8788$path" -c 100 -d 8s -warmup 2s
}

# 5) 清理
cd D:\work\webmango\go\example\blog
.\blog.exe stop
Get-Process webmango-rust -ErrorAction SilentlyContinue | Stop-Process -Force
```

> 基准时请确保没有其他压测/构建任务并行运行；`example/blog/config/log.yaml` 的 `skip_prefixes` 已跳过 `/static`、`/api/ping`、`/api/hello`、`/api/articles`，避免访问日志磁盘 IO 干扰。
