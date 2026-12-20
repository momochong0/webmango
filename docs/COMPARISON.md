# Go vs Rust：webman 风格框架实现语言对比报告

> 本报告基于同一台机器上的实测数据、两个真实可运行实现（Go 完整版与 Rust 最小对照版）以及构建/依赖/代码规模统计，回答一个问题：**参照 webman 写一个常驻内存多进程 Web 框架，用 Go 还是 Rust 更合适？**

## 0. 结论（TL;DR）

**主框架选 Go。**

| 判断维度 | 胜出方 | 说明 |
| --- | --- | --- |
| 与 webman 模型贴合度 | **Go** | goroutine + 多进程 supervisor + 标准库 HTTP，直接复刻 webman 的常驻内存 worker 模型 |
| 同等功能下的开发成本 | **Go** | Go 用 5,386 行框架 + 约 760 行示例就覆盖 21 条路由与全部核心特性；Rust 仅 190 行最小对照就需要 53 个依赖包 |
| 编译/迭代速度 | **Go** | 干净构建 8.8–12.9s、增量 0.14s；Rust 干净 release 14.4–23.1s、增量 1.9–2.9s |
| 依赖与供应链 | **Go** | 直接依赖 2 个、总模块 4 个；Rust 对照 53 个包 |
| 原始 HTTP 吞吐 | **Rust** | c=64 三轮中位数：Rust 为 Go 的 1.37–1.69 倍；c=100 单轮：1.32–2.71 倍（受波动影响） |
| 常驻内存 | **Rust** | 约 7 MB vs Go 约 25–28 MB（Go 完整框架、Rust 最小对照） |
| 二进制体积 | **Rust** | 1.46 MB vs 15.9 MB（但 Go 二进制包含完整框架与示例） |
| 内存安全与并发正确性 | **Rust**（编译期保证） | Go 用 race/测试/代码评审保证，`-race` 在本机因无 gcc 不可用 |
| 生态、人才与可维护性 | **Go** | Web 后端/运维/云原生生态成熟，上手与交接成本低 |
| 超高性能/低内存场景 | **Rust** | 适合作为核心热点模块或独立数据面服务，而非整个业务框架 |

一句话：**Rust 赢在运行时的“极限指标”，Go 赢在工程上的“总成本”。** webman 的核心价值是「用常驻内存换开发效率与功能密度」，这与 Go 的优势高度一致。

---

## 1. 对比对象与实现范围

### 1.1 Go 实现：`go/`（module `webmango`）

- 版本：go1.27.2，`go.mod` 声明 `go 1.27`；直接依赖 `gopkg.in/yaml.v3 v3.0.1`、`golang.org/x/sys v0.13.0`（用于 Unix `SO_REUSEPORT`），`go list -m all` 共 4 个模块（含 `gopkg.in/check.v1` 间接测试依赖）。
- 框架内核 `webman/`：5,386 行（非测试）。
- 能力：路由（树形匹配、分组、参数/正则、命名、Fallback）、中间件（洋葱模型，全局/分组/路由级，内置 CORS/Static/AccessLog/BodyLimit/Recover）、Context（绑定、上传、JSON/HTML/XML/Stream/SSE、Hijack）、DI 容器、同步事件分发器（On/Emit/Count）、`file`/`memory` Session + HMAC 签名、html/template 视图、日志（按日切分、访问日志）、WebSocket（RFC 6455）、自定义进程、插件、配置（YAML + `${ENV:default}` + 热重载）、CLI（start/stop/restart/reload/status/route:list/make:*）、主从进程模型（supervisor + `__worker` 子进程 + 心跳 + 控制端口 + 自愈 + 滚动重载 + 文件监控轮询）。
- 示例 `example/blog/`：21 条路由、3 个控制器、2 个业务中间件、2 个自定义进程、1 个插件、常驻内存文章服务（25 篇种子文章）、HTML 视图首页与文章页、静态 CSS。
- 测试：2,721 行，覆盖 router/app/config/container/bind/errors/logger/view/session/websocket/event 等，`go test ./... -count=1` 全部通过，`go vet ./...` 通过，`gofmt` 干净。
- **平台注意**：Windows 不支持 `SO_REUSEPORT`，`listen_windows.go` 退化为单个 HTTP worker 进程 + N 个 Accept 循环（`status` 中只显示 `http 0`）；Linux/Unix 使用 `listen_unix.go` 的 `SO_REUSEPORT` 启动 `server.count` 个 HTTP worker 进程并支持零停机 reload（代码通过 `GOOS=linux go vet`，但本次未在 Linux 上实测吞吐）。

### 1.2 Rust 实现：`rust/`（`webmango-rust`）

- 工具链：cargo/rustc 1.100.0；`axum 0.8.9`、`tokio 1.54.2`、`serde 1.0.230`、`serde_json 1.0.157`；`Cargo.lock` 共 **53** 个包。
- 代码：`src/main.rs` **190 行**（`wc`/PowerShell 统计口径见 `build_metrics.txt`）。
- 能力（与 Go 同名的 JSON 接口）：
  - `GET /api/ping`：返回 hostname/pid/runtime=rust/time(Unix 秒)/worker_count=1/worker_id=0。
  - `GET /api/hello/{name}`。
  - `GET /api/articles?page=&size=`：内存 `RwLock<Vec<Article>>`，最新在前，25 篇种子数据。
  - `GET /api/articles/{id}`：404 返回 JSON 错误。
  - `POST /api/articles`：serde 反序列化、`title` 校验、201 Created。
  - 全局 CORS 响应头（`access-control-allow-origin: *`、`vary: Origin`）、JSON 404 fallback、Ctrl-C 优雅退出、`WEBMANGO_RUST_LISTEN` 环境变量（默认 `127.0.0.1:8788`）。
- **刻意未实现**（Go 版均有）：主从多进程、插件、DI、事件、Session、视图、静态文件、WebSocket、自定义进程、重载/热更新、CLI、访问日志等。这正是语言/生态开发成本差异的一部分。

### 1.3 基准口径与公平性说明

- 环境：Windows 11，Intel i5-13490F（10C/16T），16GB 内存，回环 `127.0.0.1`，共享桌面环境（同时运行 `vmmem`、`opencode-cli`、`WorkBuddy`、`Trae` 等后台进程，压测期间观测到 CPU 占用约 30% 且波动）。
- 压测工具：`go/tools/bench/main.go`（纯标准库、固定并发 keep-alive 连接、丢弃响应体、纳秒延迟直方图，分别统计 errors 与非 2xx）。
- Go 服务：`example/blog` 以 `start -d` 运行（Windows 单 HTTP worker 进程，`count: 4` 退化为单进程多 Accept 循环）。
- Rust 服务：release 构建的单进程；tokio 多线程运行时默认按 CPU 核数调度（与 Go 运行时在单进程内使用多核的方式对应）。
- 差异点：
  - 两个 `ping` 响应体字段不同（Go 返回 `go_version`、RFC3339Nano 时间等，约 150–160 字节；Rust 返回 Unix 秒、`runtime: "rust"`，约 139 字节）。
  - `articles` 中 Go 的 `created_at` 为 RFC3339Nano，Rust 为 Unix 秒；`GET /api/articles/{id}` 的响应字段也有差异。
  - Go 版走完整的框架管线（全局 CORS/access_log/static 中间件、DI 解析、事件、Context 抽象）；Rust 版是 axum 路由 + 一个 CORS 中间件，更接近“裸 axum”。
  - 因此数据应理解为 **端到端应用/框架级对比**，不是纯 HTTP 内核微基准；Rust 的数字代表该语言栈的上限参考，Go 的数字包含完整框架的合理开销。
- 日志影响：`example/blog/config/log.yaml` 配置 `skip_prefixes` 跳过 `/static`、`/api/ping`、`/api/hello`、`/api/articles`，避免访问日志磁盘 IO 干扰基准；其余路径访问日志正常记录。
- 服务均在压测前完成启动与预热（`-warmup`），全程 0 errors、0 non2xx。

---

## 2. 基准测试结果

### 2.1 主结果 A：c=100，d=8s，warmup=2s（单轮，`bench_results_clean.txt`）

host: Windows 11 / i5-13490F (10C16T) / 16GB, loopback 127.0.0.1

| 服务 | 接口 | rps | avg (ms) | P50 | P90 | P95 | P99 | max | non2xx | errors |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Go | `/api/ping` | 24,186 | 4.115 | 1.999 | 10.871 | 15.511 | 25.684 | 75.514 | 0 | 0 |
| Go | `/api/hello/world` | 50,756 | 1.960 | 1.001 | 5.000 | 6.836 | 10.000 | 31.000 | 0 | 0 |
| Go | `/api/articles?page=1&size=10` | 21,681 | 4.595 | 2.002 | 12.210 | 16.448 | 24.613 | 56.822 | 0 | 0 |
| Rust | `/api/ping` | 65,613 | 1.513 | 1.000 | 3.588 | 5.001 | 8.332 | 37.857 | 0 | 0 |
| Rust | `/api/hello/world` | 66,950 | 1.481 | 1.000 | 3.003 | 4.881 | 10.701 | 36.229 | 0 | 0 |
| Rust | `/api/articles?page=1&size=10` | 53,816 | 1.847 | 1.002 | 4.000 | 5.038 | 8.158 | 41.127 | 0 | 0 |

**Rust / Go 吞吐比**：`ping` 2.71×，`hello` 1.32×，`articles` 2.48×。

内存（同一轮前后）：

| 进程 | 压测前 RSS | 压测后 RSS |
| --- | ---: | ---: |
| Go HTTP worker | 24.4 MB | 25.0 MB |
| Rust 进程 | 7.5 MB | 7.4 MB |

### 2.2 主结果 B：c=64，d=3s，warmup=1s，3 轮交替（`bench_medians_raw.txt`）

为降低顺序效应与后台负载波动，第 1、3 轮按 Go→Rust，第 2 轮按 Rust→Go；每个接口每轮各测一次，取 3 次中位数。

| 服务 | 接口 | 第 1 轮 rps | 第 2 轮 rps | 第 3 轮 rps | **中位数 rps** |
| --- | --- | ---: | ---: | ---: | ---: |
| Go | `/api/ping` | 56,550 | 41,679 | 47,223 | **47,223** |
| Rust | `/api/ping` | 80,445 | 76,209 | 79,570 | **79,570** |
| Go | `/api/hello/world` | 61,657 | 59,971 | 71,147 | **61,657** |
| Rust | `/api/hello/world` | 89,884 | 83,822 | 85,771 | **85,771** |
| Go | `/api/articles?page=1&size=10` | 40,230 | 43,177 | 42,898 | **42,898** |
| Rust | `/api/articles?page=1&size=10` | 60,193 | 50,269 | 58,662 | **58,662** |

中位数对应的延迟分位数（单位 ms）：

| 服务 | 接口 | avg | P50 | P90 | P95 | P99 | max |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Go | `/api/ping` | 1.346 | 1.000 | 3.000 | 4.001 | 6.001 | 13.650 |
| Rust | `/api/ping` | 0.794 | 0.988 | 1.998 | 2.082 | 3.372 | 17.998 |
| Go | `/api/hello/world` | 1.026 | 0.999 | 2.002 | 3.001 | 5.000 | 13.130 |
| Rust | `/api/hello/world` | 0.737 | 0.710 | 1.761 | 2.001 | 3.000 | 10.994 |
| Go | `/api/articles?page=1&size=10` | 1.482 | 1.000 | 3.594 | 4.186 | 6.139 | 15.097 |
| Rust | `/api/articles?page=1&size=10` | 1.080 | 1.000 | 2.138 | 2.999 | 4.005 | 14.378 |

**Rust / Go 吞吐比**：`ping` 1.69×，`hello` 1.39×，`articles` 1.37×。三轮中全部 0 errors、0 non2xx。

RSS 采样（每轮前后）：Go HTTP worker 25.0–26.2 MB；Rust 6.8–7.2 MB。

### 2.3 补充观测：波动幅度

- 另一轮 c=100、d=8s（同参数，`bench_results.txt`，背景负载更重）：Go `ping` 24,584、`hello` 20,899、`articles` 10,799 rps（Go HTTP worker RSS 28.2 MB）；Rust `ping` 82,339、`hello` 59,513、`articles` 52,011 rps（RSS 7.5 MB）。同会话另有一轮未单独存盘的同参数输出：Go `ping` 55,891、`hello` 27,034、`articles` 53,109 rps；Rust `ping` 69,702、`hello` 70,276、`articles` 52,648 rps。可见 Go 的 `articles` 能在 10,799–53,109 rps 之间大幅波动，Go 的 `hello` 在 20,899–71,147 rps 之间波动；Rust 相对稳定（`ping` 65k–82k，`hello` 59k–90k，`articles` 50k–60k）。
- 早期 c=64、d=5s 快速对照（后台负载较重时）：Go 27,515 / 26,239 / 7,906 rps，Rust 50,358 / 55,710 / 30,659 rps。同一份 Go 代码在 3 轮交替测试中的 articles 中位数是 42,898 rps，说明差异主要来自共享环境噪声而非实现本身。
- 解读：在这台机器上，**Rust 的吞吐优势方向一致但幅度不稳定**：3 轮交替中位数为 **1.37×–1.69×**，单轮 c=100 为 **1.32×–2.71×**。同轮内简单接口（hello）差距较小，ping/articles 差距较大；在后台负载更重时，Go 的响应时间被放大，差距也会放大。内存方面 Rust 稳定约为 Go 的 1/4–1/3（RSS 6.8–7.5 MB vs 24–28 MB）。

### 2.4 测试局限（必须与数据一起阅读）

1. **非纯内核对比**：两边业务逻辑、响应体、中间件栈不同；Rust 版本功能远少于 Go 版本。若要比较“裸框架开销”，应让两边功能完全对齐后再测。
2. **Windows 下 Go 只有 1 个 HTTP worker 进程**：受限于 `SO_REUSEPORT`，Go 不能像 Linux 那样多进程分摊 accept/连接；Linux 上 Go 版可用多进程 + SO_REUSEPORT，实测吞吐预计会显著提升，但本次未测得。
3. **共享环境噪声**：压测期间主机有 vmmem、opencode-cli 等后台负载（CPU 约 30%），同一路径不同轮次可差 2–3 倍；因此优先看 3 轮交替的中位数与相对趋势，而不是单次峰值。
4. **压测客户端本身是 Go 实现**，与 Go 服务端共享运行时习惯但为独立进程；c=64/100 时客户端可能成为部分瓶颈（尤其 Go 服务端延迟升高时），会压缩两边的绝对峰值。
5. 未测：更高并发（c=256/512/1000）、长时间稳定性（>1 小时）、HTTPS、大文件上传、WebSocket 并发、数据库/真实 IO 场景。
6. Rust 侧未做任何性能特化（如预计算响应体、`SmallVec`、手写 JSON 等），Go 侧也未做针对性调优（除日志跳过外），两者的数字都是“常规写法”的结果。

---

## 3. 构建成本、依赖与代码规模

原始数据见 `build_metrics.txt`，并补充了同一会话中的重复测量。

| 指标 | Go（webmango + example/blog） | Rust（webmango-rust 对照） | 备注 |
| --- | --- | --- | --- |
| 干净构建（清缓存，release） | **8.83 s**、**12.94 s**（两次） | **14.43 s**、**23.36 s**（两次） | Go：`go clean -cache` 后 `go build -o blog.exe .`；Rust：`cargo clean` 后 `cargo build --release --offline`；受机器后台负载影响 |
| 增量构建 | **0.14 s** | **1.94 s**、**2.89 s** | Go 重复 `go build`；Rust 触碰 `src/main.rs` 后重建 crate |
| 产物大小 | **15,943,680 字节（≈15.2 MiB / 15.9 MB）** | **1,461,248 字节（≈1.39 MiB / 1.46 MB）** | Go 产物包含完整框架 + 示例；Rust 仅最小对照 |
| 直接依赖 | **2**（`yaml.v3`、`x/sys`） | **4**（axum、tokio、serde、serde_json） | 声明层面 |
| 全部模块/包 | **4 个模块**（含 1 个间接测试依赖 + 主模块） | **53 个包**（`Cargo.lock` 的 `[[package]]` 计数） | 传递依赖差距明显 |
| 源码行数 | 框架 **5,386** 行；示例约 **760** 行；测试 **2,721** 行 | **190** 行 | 两者功能范围不同，不能用行数直接衡量“代码质量”，但能直观反映同等功能所需工作量 |
| 测试 | `go test ./... -count=1` 全过；`go vet` 通过 | 无单独测试；`cargo build --release` 无警告 | Rust 对照代码仅用 curl 冒烟验证 |

几点观察：

- **Go 编译时间随项目规模增长较慢**：框架 + 示例 + 测试近 9,000 行，增量仍为 0.14s；Rust 的 190 行对照在干净构建时也需要 14–23s 编译 axum/tokio 依赖树，增量 2–3s。对于“保存即刷新/频繁重启 worker”的开发流程，Go 体验更顺滑。
- **Go 的二进制更大**是静态链接运行时与完整框架/示例的必然结果；如使用 `-ldflags "-s -w"` 还能进一步减小。Rust 的 1.46 MB 很漂亮，但功能不对等（无 supervisor、DI、Session、视图、WebSocket、插件等），补齐后体积与依赖都会上升。
- **依赖数量**是 Rust 对照最醒目的成本项之一：53 个包（含 proc-macro、hyper、tower、tokio 等生态），意味着供应链审计/升级/编译时间成本；Go 只用 2 个直接依赖（`yaml.v3` 与 `x/sys`），HTTP、WebSocket 帧、模板、JSON、HTTP 服务端全部来自标准库。

---

## 4. 功能维度对比（结合本次实现经验）

| 维度 | Go | Rust | 对本项目的影响 |
| --- | --- | --- | --- |
| 并发模型 | goroutine + channel；每请求 goroutine，运行时调度 | async/await + tokio；Future 状态机、Send/Sync、生命周期标注 | Go 写业务 handler/中间件/自定义进程的心智负担更低；Rust 的 `async` 在 trait/闭包中传播（`Send + 'static`）增加了框架抽象成本 |
| 标准库 | `net/http`、`html/template`、`encoding/json`、`net`、`os/exec`、`syscall` 直接支撑框架 | 需组合 axum/hyper/tower/tokio/serde/minijinja 等 crate | Go 可以用极少依赖实现完整框架；Rust 的“组合生态”带来更强类型与性能，但集成面更大 |
| WebSocket | 用标准库 Hijack + 自己实现 RFC 6455 帧 | 需 `tokio-tungstenite`/axum ws 等 crate 或自行实现 | 两者都可实现；Go 侧约 300 行标准库代码即可支撑示例与测试 |
| 依赖注入 / 动态能力 | 反射 + `any`，泛型辅助 `Resolve[T]`，实现简单 | 需要 `Arc<dyn Trait>`、`Any` downcast、`TypeId` 等，接口对象和生命周期设计更复杂 | 框架层 DI、插件、事件这类“动态装配”功能在 Go 中显著更容易 |
| 插件 | 包 `init()` 注册 + 配置启用列表 | 需要显式注册、feature/编译期集成或动态库（不安全/复杂） | webman 风格的“应用插件”在 Go 中更自然（尽管 Go 无动态加载，仍需重新编译，但插件可在仓库内以包形式组合） |
| 错误处理 | `error` 返回值 + `*HTTPError` 类型断言 | `Result<T, E>` + `?` + `IntoResponse`；错误类型设计更严谨 | Rust 编译期强制处理错误，长期可维护性好；Go 更简洁直接 |
| 内存安全 | GC 管理，竞态需自测（`-race`） | 所有权 + Send/Sync 编译期消除数据竞争与悬垂 | Rust 在并发正确性上理论更强；但框架侧仍需保证共享状态（如 RwLock）用法正确。本机 `-race` 不可用，Go 版依靠单测/集成测试/vet 验证 |
| 热重载/重启 worker | 重启子进程，秒级完成；增量编译 0.14s | 重启同样可行，但每次增量重编译 2–3s（大项目更久） | 开发反馈闭环 Go 更快 |
| 交叉编译/部署 | `GOOS`/`GOARCH` 一条命令，静态单二进制 | `cargo build --target` 需目标工具链/linker，交叉编译配置更繁琐 | Go 部署与 CI 更省心 |
| 学习曲线与团队 | 语法小、上手快、Go 开发者供给充足 | 所有权/生命周期/async 门槛高，招人与交接成本高 | 对业务框架与团队协作，Go 有明显优势 |
| 运行时性能上限 | 高（GC 有停顿但已很低，实战足够） | 极高且可预测（无 GC，尾延迟更稳） | 仅当业务确实受 CPU/延迟/内存成本约束时，Rust 的优势才成为决定性因素 |
| 编译期检查 | 基础（类型、vet、gofmt） | 极强（类型系统、借用检查、穷尽匹配、无空指针） | 大型复杂系统 Rust 的“编译通过即较可靠”更有价值；Web CRUD 框架的收益有限 |
| 生态成熟度（Web） | 高：HTTP、ORM、模板、消息队列、可观测性齐全 | 中高：核心库优秀，但周边（管理后台、成熟 ORM、插件）选择少 | 框架使用者最终要的是业务生态，Go 更全面 |

---

## 5. webman 核心特性在两种语言中的实现难度

| webman 特性 | Go 实现情况（webmango） | Rust 实现难度评估 |
| --- | --- | --- |
| 最小内核 + 常驻内存 | 完成：`App`/`Router`/`Context`/`Container` 均小文件拆分 | 可行，但 async trait/对象与状态共享设计复杂 |
| 多 worker 进程 + supervisor | 完成：master/worker/控制面/心跳/自愈/reload | 需自行搭建进程管理和信号处理；tokio 多线程只是单进程线程池，多进程仍需 supervisor |
| 路由/中间件（洋葱） | 完成，含正则约束/命名/分组/Fallback | axum/tower 路由与 layer 能力很强，但把「全局中间件包裹每条路由」的语义写对需要理解 tower Service |
| 控制器/请求绑定/验证 | 完成（反射 Bind + form/json/validate 标签） | 需 serde + validator 等 crate 或手写提取器 |
| DI 容器 | 完成（约 200 行） | 需 `Arc<dyn Any>`/TypeId/构造函数注入，样板代码多 |
| 事件 | 完成（独立 `event` 包） | 需要 `Arc<dyn Fn>`/trait 对象，闭包捕获与生命周期需仔细设计 |
| Session | 完成（`file`/`memory` 驱动 + 签名 Cookie + 过期校验） | 可行，异步文件 IO 需 tokio::fs 或阻塞线程池 |
| 视图 | 完成（html/template） | 需 minijinja/askama/tera 等 crate；手动转义需谨慎 |
| 静态文件/日志/上传 | 完成，内置中间件 | 可用 tower-http、tracing 等 crate 组合，但默认需额外依赖 |
| WebSocket | 完成（自实现） | axum 内置 ws 支持较好，但 tokio-tungstenite 增加依赖 |
| 自定义进程 | 完成（定时进程 + TCP 服务） | 需 tokio task / 独立线程 + 进程管理，框架层要处理取消与优雅退出 |
| 插件 | 完成（init 注册 + 配置启用） | 受限于静态编译；动态加载需 `libloading` + ABI 约定，不安全且复杂 |
| 文件监控热重载 | 完成（轮询快照，跨平台） | 轮询实现同样简单；但编译耗时让“自动重载”体感更慢 |
| CLI 脚手架 | 完成（start/stop/…/make:*） | 需 clap 等 crate；子进程管理与 Windows 信号需额外处理 |

> 说明：Rust 有能力实现以上全部特性（axum/tower 生态非常优秀，且有 `tokio` 支撑高并发），上表讨论的是**相对开发成本与框架层复杂度**，不是“能不能做”。

---

## 6. 什么情况下应该选 Rust？

- 目标是**极致吞吐/尾延迟/低内存**的数据面组件：网关、代理、协议解析、实时流处理、边缘计算、嵌入式 Web 服务。
- 团队已有 Rust 经验与工程规范，愿意承担更长编译时间与更高学习成本，换取编译期内存/并发安全。
- 需要长期稳定运行且对 GC/内存抖动极其敏感的超高并发场景。
- 可以在 Go 框架中作为**可选扩展**：例如把热点接口/算法服务用 Rust 写成独立服务，Go 框架负责业务编排、Session、插件、管理端；或者用 Rust 实现 CLI 工具链。这样可兼得二者的优势，而不必二选一。

反之，若目标是 webman 这样的**通用业务应用框架**（「常驻内存 + 大量内置能力 + 快速开发 + 庞大业务生态」），本次实测与实现过程都指向 Go。

---

## 7. 最终结论

1. **主框架语言：Go。** 本项目已交付一个可运行的 Go 版 webman 风格框架：5,386 行内核覆盖 webman 的全部核心特性，2,721 行测试全部通过，2 个直接依赖，增量编译 0.14s，干净构建约 9–13s，单二进制部署。
2. **Rust 是优秀的“性能对照”，但不是这类通用业务框架的更优载体。** 190 行对照实现只能覆盖 5 个接口，就引入了 53 个依赖包，干净 release 构建 14–23s；它的收益是约 1.4–2.7 倍的吞吐（中位数 1.37×–1.69×，单轮最高 2.71×）与约 1/4–1/3 的内存，但代价是功能缺口与显著更高的开发/维护成本。
3. **决策规则**：
   - 近期要交付、要丰富功能、要招人/交接、要快速迭代的 webman 风格框架或业务系统 → **Go 为主**。
   - 某个模块的性能或资源指标成为硬约束（有 profiling 数据证明） → 局部用 Rust 重写为独立服务或内核扩展。

---

## 8. 附录：复现与原始数据

- 原始基准数据：`bench_results_clean.txt`（c=100, 8s, 单轮）、`bench_medians_raw.txt`（c=64, 3s, 3 轮交替）。
- 构建与规模数据：`build_metrics.txt`（另有重复测量值见本文第 3 节）。
- Go 压测客户端：`go/tools/bench/main.go`。

复现命令（以检出目录 `D:\work\webmango` 为例，按实际路径调整）：

```powershell
# Go 测试与构建
cd D:\work\webmango\go
go test ./... -count=1
go vet ./...
go build ./...

# Go 示例服务（后台运行，端口 8787）
cd example\blog
go build -o blog.exe .
.\blog.exe start -d
.\blog.exe status

# Rust 对照（端口 8788；需要本地 cargo 缓存，或去掉 --offline）
cd D:\work\webmango\rust
cargo build --release --offline
Start-Process .\target\release\webmango-rust.exe

# 压测客户端
cd D:\work\webmango\go
go build -o tools\bench\bench.exe .\tools\bench
$paths = @("/api/ping", "/api/hello/world", "/api/articles?page=1&size=10")
foreach ($p in $paths) {
  .\tools\bench\bench.exe -url "http://127.0.0.1:8787$p" -c 100 -d 8s -warmup 2s
  .\tools\bench\bench.exe -url "http://127.0.0.1:8788$p" -c 100 -d 8s -warmup 2s
}

# 清理
cd D:\work\webmango\go\example\blog
.\blog.exe stop
Get-Process webmango-rust -ErrorAction SilentlyContinue | Stop-Process -Force
```

> 提示：压测请单任务串行运行并尽量减少后台负载；`bench` 客户端自身也消耗 CPU，条件允许时在第二台机器上用独立压测端复核更可靠。
