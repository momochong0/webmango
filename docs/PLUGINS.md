# 插件生态调研与 webmango 插件体系

> 调研日期：2026-12-20。本文分两部分：
> 1. **生态调研**：WordPress、Laravel、workerman/webman 应用市场、王.market、ThinkCMF、Halo、DoraCMS、YZNCMS、MCMS 中「2026 年仍在更新且使用人较多」的插件/扩展，按品类归纳；
> 2. **落地实现**：在 `go/` 的 webmango 框架上新增的插件机制（清单/生命周期/状态/设置/依赖/CLI + Action/Filter 钩子）与**合并代表插件功能后的 13 个插件**。第一轮实现 5 个核心插件（第 7–11 节），第二轮把各生态代表插件的重叠功能按品类去重合并、补齐未覆盖品类（第 12 节：最终 12 个功能插件 + `demo`）。
>
> 数据均来自 2026-12-20 的在线抓取（WordPress.org 插件 API、Packagist API 与各网站/仓库页面），未做推测的数字不写；无法确认的条目明确标注「不确定」。

---

## 1. 结论摘要

- **今年仍高频更新的插件集中在 8 个品类**：① SEO / 站点地图 / 结构化数据；② 表单 / 联系表单 / 反垃圾；③ 缓存 / CDN / 图片优化；④ 备份 / 迁移；⑤ 安全（WAF、登录限流、2FA、安全头）；⑥ 对象存储 / 媒体库；⑦ 统计 / 分析；⑧ 后台管理 / 代码生成。AI 写作/摘要、全文搜索、多语言（多站点）、支付/电商、社区/评论、调度任务、登录/OAuth 紧随其后。
- **两条共同规律**：
  1. 长青插件都是「**钩子 + 设置 + 后台页面**」三件套：WordPress 的 action/filter、Halo 的扩展点与插件设置、Laravel 的 ServiceProvider/事件/中间件都是同一思路。
  2. 使用量最大的插件（Yoast、Contact Form 7、Wordfence、LiteSpeed Cache、Spatie Permission、Sanctum、Livewire、Filament）全部在 **2026-10 ~ 12 月仍有版本更新**；而国内部分市场（王.market、ThinkCMF 老插件）只展示浏览量、日期久远或无法验证更新年份，需要谨慎引用。
- **webmango 落地（两轮）**：参考 WordPress 的 Action/Filter + 插件生命周期、Halo 的插件清单/设置/安装启用、webman 的插件目录与 worker 加载时机，新增：
  - `webman.Plugin` 完整模型、`plugin:list/enable/disable/install/uninstall`、`make:plugin`、`runtime/plugins.json` 状态、三级设置合并、依赖校验与优先级；
  - `hooks` 包（Action/Filter，优先级 + 并发安全，每 App 独立）；
  - **合并代表插件功能后的 13 个插件**：`seo`、`cache`、`forms`、`security`、`backup`、`i18n`、`stats`、`search`、`storage`、`users`、`ai`、`admin`、`demo`（详见第 12 节；12 个功能插件均有测试并接入博客示例）。

---

## 2. 调研口径与限制

| 生态 | 证据来源（2026-12-20 抓取） | 活跃度口径 | 限制 |
| --- | --- | --- | --- |
| WordPress | `api.wordpress.org/plugins/info/1.2` 实时返回的 `active_installs`（分桶值，如 10,000,000 = 1000 万+）与 `last_updated` | 活跃安装 ≥ 100 万且最近更新在 2025–2026 | 分桶值是区间下限，不是精确值 |
| Laravel | `packagist.org/packages/<name>.json` 的 `downloads.total`、`downloads.monthly`、最新稳定版本时间 | 月下载 ≥ 100 万且最近发布在 2026 年 | 下载量含 CI 与间接安装，不等同于独立站点数 |
| workerman / webman 应用市场 | `workerman.net/apps`（默认排序与最新排序）、应用详情页版本时间 | 排名靠前且详情页/列表有 2025–2026 更新时间 | 官方不公开下载量；「默认排序 #1/#2」只是位次证据 |
| 王.market | `wang.market/plugin.html` | 列表热门位次 | **全站无更新日期与下载数，无法确认「今年仍更新」，均标不确定** |
| ThinkCMF 应用商店 | `thinkcmf.com/appstore/plugins/sort/1.html` 及详情页 | 浏览量（1.9 万–2.6 万）+ 更新记录年份 | 列表只显示月日，年份需看详情页；多数热门插件停留在 2017–2022 |
| Halo 应用市场 | `halo.run/store/rankings?period=QUARTER`（页面为前端渲染，抓取未拿到榜单数据）；改用 halo-dev / halo-sigs 官方与社区仓库更新日期与热门推荐清单 | 插件仓库 2026 年仍有提交 + 官方/社区推荐 | **排名页未抓到数字**，只能给仓库级更新时间 |
| DoraCMS / YZNCMS / MCMS | Gitee 仓库页（star / fork / 提交 / 分支 / 标签 / README） | 仓库本身 2026 年仍活跃 + 内置/商店插件清单 | 这三者没有公开的插件安装量，结论侧重「内置功能与插件清单」 |

---

## 3. WordPress：按活跃安装量排序的「今年仍在更新」插件

来源：WordPress.org 插件 API（2026-12-20 实测）。表中「安装量」为 API 返回的活跃安装分桶。

| 插件 | 品类 | 活跃安装 | 最近更新 | 评分 |
| --- | --- | ---: | --- | ---: |
| Yoast SEO | SEO | 1000 万+ | 2026-12-14 | 96 |
| Rank Math SEO | SEO | 400 万+ | 2026-12-14 | 96 |
| All in One SEO | SEO | 200 万+ | 2026-12-17 | 94 |
| Contact Form 7 | 表单 | 1000 万+ | 2026-11-23 | 80 |
| WPForms Lite | 表单 | 500 万+ | 2026-12-17 | 96 |
| Elementor | 页面构建 | 1000 万+ | 2026-12-08 | 90 |
| Classic Editor | 编辑器 | 800 万+ | 2026-05-28 | 98 |
| WooCommerce | 电商 | 700 万+ | 2026-12-17 | 90 |
| WooCommerce Stripe / WooPayments | 支付 | 70 万+ / 80 万+ | 2026-12-08 / 2026-12-10 | 62 / 70 |
| LiteSpeed Cache | 缓存 | 700 万+ | 2026-12-10 | 96 |
| WP Super Cache | 缓存 | 100 万+ | 2026-12-09 | 86 |
| W3 Total Cache | 缓存 | 80 万+ | 2026-11-26 | 88 |
| WP-Optimize | 缓存/优化 | 100 万+ | 2026-12-03 | 96 |
| Autoptimize | 前端优化 | 80 万+ | 2026-12-06 | 94 |
| EWWW Image Optimizer | 图片优化 | 100 万+ | 2026-12-04 | 96 |
| Imagify | 图片优化 | 90 万+ | 2026-12-16 | 86 |
| Akismet Anti-spam | 反垃圾 | 500 万+ | 2026-12-08 | 94 |
| Wordfence Security | 安全/WAF | 500 万+ | 2026-12-09 | 94 |
| Really Simple Security | 安全 | 300 万+ | 2026-11-26 | 98 |
| Limit Login Attempts Reloaded | 登录限流 | 100 万+ | 2026-12-11 | 96 |
| Two Factor | 2FA | 20 万+ | 2026-09-28 | 96 |
| UpdraftPlus | 备份 | 400 万+ | 2026-12-08 | 96 |
| All-in-One WP Migration | 备份/迁移 | 500 万+ | 2026-11-26 | 90 |
| Duplicator | 备份/迁移 | 100 万+ | 2026-12-08 | 98 |
| BackWPup | 备份 | 40 万+ | 2026-11-30 | 80 |
| Site Kit by Google | 统计/分析 | 500 万+ | 2026-12-15 | 84 |
| MonsterInsights | 统计/分析 | 200 万+ | 2026-12-09 | 90 |
| WP Mail SMTP | 邮件 | 400 万+ | 2026-12-10 | 96 |
| Redirection | 重定向 | 200 万+ | 2026-09-19 | 88 |
| CookieYes / Complianz | 合规 | 100 万+ / 100 万+ | 2026-12-07 / 2026-11-26 | 96 / 94 |
| Polylang | 多语言 | 90 万+ | 2026-12-08 | 94 |
| MC4WP: Mailchimp | 邮件营销 | 100 万+ | 2026-12-16 | 96 |
| Safe SVG | 媒体安全 | 100 万+ | 2026-12-15 | 98 |
| WordPress Importer | 导入/迁移 | 200 万+ | 2026-10-20 | 62 |
| WP Crontrol | 定时任务 | 30 万+ | 2026-11-30 | 88 |
| Query Monitor | 调试 | 20 万+ | 2026-12-08 | 98 |

**归纳**：头部被「SEO ×3、表单 ×2、缓存/优化 ×5、安全 ×4、备份 ×4、统计 ×2」占据，且全部是「装完即用、后台有设置页」的通用能力；WooCommerce/支付虽大但属于垂直业务。

---

## 4. Laravel / Packagist：月下载百万级且 2026 年仍有发布

来源：Packagist API（2026-12-20 实测）。总/月下载量为包级统计，最新版本取当前时间最晚的稳定语义化版本。

| 包 | 解决什么问题（品类） | 总下载 | 月下载 | 最新稳定版 / 发布时间 |
| --- | --- | ---: | ---: | --- |
| laravel/sanctum | API Token 认证（认证） | 2.63 亿 | 1825 万 | v4.5.0 / 2026-11-11 |
| intervention/image | 图片处理（媒体） | 2.55 亿 | 1070 万 | 4.4.4 / 2026-12-19 |
| barryvdh/laravel-debugbar | 调试工具栏（开发） | 1.57 亿 | 517 万 | v4.4.5 / 2026-10-28 |
| laravel/socialite | 第三方 OAuth 登录（认证） | 1.50 亿 | 1049 万 | v5.33.0 / 2026-11-11 |
| spatie/laravel-permission | 角色与权限（权限） | 1.48 亿 | 1131 万 | 8.6.5 / 2026-12-16 |
| livewire/livewire | 服务端驱动动态界面（前端） | 1.41 亿 | 1354 万 | v4.4.13 / 2026-12-14 |
| laravel/horizon | Redis 队列监控（队列） | 1.35 亿 | 918 万 | v5.52.0 / 2026-11-16 |
| laravel/telescope | 请求/任务调试观测（观测） | 9875 万 | 500 万 | v5.29.0 / 2026-11-11 |
| spatie/laravel-activitylog | 操作审计日志（审计） | 7994 万 | 653 万 | 5.1.8 / 2026-12-16 |
| laravel/scout | 全文搜索（搜索） | 7263 万 | 394 万 | v11.11.0 / 2026-11-17 |
| spatie/laravel-medialibrary | 媒体库/附件关联（媒体） | 6142 万 | 410 万 | 11.25.1 / 2026-12-18 |
| filament/filament | 后台管理面板/表单表格（后台） | 5867 万 | 740 万 | v4.17.7 / 2026-12-18 |
| laravel/cashier | Stripe 订阅计费（支付） | 4351 万 | 319 万 | v16.12.0 / 2026-12-08 |
| spatie/laravel-translatable | 模型多语言（多语言） | 3684 万 | 245 万 | 6.15.2 / 2026-12-17 |
| spatie/laravel-backup | 备份归档（备份） | 3428 万 | 247 万 | 10.5.6 / 2026-12-18 |
| spatie/laravel-sitemap | 站点地图生成（SEO） | 2249 万 | 132 万 | 8.2.2 / 2026-12-18 |

> 第三方汇总文章另称 Spatie Permission 126M+、Filament 44M+、Livewire 84M+/115M+ 下载（口径与时间不同）；本表统一以 2026-12-20 Packagist 实测值为准。

**归纳**：Laravel 侧最热的是「认证/权限、后台面板、动态 UI、媒体与图片、备份、Sitemap、搜索、审计、队列/调试」——与 WordPress 的品类高度重合，说明这些是 CMS/后台类框架的**通用刚需**。

---

## 5. 国内生态

### 5.1 workerman / webman 应用市场（`workerman.net/apps`）

官方不公开下载量，以下以位次 + 详情页/列表版本时间作证据：

| 应用/插件 | 品类 | 用途 | 活跃度证据（2026-12-20） | 可借鉴点 |
| --- | --- | --- | --- | --- |
| webman AI 助手-plus 版 | AI 应用 | 多模型聊天/识图/绘图/知识库+会员订单 | 默认排序 **#1**；v5.5.5，**2025-06-15**；评分 5/5；899 元 | 多模型适配、流式输出、后台一键安装 |
| 用户模块 | 用户体系 | 官方用户登录/注册模块 | 默认排序 **#2**；列表时间 **2026-05-11**；免费 | 把认证做成官方标准件 |
| 论坛系统 Quanzi | 社区 | 博客+论坛+应用市场 REST 后端 | 最新发布 **#1**，**2026-12-11** | JWT 角色权限、注解式 API 文档、应用市场模块 |
| 知识库管理系统 | 知识库 | 文档知识库 | 最新发布 **#3**，**2026-12-08**，99 元 | 知识库独立插件化 |
| pluginStore 卡片式插件市场 | 开发工具 | 为 admin 提供插件浏览/安装/卸载 | **2026-06-01**，免费 | **最值得抄**：卡片 UI + 搜索筛选 + 版本缓存 + 安装器 |
| kyl_admin 后台 | 后台/生成器 | vue3 + webman 自动 CRUD | **2026-06-24**，199 元 | 后台脚手架 + 代码生成 |
| 可视化定时任务 | 调度 | 改任务免重启实时生效 | **2025-11-05**，免费 | crontab 热加载 |
| Swagger API 文档 | API 工具 | 自动生成文档 + 在线调试 | **2026-02-04**，10 元 | 注解文档 + 鉴权调试 |

### 5.2 王.market（`wang.market/plugin.html`）

- 列表热门：AI 发文章（#1）、SEO 推送 / 多域名 / 站内搜索 / 在线升级等；SEO 插件描述中出现 v6.2（2023-05-24），仓库提交记录到 2025-04-09（第三方转载）。
- **全站没有发布日期与下载数**，无法确认「2026 年仍在更新」，本报告将王.market 的条目全部标为**不确定**，仅作为品类参考（AI 内容、SEO 推送、站内搜索、在线升级）。

### 5.3 ThinkCMF 应用商店（`thinkcmf.com/appstore/plugins/sort/1.html`）

| 插件 | 品类 | 浏览量 | 更新记录 / 结论 |
| --- | --- | ---: | --- |
| 阿里云 OSS 插件 v2.6.5 | 云存储 | 23,137 | 更新记录 **2025-09-01**（2.6.5）→ **确认 2025 年仍更新** |
| 官网评论 / 自定义表单 / 微信支付 / 客服 | 评论/表单/支付 | 1.9 万–2.6 万 | 详情页年份为 **2017–2022** → 今年未更新，热门但**不满足条件** |

### 5.4 Halo 应用市场

- 排行榜页 `/store/rankings?period=QUARTER` 为前端渲染，抓取只拿到页脚，**未获得榜单名次与安装量**。
- 以官方/社区仓库 2026 年提交为证据的仍活跃插件：
  - 官方：plugin-sitemap（2026-01 仍更新）、plugin-alioss / plugin-s3（对象存储策略）、plugin-feed、plugin-search-widget、plugin-comment-widget、plugin-links、plugin-oauth2、plugin-migrate / plugin-wordpress（导入迁移）等；
  - 社区：plugin-editor-hyperlink-card（2026-03-12）、plugin-shiki（2026-02-27）、plugin-bilibili-bangumi（2026-03-13）、plugin-alist（2026-01-16）、plugin-cdn-cache（文章/评论变更后刷新阿里云/腾讯云/Cloudflare CDN）、plugin-storage-toolkit、plugin-lazyload 等。
- 品类与 WordPress 一致：**对象存储策略、SEO/Sitemap/Feed、评论/搜索组件、编辑器增强、内容迁移、CDN 刷新**。

### 5.5 DoraCMS / YZNCMS / MCMS（Gitee）

| 项目 | 技术栈 | 活跃度（2026-12-20 页面） | 插件/生态形态 | 值得借鉴 |
| --- | --- | --- | --- | --- |
| DoraCMS | EggJS 3.x + Vue3 + TS，pnpm monorepo | 2.4K star / 824 fork；分支 3.1 共 116 次提交；MIT | 无公开插件市场；内置用户中心、管理后台、AI 内容发布、模型管理、国际化、Docker 部署、`plugin:install/build/clean` 脚本 | 后台/用户中心分离、AI 内容发布模块化、Repository 模式适配 MongoDB/MariaDB |
| YZNCMS | ThinkPHP 8.x + Layui 2.x | 2.3K star / 591 fork；5648 次提交；18 个版本（最新 v2.2.1）；Apache-2.0 | README 列出 **70 个官方插件**（免费+付费）：内容管理/自定义模型、自定义表单、支付、接口文档、采集、站内消息、多通道短信、七牛/阿里 OSS/腾讯 COS、第三方登录、智能验证码、频率限制、敏感词、全文检索（Xunsearch/Meilisearch）、AI 摘要/AI 内容创作/AI 后台助手、2FA、在线升级等 | 插件清单几乎就是一份「CMS 插件品类大全」；免费基础插件 + 付费增强插件的双轨模式 |
| MCMS | Java 17 + Spring Boot 4 + Vue3（最新 6.3.1，标签 29 个） | **33.5K star / 7.5K fork**；1822 次提交；MIT | 生态工具 MStore（模板+插件市场）、MDesigner（可视化皮肤设计）、MCode（代码生成） | 模板/插件商店与可视化设计器、代码生成器、信创/等保适配说明 |

---

## 6. 横向汇总：热门品类矩阵

| 品类 | WordPress 代表（2026 活跃） | Laravel 代表 | 国内代表 | webmango 落地 |
| --- | --- | --- | --- | --- |
| SEO / Sitemap / 结构化数据 | Yoast、Rank Math、AIOSEO | spatie/laravel-sitemap | Halo plugin-sitemap/feed、YZNCMS 网站地图/网址推送 | **`seo` 插件**：meta/OG/canonical 注入、`/sitemap.xml`、`/robots.txt`、3 个过滤器 |
| 表单 / 反垃圾 | Contact Form 7、WPForms、Akismet | — | YZNCMS 自定义表单、ThinkCMF 自定义表单 | **`forms` 插件**：表单定义、必填/邮箱/长度、蜜罐、IP 限流、后台查询 |
| 缓存 / CDN / 性能 | LiteSpeed Cache、WP Super Cache、WP-Optimize、Autoptimize | — | Halo plugin-cdn-cache、YZNCMS 频率限制 | **`cache` 插件**：GET 前缀缓存、TTL、`X-Cache`、`cache.purge`、统计/清理接口 |
| 安全 / 登录限流 / 安全头 | Wordfence、Really Simple Security、Limit Login Attempts、Two Factor | Sanctum（认证） | YZNCMS 智能验证码/频率限制/2FA | **`security` 插件**：安全响应头 + 滑动窗口限流（429/Retry-After）；2FA/验证码未实现 |
| 备份 / 迁移 | UpdraftPlus、All-in-One WP Migration、Duplicator | spatie/laravel-backup | YZNCMS 数据库备份/在线升级、Halo plugin-wordpress | **`backup` 插件**：`backup.collect` 快照 JSON、列表/下载/保留清理 |
| 对象存储 / 媒体 | （云存储厂商插件）、Imagify/EWWW | spatie/laravel-medialibrary、intervention/image | ThinkCMF 阿里云 OSS、YZNCMS 七牛/OSS/COS、Halo alioss/s3 | 未实现（下一优先级） |
| 后台 / 代码生成 | Elementor（页面构建） | Filament、Livewire | webman kyl_admin、MCMS MCode/MDesigner、YZNCMS 在线命令 | 未实现（有 `make:*` 脚手架） |
| 统计 / 分析 | Site Kit、MonsterInsights | Telescope（观测） | Halo umami、YZNCMS 蜘蛛统计/百度统计 | 未实现 |
| AI 内容 / 助手 | （生态新趋势，WP 7.0 内置 AI Client API） | — | webman AI 助手、DoraCMS AI 内容发布、YZNCMS AI 摘要/创作/助手、王.market AI 发文章 | 未实现（可做 `ai` 钩子插件） |
| 搜索 | （独立搜索插件） | laravel/scout | YZNCMS Xunsearch/Meilisearch、王.market 站内搜索 | 未实现 |
| 多语言 / 多站点 | Polylang、WPML | spatie/laravel-translatable | DoraCMS i18n、YZNCMS 多语言 | 未实现 |
| 用户 / 权限 / OAuth | 用户体系 | spatie/laravel-permission、Socialite、Sanctum | webman 用户模块、YZNCMS 第三方登录/VIP/签到、Halo oauth2 | 未实现（框架有 Session/DI 基础） |
| 支付 / 电商 | WooCommerce、Stripe/WooPayments | laravel/cashier | YZNCMS 支付插件、ThinkCMF 微信支付 | 未实现 |
| 调度 / 队列 | WP Crontrol | laravel/horizon | webman 可视化定时任务、YZNCMS 消息队列 | 框架已有自定义进程 + 心跳示例 |

**如果只抄 5 个**（本轮已全部落地）：SEO/Sitemap、自定义表单、页面缓存+清理、安全头+登录限流、备份导出。**下一批建议**：对象存储驱动、设置/插件市场后台 UI、全文搜索、登录/权限（OAuth+角色）、统计。

---

## 7. 插件机制设计（结合三家模型）

| 能力 | WordPress | Halo | webman | webmango 实现 |
| --- | --- | --- | --- | --- |
| 插件声明 | 文件头注释（Plugin Name 等） | `plugin.yaml` 清单 | `plugin/<vendor>/<name>` 目录 + composer | `webman.Plugin` 结构体（Name/Title/Version/Description/Author/Homepage/Tags/Priority） |
| 注册/加载 | 扫描 plugins 目录 | 运行时安装 JAR | `config/plugin/*/app.php` | 包 `init()` 调 `RegisterPlugin`；`buildApp` 在 `Setup` 后、应用路由前按 `Priority` 升序加载 |
| 启用/安装状态 | `active_plugins` option | 控制台安装/启用/卸载 | 装/卸 composer 包 | `runtime/plugins.json`（`enabled/installed/version/installed_at/settings`）+ `plugin:*` CLI |
| 生命周期 | activate/deactivate/uninstall 钩子 | 安装/启动/停止 | 安装/卸载脚本 | `Init` / `Install` / `Uninstall`（安装卸载失败自动回滚状态） |
| 设置 | `get_option/update_option` + 设置页 | 插件设置表单（DB） | `config/plugin/*/*.php` | `Defaults` < `config/plugins.yaml` < `runtime/plugins.json.settings`；`PluginSetting`/`PluginString/Bool/Int`/`SliceStrings`/`MapSetting` |
| 扩展点 | Action / Filter（优先级） | 扩展点 / 事件 | 事件 + 路由 | `hooks` 包：Action/Filter，priority 升序、稳定顺序、并发安全、可按 ID 移除；`App.Hooks()` 每 App 独立 |
| 依赖 | Requires Plugin 头 | 版本约束 | composer | `Requires []string`：启用时校验依赖已启用，否则启动失败（fail fast） |
| 后台鉴权 | nonce + capability | 控制台登录 | 中间件 | `webman.AdminTokenValid`（`X-Admin-Token` 或 Bearer，常量时间比较；令牌为空默认禁用后台接口） |

**加载与中间件顺序**：配置全局中间件（`middleware.yaml`）→ 插件全局中间件（按插件 `Priority` 升序 `Router.Use`）→ 应用路由。示例插件优先级：`security=1`（最外层，缓存命中的响应也带安全头）→ `cache=5` → `demo=10` → `seo=20` → `forms=30` → `backup=40`。

**状态优先级**：`runtime/plugins.json` 存在记录 → 以记录 `enabled` 为准；否则若配置了 `app.plugins` → 按白名单（支持 `*`）；否则全部启用。兼容旧行为（原有测试 `TestAppPluginLoadingAndFilter` 不变）。

**钩子语义**：Action 无返回值、用于通知（如 `cache.purge`、`form.submitted`、`security.rate_limited`、`backup.created`）；Filter 加工值（如 `seo.meta`、`seo.head`、`seo.sitemap`、`backup.collect`）。既有 `event.Dispatcher` 保留用于普通事件，两者可并存。

---

## 8. 已实现的示例插件（第一轮 5 个核心插件；第二轮的增强与 7 个新插件见第 12 节）

代码位于 `go/example/blog/plugin/`，由 `main.go` 匿名导入，`config/app.yaml` 的 `plugins` 列表明示启用，`config/plugins.yaml` 提供示例配置。

| 插件 | 优先级 | 借鉴对象 | 路由 / 扩展点 | 设置项（默认值） |
| --- | ---: | --- | --- | --- |
| `seo` | 20 | Yoast/Rank Math、Halo plugin-sitemap、spatie/laravel-sitemap | 全局中间件向 HTML `</head>` 前注入 meta/OG/canonical；`GET /sitemap.xml`、`GET /robots.txt`；Filter `seo.meta`、`seo.head`、`seo.sitemap`；Action `seo.sitemap.generated` | `site_name`、`site_url`、`description`、`keywords`、`robots`、`disallow`、`sitemap_enabled=true` |
| `cache` | 5 | LiteSpeed Cache、WP Super Cache、Halo plugin-cdn-cache | 全局 GET 中间件（前缀匹配，写 `X-Cache: MISS/HIT/BYPASS`）；Action `cache.purge`；`POST /api/cache/purge`、`GET /api/cache/stats`（admin_token）；`*cache.Store` 注册进 DI 容器（`Purge()`/`Stats()`） | `ttl_seconds=30`、`max_entries=512`、`prefixes=["/","/api/articles"]`、`bypass_cookies=[]`、`admin_token=""` |
| `forms` | 30 | Contact Form 7 / WPForms、YznCMS 自定义表单 | `GET /api/forms`、`POST /api/forms/{form}`、`GET /api/forms/{form}/submissions`（admin_token）；Action `form.submitted` + Event `form.submitted` | `admin_token=""`、`rate_limit_per_minute=5`、`max_field_length=2000`、`max_submissions_per_form=100`、`honeypot_field="_hp"`、`forms`（示例含 `contact`/`feedback`） |
| `security` | 1 | Wordfence、Limit Login Attempts、Really Simple Security | 全局中间件注入安全响应头（不覆盖业务显式同名头）；按路径前缀做 IP 滑动窗口限流，超限 `429 + Retry-After`；Action `security.rate_limited` | `headers`（nosniff/SAMEORIGIN/Referrer-Policy/X-Permitted-Cross-Domain-Policies）、`rate_limits`（默认 `/api/login` 5 次/60 秒） |
| `backup` | 40 | UpdraftPlus、All-in-One WP Migration、Duplicator、spatie/laravel-backup | Filter `backup.collect`；Action `backup.created`；`POST /api/backup/snapshot`、`GET /api/backup`、`GET /api/backup/download/{name}`（admin_token） | `admin_token=""`、`dir="backups"`（相对 runtime）、`keep=10`、`max_bytes=8MB` |

示例应用 `main.go` 通过钩子接入业务数据：
- `seo.sitemap` 过滤器追加文章页面 `/api/articles/{id}/view` 与 `lastmod`；
- `backup.collect` 过滤器追加 `articles`（总数 + 列表）；
- `ArticleController.Store/Delete` 在变更后调用 `c.App().Hooks().DoAction("cache.purge", ...)`，缓存随即失效。

---

## 9. 使用指南

### 9.1 命令行

```powershell
cd go\example\blog
go build -o blog.exe .
.\blog.exe plugin:list                 # 列出插件与状态
.\blog.exe plugin:disable seo          # 禁用（写 runtime/plugins.json；reload/restart 后生效）
.\blog.exe plugin:enable seo
.\blog.exe plugin:install cache        # 执行 Install 回调并标记 installed/version/installed_at
.\blog.exe plugin:uninstall cache      # 执行 Uninstall 回调并移除记录
.\blog.exe make:plugin promo           # 生成 plugin/promo/plugin.go 骨架
.\blog.exe start -d
```

> 说明：`plugin:*` 命令改动的是磁盘状态文件，已运行的 worker 不会热切换插件；按提示 `reload` 或 `restart`。`plugin:list` 会构建应用以展示实际加载结果（与 `route:list` 相同）。

### 9.2 设置（`config/plugins.yaml`）

```yaml
seo:
  site_name: webmango 博客
  site_url: ""                # 留空按请求 Host / X-Forwarded-Proto 推导
  keywords: [webmango, webman, golang]
  disallow: [/api/, /ws]
cache:
  ttl_seconds: 30
  prefixes: [/, /api/articles]
  admin_token: ${CACHE_ADMIN_TOKEN:}
forms:
  admin_token: ${FORMS_ADMIN_TOKEN:}
  forms:
    contact:
      title: 联系我们
      fields: [name, email, message]
      required: [name, email, message]
security:
  rate_limits:
    /api/login: { requests: 5, window_seconds: 60 }
backup:
  admin_token: ${BACKUP_ADMIN_TOKEN:}
  keep: 10
```

示例仓库里的 `demo-forms-token` 等仅用于本地演示；生产请用环境变量或运行期 `runtime/plugins.json` 覆盖，未配置令牌时后台接口一律 403。

### 9.3 写一个插件（最小示例）

```go
package hello

import (
	"net/http"

	"github.com/momochong0/webmango/go/webman"
)

func init() { webman.RegisterPlugin(New()) }

func New() *webman.Plugin {
	return &webman.Plugin{
		Name: "hello", Title: "Hello", Version: "1.0.0",
		Tags: []string{"demo"}, Priority: 10,
		Defaults: webman.M{"greeting": "hello"},
		Install:  func(a *webman.App) error { a.Logger().Info("installed"); return nil },
		Init: func(a *webman.App) error {
			a.Hooks().AddFilter("seo.meta", func(v any, args ...any) any {
				meta := v.(webman.M)
				meta["og:title"] = a.PluginString("hello", "greeting", "hello")
				return meta
			}, 20)
			a.Router().GET("/api/hello/ping", func(c *webman.Context) error {
				return c.JSON(http.StatusOK, webman.M{"code": 0, "message": "ok"})
			})
			return nil
		},
	}
}
```

1. `main.go` 匿名导入 `_ ".../plugin/hello"`；
2. `config/app.yaml` 的 `plugins` 加入 `hello`（或 `*`）；
3. 可选：`config/plugins.yaml` 写 `hello: { greeting: "hi" }`。

### 9.4 钩子清单（示例插件）

| 类型 | 名称 | 提供方 | 值/参数 | 用途 |
| --- | --- | --- | --- | --- |
| Filter | `seo.meta` | seo | value `webman.M`，args `*webman.Context` | 修改页面 meta / OG 标签 |
| Filter | `seo.head` | seo | value `string`（原始 HTML），args `*webman.Context` | 追加 JSON-LD 等原始 head 内容 |
| Filter | `seo.sitemap` | seo | value `[]webman.M`（`loc/lastmod/changefreq/priority`） | 追加 Sitemap URL |
| Action | `seo.sitemap.generated` | seo | `(count int)` | Sitemap 生成后通知 |
| Action | `cache.purge` | cache | 任意（通常为原因字符串） | 清空页面缓存 |
| Action | `form.submitted` | forms | `(webman.M{form,id,data,ip}, *webman.Context)` | 表单提交成功（同时触发同名 Event） |
| Action | `security.rate_limited` | security | `(*webman.Context, prefix, ip)` | 触发限流 |
| Filter | `backup.collect` | backup | value `webman.M`，args `*webman.Context` | 收集待备份业务数据 |
| Action | `backup.created` | backup | `(file string, bytes int, *webman.Context)` | 快照生成后通知（如上传对象存储） |

---

## 10. 差距与后续建议

已完成（第 12 节）：对象存储/媒体库（local + S3 兼容 SigV4）、用户/角色/OAuth/2FA、全文搜索、访问统计与爬虫识别、多语言、AI 对话/摘要、卡片式插件控制台与插件管理 API、SEO 结构化数据/重定向/404 noindex、缓存 ETag/304、备份恢复。

与调研生态相比仍存在的差距：

1. **后台 UI 与市场**：`admin` 已提供 `/admin` 卡片式插件页（查看/启停）与插件列表/设置 API，但还没有独立的设置表单页、搜索筛选、版本/市场索引与在线下载安装；可在其上继续扩展。
2. **设置存储**：当前是文件（`config/plugins.yaml` + `runtime/plugins.json`），多 worker 之间需要 reload 才能同步；可加数据库/Redis 设置驱动与统一 `SettingsStore` 接口。
3. **动态安装**：Go 为编译期注册；可引入 `plugin.Open`（Linux .so，限制多）、WASM（wazero）或独立进程 RPC 型插件做第三方扩展，或提供「插件包 = Go module + 下载后重新编译」流程。
4. **持久化与多 worker 共享**：`users`、`search`、`stats`、`cache`、`forms` 的内存数据按 worker 隔离且不持久化（重启即重置）；生产应接数据库/Redis，并把搜索索引交给 Meilisearch/Elasticsearch。
5. **更深的业务插件**：支付/电商（WooCommerce/Cashier）、评论/社区、图片处理（Intervention Image 的缩放/水印/WebP）、消息通知（邮件/SMTP/Webhook）与队列（Horizon 类）尚未实现；`ai` 目前是同步接口，可扩展为 `article.created` 后异步摘要任务。
6. **OAuth 回调形态**：当前返回 JSON（便于 API/脚本），浏览器场景可加 `oauth_success_redirect` 或签发一次性 code 再换 token。

---

## 11. 验证记录（2026-12-20）

| 项目 | 结果 |
| --- | --- |
| `go test ./... -count=1` | 全部通过（`webman`、`hooks`、`event`，以及 `example/blog/plugin/{seo,cache,forms,security,backup}` 的测试包） |
| `go vet ./...` / `go build ./...` / `gofmt -l .` | 通过 / 通过 / 无输出 |
| 插件相关新增测试 | 框架：状态优先级、设置合并与深拷贝、优先级加载、依赖失败/成功、钩子集成与 App 隔离、CLI 启停/安装/卸载/回滚；插件：SEO 注入/sitemap/robots/禁用；缓存 MISS-HIT-PURGE-TTL-淘汰-管理鉴权；表单校验/蜜罐/限流/记录截断/后台鉴权；安全头/限流/OPTIONS/自定义头；备份生成/列表/下载/非法文件名/保留清理/令牌禁用/超限 |
| 真实进程冒烟（`blog.exe start -d` + `curl.exe`） | `/` 首次 `X-Cache: MISS`、再次 `HIT`，带 `X-Frame-Options: SAMEORIGIN` 与注入的 SEO meta；`/sitemap.xml` 含 25 篇文章页 + 首页；`/robots.txt` 正确；`POST /api/forms/contact` 返回 201；`POST /api/articles` 后 `cache` 统计 `purges=1, entries=0`；`/api/backup/snapshot` 201、列表/下载 200、无令牌 403；`/api/login` 第 1–5 次 401、第 6 次 429 且 `Retry-After: 60` |
| CLI 冒烟 | `plugin:list` 列出 6 个插件（security/cache/demo/seo/forms/backup）；`plugin:disable seo`、`plugin:install cache` 正确写入 `runtime/plugins.json`；`make:plugin promo` 生成的骨架通过 `go vet` |
| 运行时状态 | 冒烟结束后已停止进程并清理 `example/blog/runtime` 与临时构建产物 |

---

## 12. 第二轮：代表插件功能合并与实现

> 按第 6 节的品类矩阵，把同一品类下多个代表插件的重叠功能**去重合并**为一个 webmango 插件，并补齐第一轮未覆盖的高频品类。最终共 **13 个插件**（12 个功能插件 + `demo`），全部接入博客示例。代码位于 `go/example/blog/plugin/<name>/`。

### 12.1 合并映射总表

| 品类 | 代表插件（来源） | 合并后的插件 | 合并实现的能力 | 未纳入本期 |
| --- | --- | --- | --- | --- |
| SEO / 站点地图 | Yoast SEO、Rank Math、AIOSEO（WordPress）；Redirection；Halo plugin-sitemap；Spatie laravel-sitemap | `seo` | meta/OG/canonical 注入、JSON-LD 结构化数据、精确路径 301、404 noindex、sitemap.xml、robots.txt | 关键词分析、内链建议、面包屑 UI |
| 缓存 / 性能 | LiteSpeed Cache、WP Super Cache、WP-Optimize、Autoptimize（WordPress）；Halo plugin-cdn-cache | `cache` | GET 前缀 TTL 缓存、`X-Cache`、ETag + 304、`cache.purge` 动作/接口、统计接口、对象淘汰 | 前端资源压缩/合并、CDN 厂商 API 刷新 |
| 表单 / 反垃圾 | Contact Form 7、WPForms、Akismet（WordPress）；YznCMS 自定义表单、ThinkCMF 自定义表单 | `forms` | 表单定义、必填/邮箱/长度校验、蜜罐、IP 限流、提交记录查询、提交钩子 | 可视化表单设计器、邮件通知、CAPTCHA |
| 安全 | Wordfence、Really Simple Security、Limit Login Attempts（WordPress）；YznCMS 频率限制/智能验证码 | `security` | 安全响应头、按路径前缀的 IP 滑动窗口限流（429 + Retry-After）、限流钩子 | WAF/恶意文件扫描、验证码、IP 黑名单 |
| 备份 / 迁移 | UpdraftPlus、All-in-One WP Migration、Duplicator、BackWPup（WordPress）；Spatie laravel-backup；YznCMS 数据库备份 | `backup` | 快照生成/列表/下载/非法文件名校验/保留清理、`backup.restore` 恢复过滤器、大小上限 | 定时备份计划、远程对象存储上传（已有 `backup.created` 钩子可接） |
| 对象存储 / 媒体库 | ThinkCMF 阿里云 OSS；YznCMS 七牛/OSS/COS；Halo alioss/s3；Spatie medialibrary；Intervention Image | `storage` | `local` + `s3`（S3 兼容 SigV4：OSS/COS/Kodo/MinIO）驱动、上传/列表/读取/删除、扩展名/大小/key 校验、公共 URL/代理 | 图片缩放/水印/WebP（Intervention Image 等价物） |
| 搜索 | Laravel Scout；WordPress 站内搜索；YznCMS Xunsearch/Meilisearch；王.market 站内搜索 | `search` | 内存倒排索引（英文单词+前缀、中文单字+二元组）、BM25 风格打分、标题/标签加权、摘要、建议词、事件/动作触发的延迟重建 | 分布式索引（Meilisearch/ES）、同义词、拼写纠错 |
| 统计 / 分析 | Site Kit、MonsterInsights（WordPress）；Halo plugin-umami；YznCMS 蜘蛛访问统计/百度统计 | `stats` | 请求量、状态码分布、按天/按路径 Top、独立 IP、爬虫识别（Googlebot/Baiduspider/Bingbot/GPTBot/ClaudeBot 等）、PV 上报、总览接口 | 前端脚本、留存/漏斗、多 worker 聚合 |
| 用户 / 权限 / 登录 | webman 用户模块；Laravel Sanctum、Spatie Permission、Socialite；Two Factor；YznCMS 第三方登录/VIP/2FA | `users` | 注册/登录/退出、PBKDF2 密码、Bearer Token、角色-权限 RBAC（`*`/前缀通配）、TOTP 2FA、通用 OAuth2（授权码+state）、可复用鉴权中间件 | 邮箱验证/找回密码、VIP/积分、图形验证码、用户持久化 |
| 多语言 | Polylang、WPML（WordPress）；Spatie translatable；DoraCMS i18n；YznCMS 多语言 | `i18n` | `?lang=`/Cookie/`Accept-Language` 协商、`Content-Language`、消息目录（设置 + `lang/*.json`）、回退默认语言、翻译助手 | 内容字段多语言、URL 前缀路由、翻译管理 UI |
| AI 内容 / 助手 | webman AI 助手；YznCMS AI 摘要/内容创作/AI 后台助手；DoraCMS AI 内容发布；王.market AI 发文章；WordPress 7.0 AI Client | `ai` | 兼容 OpenAI Chat Completions 的对话与摘要接口、模型/温度/上限设置、上游错误映射、密钥为空自动禁用 | 流式 SSE、多模型路由、向量知识库、文章自动摘要任务 |
| 后台 / 插件市场 | webman pluginStore、kyl_admin；Halo 控制台插件管理；MCMS MStore/MCode；Filament、webman-admin | `admin`（+ 已有 `make:*` 脚手架） | `/admin` 卡片式插件控制台（查看/启停）、插件列表/总览/启停/设置 API、设置脱敏、状态回写 `runtime/plugins.json` | 设置表单页、搜索筛选、市场下载/在线安装、代码生成 UI |

未实现品类：支付/电商（WooCommerce、Stripe/Cashier、YznCMS 支付）、评论/社区（Quanzi、YznBBS、官网评论）、邮件 SMTP、队列/定时任务 UI、图片处理、全文索引外置。

### 12.2 对第一轮 5 个插件的增强

| 插件 | 新增能力 | 设置 / 端点 / 钩子 |
| --- | --- | --- |
| `seo` | ① JSON-LD 结构化数据：默认输出 `WebSite`（name/url），可通过 `seo.schema` 过滤器追加 `Article` 等；② 精确路径 301 重定向（仅 GET/HEAD，键自动规整为 `/path`）；③ 404 响应加 `X-Robots-Tag: noindex`（错误返回与直接 404 都覆盖） | 新增设置 `structured_data: true`、`redirects: {}`、`noindex_on_404: true`；新增过滤器 `seo.schema`（value `[]webman.M`，args `c, meta`） |
| `cache` | ① 缓存条目保存 ETag（优先沿用 handler 设置的 ETag，否则取正文 SHA-1，格式 `"hex"`）；② 命中时 `If-None-Match` 匹配返回 `304 Not Modified`（支持 `*`、逗号列表、`W/` 弱校验），不传正文；③ purge 后旧 ETag 重新 MISS | 无新增设置；响应新增 `ETag` 头；命中且条件成立时状态码 304、`X-Cache: HIT` |
| `backup` | ① 新增恢复端点：读取并校验快照（JSON 对象），依次执行 `backup.restore` 过滤器链；任一过滤器返回非 nil error 则 400 且不触发完成动作；② 主应用注册 `backup.restore`：把快照 `articles.items` 通过 `ArticleService.ReplaceAll` 写回，触发 `cache.purge` 与 `search.reindex` | 新增 `POST /api/backup/restore/{name}`；过滤器 `backup.restore`（value `error(nil)`，args `data webman.M, c`）；动作 `backup.restored`（`file, data, c`） |

### 12.3 新增 7 个插件

#### `i18n`（多语言，Priority 4）

- 设置：`default_locale`、`supported_locales`、`cookie`（默认 `locale`）、`lang_dir`（默认 `lang`，读取 `<root>/lang/<locale>.json` 并覆盖设置中的同名键）、`messages`（`locale → key → text`）。
- 协商顺序：`?lang=`（命中即写入 Cookie）→ Cookie → `Accept-Language`（按 q 值降序）→ 默认语言；支持 `en-US → en`、`zh → zh-CN` 等前缀/主语言匹配。
- 中间件：写入上下文 `i18n.locale` 与响应头 `Content-Language`（位于 cache 外层，保证缓存命中响应同样带正确语言头）。
- 端点：`GET /api/i18n/locales`、`GET /api/i18n/messages/{locale}`（与默认语言合并回退，未知语言 404）、`GET /api/i18n/translate?key=&lang=`。
- 助手：`i18n.Translate(c, key, args...)` 按当前请求语言翻译并支持 `fmt.Sprintf` 参数；`*i18n.Manager` 注册到容器，可 `Resolve` 后 `SetMessage` 运行期追加。

#### `stats`（访问统计，Priority 3）

- 中间件（位于 cache 外层，缓存命中同样计数）记录：总请求数、状态码分类（1xx–5xx，优先取错误返回的 `*HTTPError.Status`）、按天、按路径（Top 10，最多 500 个路径）、独立 IP（最多 5000）、爬虫/人类请求、PV 与来源页 Top。
- `DetectBot(ua)`：识别 googlebot、bingbot、baiduspider、sogou、yandexbot、bytespider、gptbot、claudebot、perplexitybot、ccbot、applebot、duckduckbot、semrushbot、ahrefsbot、facebookexternalhit，其它含 `bot/spider/crawler/slurp` 归为 `other-bot`。
- 端点：`GET /api/stats/overview`（`admin_token`；返回 `started_at/uptime_seconds/total_requests/by_status_class/by_day/today_requests/top_paths/bots{total,human_requests,by_name}/unique_ips/pageviews/top_pageviews/top_referrers`）、`POST /api/stats/pageview`（公开，JSON 或表单 `path`/`referrer`，爬虫与忽略前缀不计）。
- 设置：`admin_token`、`ignore_prefixes`（默认 `["/api/stats"]`）、`max_paths`、`max_unique_ips`；`*stats.Manager.Overview()` 供 `admin` 插件总览汇总。

#### `search`（全文搜索，Priority 50）

- 文档来源：`search.documents` 过滤器（value `[]webman.M`，元素键 `id/title/content/url/tags`）；索引懒构建，`search.reindex` 动作与 `reindex_events` 配置的事件（示例：`article.created`、`article.deleted`）仅标记 dirty，下次搜索自动重建。
- 分词与打分：英文/数字转小写单词并索引 3 字符以上前缀（`web`、`webma` 可命中 `webman`）；连续汉字索引单字 + 二元组；字段权重 标题 3 / 标签 2 / 正文 1；BM25 风格 TF 饱和 + IDF；完整查询串出现在标题/标签/正文分别 +6/+3/+2；得分降序、同分按 ID。
- 端点：`GET /api/search?q=&limit=10`（返回 `query/total/items[{id,title,url,snippet,score}]/took_ms`，摘要围绕命中位置截取 80 字并加省略号）、`GET /api/search/suggest?q=&limit=5`、`POST /api/search/reindex` 与 `GET /api/search/status`（`admin_token`，状态含 documents/tokens/dirty/avg_length/indexed_at）。
- 示例接入：`main.go` 注册 `search.documents` 返回全部文章（`summary + content`、标题、`/api/articles/{id}/view`、tags）。

#### `storage`（对象存储与媒体库，Priority 60）

- 驱动接口 `Driver`：`Put/Get/Delete/List/PublicURL/Name`；内置 `local` 与 `s3`。
  - `local`：根目录 `runtime/storage`（可配 `local.dir`），`PublicURL = local.public_base_url + "/" + escaped key`（默认 `/storage/...`）。
  - `s3`：S3 兼容协议 + AWS Signature V4（`host;x-amz-content-sha256;x-amz-date`，PUT/GET/DELETE/ListObjectsV2），适用于 AWS S3、阿里云 OSS、腾讯云 COS、七牛 Kodo、MinIO；配置 `endpoint/region/bucket/access_key/secret_key/path_style/public_base_url`；`public_base_url` 非空时上传响应直接返回 CDN 风格 URL，否则通过 `/storage/{key}` 代理读取；配置缺失时启动失败。
- 端点：`POST /api/storage/upload`（multipart 字段 `file`，可选 `key`/`content_type`；`max_bytes` 默认 5MB，`allowed_extensions` 为空表示不限；自动 key 形如 `uploads/YYYYMM/YYYYMMDD-HHMMSS-<8hex>.<ext>`，自定义 key 会规整并拒绝路径穿越/控制字符；响应含 `key/url/size/sha256/content_type/driver`）、`GET /api/storage/files?prefix=`、`DELETE /api/storage/files/{key:*}`、`GET /storage/{key:*}`（`Cache-Control: public, max-age=31536000, immutable`、`X-Storage-Driver`）。
- 三个管理端点均要求 `admin_token`。

#### `users`（用户、权限、2FA、OAuth，Priority 80）

- 存储与密码：内存存储（每 worker），`seed_users` 启动时预置用户；密码 PBKDF2-HMAC-SHA256（50,000 次迭代、16 字节随机盐、`crypto/subtle` 常量时间比较）；登录/注册成功签发 32 字节随机 Bearer Token（服务端只存 SHA-256 哈希，TTL `token_ttl_hours` 默认 24h）。
- RBAC：`roles` 设置（默认 `admin: ["*"]`、`editor: [articles.read, articles.write, users.view]`、`user: []`）；权限匹配支持 `*`、精确值、前缀通配 `articles.*`；角色变更对已签发 Token 立即生效（每次请求读取当前用户快照）。
- 端点：
  - 公开：`POST /api/users/register`（`allow_register`、`min_password_length`、`default_role`）、`POST /api/users/login`（开启 2FA 后必须带 `totp`）、`GET/POST /api/users/oauth/{provider}` 与 `/callback`。
  - 登录（Bearer）：`GET /api/users/me`、`POST /api/users/logout`（吊销当前 Token）、`POST /api/users/2fa/setup|enable|disable`。
  - 权限 `users.manage`：`GET /api/users`、`GET /api/users/rbac`、`POST /api/users/{id}/roles`（`{"roles":["editor"]}`，未知角色 400）。
- 2FA：TOTP（RFC 6238，HMAC-SHA1、6 位、30 秒，允许 ±1 步）；`setup` 生成 pending 密钥并返回 `secret` 与 `otpauth://` 地址，`enable` 校验后生效，`disable` 校验后关闭；实现通过 RFC 6238 测试向量（`287082`）。
- OAuth2（通用授权码模式）：`oauth_providers.<name>` 配置 `authorize_url/token_url/userinfo_url/client_id/client_secret/redirect_uri/scopes/user_id_field/name_field/email_field`（字段支持 `data.id` 点分路径，支持数字 ID）；state 随机 32 hex、10 分钟过期、一次性消费；服务端 `POST` 换 token（表单）→ `GET` 拉取用户信息（Bearer）→ 按 `provider+uid` 查找 / 按邮箱关联 / 新建用户并签发 Token；回调返回 JSON `{provider, user, token, ...}`，上游错误映射 502（带 `upstream_status`）。
- 可复用中间件：`mgr.Authenticate()`（解析 Bearer 并写入上下文 `users.user`）、`mgr.RequirePermission("articles.write")`，示例测试演示了在应用自定义路由上组合使用。

#### `ai`（AI 内容助手，Priority 70）

- 设置：`base_url`（默认 `https://api.openai.com/v1`，任何 OpenAI 兼容网关/本地 Ollama 均可）、`api_key`（为空则禁用）、`model`（默认 `gpt-4o-mini`）、`timeout_seconds`、`max_tokens`、`temperature`、`system_prompt`、`summary_system_prompt`、`max_input_chars`（默认 20000）、`admin_token`。
- 端点（均需 `admin_token`）：`GET /api/ai/status`（`configured/base_url/model/api_key_set`，不返回密钥）、`POST /api/ai/chat`（`messages` 必填，角色限 system/user/assistant，可带 `system/model/temperature/max_tokens`；无 system 消息时自动补 `system_prompt`）、`POST /api/ai/summarize`（`text` 上限 50000 字，`max_words` 限 20–500，注入摘要提示词）。
- 错误处理：未配置密钥 503；上游非 2xx 映射 502 并记录日志、返回 `upstream_status`；网络/解析错误同样 502，不泄漏密钥。

#### `admin`（管理后台与插件市场风格控制台，Priority 90）

- 端点：
  - `GET /api/admin/overview`：应用名、框架版本、debug、插件统计（total/enabled/installed）、可选 `services`（从容器读取 `plugin.stats` 的 `Overview()` 与 `plugin.search` 的 `Status()`）。
  - `GET /api/admin/plugins`：全部插件（name/title/version/description/author/homepage/tags/priority/enabled/loaded/installed/reason/settings）；设置脱敏——键名含 `token/secret/password/api_key/access_key/private` 的值替换为 `***`（递归处理嵌套 map 与数组，如 `seed_users[].password`）。
  - `POST /api/admin/plugins/{name}/enable|disable`、`PUT /api/admin/plugins/{name}/settings`（JSON 对象，`null` 表示删除该覆盖键；为尚无状态记录的插件写入设置时保留其当前启用状态）。
  - `GET /admin?token=...`：服务端渲染的卡片式控制台（内联 CSS，无 JS），展示标题、启用数量、每个插件的标签/版本/优先级/描述/状态与启停按钮，所有动态内容 HTML 转义；`POST /admin/plugins/{name}/toggle` 切换持久化启用状态后 303 跳回。
- 状态写入：`webman.LoadPluginState(a.RuntimeDir())` / `SavePluginState`，进程内加锁；切换基于持久化状态计算目标值（同一进程连续切换也正确）；修改后提示 `reload`/`restart` 生效。
- 鉴权：`?token=`、`X-Admin-Token`、`Authorization: Bearer` 均可（常量时间比较）；未配置 `admin_token` 时后台页面与 API 一律 403。

### 12.4 钩子与容器服务总表

| 类型 | 名称 | 提供方 | 值 / 参数 |
| --- | --- | --- | --- |
| Filter | `seo.meta` | seo | value `webman.M`，args `*Context` |
| Filter | `seo.schema` | seo（新增） | value `[]webman.M`，args `*Context, meta` |
| Filter | `seo.head` | seo | value `string`，args `*Context` |
| Filter | `seo.sitemap` | seo | value `[]webman.M`，args `*Context` |
| Action | `seo.sitemap.generated` | seo | `(count int)` |
| Action | `cache.purge` | cache | 任意原因参数 |
| Action | `form.submitted` / Event `form.submitted` | forms | `(webman.M{form,id,data,ip}, *Context)` |
| Action | `security.rate_limited` | security | `(*Context, prefix, ip)` |
| Filter | `backup.collect` | backup | value `webman.M`，args `*Context` |
| Filter | `backup.restore` | backup（新增） | value `error(nil)`，args `(data webman.M, *Context)` |
| Action | `backup.created` / `backup.restored` | backup | `(file, bytes, *Context)` / `(file, data, *Context)` |
| Action + Event | `user.registered` / `user.login` | users（新增） | `(webman.M{user_id,email}, *Context)` |
| Action + Event | `user.oauth` | users（新增） | `(webman.M{user_id,email,provider,via}, *Context)` |
| Filter | `search.documents` | search（新增） | value `[]webman.M`，args `*Context` |
| Action | `search.reindex` | search（新增） | 无参数（使索引过期） |

容器实例（`app.Container().Get("plugin.<name>")`）：`cache`（`*cache.Store`，`Purge()/Stats()`）、`stats`（`*stats.Manager`，`Overview()`、`RecordPageview`、`DetectBot`）、`search`（`*search.Manager`，`Reindex/Search/Suggest/Status`）、`storage`（`*storage.Manager`，`Driver()`）、`ai`（`*ai.Client`，`Chat/Summarize/Enabled`）、`i18n`（`*i18n.Manager`，`T/Catalog/SetMessage`）、`users`（`*users.Manager`，`Authenticate/RequirePermission`）、`forms`（内部 manager）；`cache.Store`、`i18n.Manager`、`search.Manager`、`storage.Manager`、`ai.Client`、`stats.Manager`、`users.Manager` 也通过 `webman.Set` 注册为类型化单例，可 `webman.Resolve[*T]()`。

### 12.5 插件加载与中间件顺序（最终）

按 `Priority` 升序：`security(1)` → `stats(3)` → `i18n(4)` → `cache(5)` → `demo(10)` → `seo(20)` → `forms(30)` → `backup(40)` → `search(50)` → `storage(60)` → `ai(70)` → `users(80)` → `admin(90)`。

- `security` 最外层：缓存命中/限流响应也带安全头；
- `stats`、`i18n` 位于 `cache` 外层：缓存命中仍计入统计，且每个请求按自身协商语言设置 `Content-Language`（缓存正文目前与语言无关）；
- `seo` 在 `cache` 内层：首次响应注入 SEO head/JSON-LD 后再被缓存；
- `demo`/`forms`/`backup`/`search`/`storage`/`ai`/`users`/`admin` 无全局中间件或只注册路由。

### 12.6 示例应用接入与配置摘要

- `main.go`：匿名导入 13 个插件；注册钩子 `seo.sitemap`（文章 URL）、`backup.collect`（文章数据）、`backup.restore`（`ReplaceAll` 写回文章并触发 `cache.purge` + `search.reindex`）、`search.documents`（文章文档）。
- `ArticleService.ReplaceAll`：按 ID 整体替换文章（无 ID 自动分配，ID 冲突以导入数据为准）。
- `ArticleController.Store/Delete`：变更后 `DoAction("cache.purge")`，删除时额外 `Events().Emit("article.deleted", id)`（触发 search 延迟重建）。
- `config/app.yaml` 的 `plugins` 列出全部 13 个插件；`config/plugins.yaml` 提供演示令牌与示例数据（仅本地演示）：
  - `cache/forms/backup/search/stats/storage/ai/admin` 的 `admin_token`：`demo-cache-token`、`demo-forms-token`、`demo-backup-token`、`demo-search-token`、`demo-stats-token`、`demo-storage-token`、`demo-ai-token`、`demo-admin-token`；
  - `users`：`seed_users` 预置 `admin@example.com / demo-admin-pass`（admin 角色），角色表 `admin/editor/user`；
  - `storage`：`local` 驱动（`runtime/storage`，`/storage` 公共前缀，允许 txt/json/md/csv/图片/pdf）；
  - `search`：`reindex_events: [article.created, article.deleted]`；
  - `stats`：忽略 `/api/stats`、`/api/admin`、`/static`；
  - `i18n`：`zh-CN`、`en` 与示例消息；`ai`：`api_key: ""`（禁用，可改为 `${OPENAI_API_KEY:}`）。

### 12.7 快速体验（PowerShell / curl.exe 摘要）

```powershell
cd go\example\blog
go build -o blog.exe .
.\blog.exe start -d
.\blog.exe plugin:list                       # 13 个插件

# SEO + 缓存 + ETag + 多语言
curl.exe -i http://127.0.0.1:8787/           # 第 1 次 X-Cache: MISS / ETag，第 2 次 HIT
curl.exe -i -H "If-None-Match: `"<上面的 ETag>`"" http://127.0.0.1:8787/   # 304
curl.exe -i "http://127.0.0.1:8787/?lang=en" # Content-Language: en + Set-Cookie: locale=en
curl.exe "http://127.0.0.1:8787/api/i18n/translate?key=greeting&lang=en"
curl.exe http://127.0.0.1:8787/sitemap.xml

# 搜索（分词、摘要、建议）
curl.exe "http://127.0.0.1:8787/api/search?q=webman&limit=3"
curl.exe -X POST -H "X-Admin-Token: demo-search-token" http://127.0.0.1:8787/api/search/reindex

# 用户 / RBAC / 2FA
$body = '{"email":"admin@example.com","password":"demo-admin-pass"}'
[IO.File]::WriteAllText("$env:TEMP\login.json", $body, (New-Object System.Text.UTF8Encoding($false)))
$login = curl.exe -sS -X POST -H "Content-Type: application/json" --data-binary "@$env:TEMP\login.json" http://127.0.0.1:8787/api/users/login | ConvertFrom-Json
$tok = $login.data.token
curl.exe -H "Authorization: Bearer $tok" http://127.0.0.1:8787/api/users/me
curl.exe -H "Authorization: Bearer $tok" http://127.0.0.1:8787/api/users/rbac

# 对象存储
curl.exe -X POST -H "X-Admin-Token: demo-storage-token" -F "file=@README.md" -F "key=docs/readme.md" http://127.0.0.1:8787/api/storage/upload
curl.exe http://127.0.0.1:8787/storage/docs/readme.md

# 统计 / 备份恢复 / AI / 管理后台
curl.exe -H "X-Admin-Token: demo-stats-token" http://127.0.0.1:8787/api/stats/overview
curl.exe -X POST -H "X-Admin-Token: demo-backup-token" http://127.0.0.1:8787/api/backup/snapshot
curl.exe -H "X-Admin-Token: demo-admin-token" http://127.0.0.1:8787/api/admin/plugins
start "http://127.0.0.1:8787/admin?token=demo-admin-token"   # 卡片式插件控制台
```

> 说明：PowerShell 5.1 向原生 exe 传带引号的 JSON 参数会被破坏，脚本中统一用无 BOM 的 UTF-8 文件 + `--data-binary "@file"`；`If-None-Match` 的引号在 PowerShell 中需反引号转义。后台令牌出现在 URL/命令里仅用于本地演示。

### 12.8 第二轮验证记录（2026-12-20）

| 项目 | 结果 |
| --- | --- |
| `gofmt -l .` / `go vet ./...` / `go build ./...` | 无输出 / 通过 / 通过 |
| `go test ./... -count=1` | 全部通过：`webman`、`hooks`、`event` 以及 `admin`、`ai`、`backup`、`cache`、`forms`、`i18n`、`search`、`security`、`seo`、`stats`、`storage`、`users` 12 个插件测试包 |
| 规模 | 框架 6,255 行（webman 6,112 + hooks 143）；示例 5,612 行（blog 685 + 插件 4,927）；测试 5,660 行（webman 2,991 + hooks 94 + 插件 2,575） |
| 新增测试要点 | seo：重定向/JSON-LD/seo.schema/404 noindex/关闭开关；cache：ETag 304（W/ 与列表）/不匹配 200/purge 后 MISS；backup：恢复成功/过滤器报错/损坏文件/不存在/非法名；i18n：q 值协商/Cookie/`?lang=` 与 Set-Cookie/文件语言包/回退/动态翻译；stats：请求与爬虫计数/404 分类/PV 与来源/忽略前缀/未配置禁用；search：中英文与排序/摘要/前缀/limit/total/事件与动作重建/空索引/管理鉴权；storage：local 上传/中文 key/扩展名与大小与穿越校验/列表/读取/删除，S3 假服务 SigV4 头/PUT/ListObjectsV2/代理读取/删除/public_base_url/配置校验；users：注册登录/RBAC 通配与角色动态生效/logout 吊销/关闭注册/2FA 全流程与 RFC 6238 向量/OAuth 假 IdP（state 一次性、复用账号、上游 502）；ai：假 OpenAI 服务（system 注入、模型温度透传、摘要提示词、502、503、密钥不泄漏）；admin：脱敏（嵌套/数组）/启停/设置写入与保留启用/HTML 转义/toggle 303/未配置禁用/总览服务汇总 |
| 真实进程冒烟（`blog.exe start -d` + `curl.exe`/`Invoke-WebRequest`） | `plugin:list` 13 个插件按优先级排序；`GET /` MISS→HIT，带 `Content-Language: zh-CN`、ETag、安全头与注入的 SEO meta；带 `If-None-Match` 返回 304 且 `X-Cache: HIT`；`/?lang=en` 返回 `Content-Language: en` 并写入 Cookie；`/api/i18n/translate?key=greeting&lang=en` → Hello；`/api/search?q=webman` 命中全部文章、`q=缓存` 命中文章、suggest 正常、reindex 返回 documents=25 tokens=115；文章 #26 创建后搜索可命中（1 条），快照恢复后文章总数回到 25 且搜索为 0 条；`/api/users/login` 管理员成功、`/api/users/me` 与 `/api/users/rbac` 正常（`user: []`）；存储上传 `docs/demo.txt` 201、`/storage/docs/demo.txt` 读取 200、列表 1 条、删除 200；统计总览记录到 Googlebot 1 次、PV 1 次、404 分类；`/api/ai/status` configured=false、chat 返回 503；`/admin?token=...` 200 且页面含插件卡片；`/api/admin/plugins` 与 `/api/admin/overview` 正常（服务汇总含 search 索引状态） |
| 运行时状态 | 冒烟后已停止进程并清理 `example/blog/runtime` 与临时构建产物，无残留监听/进程 |

**第二轮口径提醒**：`storage` 的 S3 驱动、`ai` 与 OAuth 的外部调用使用本地假服务（httptest）验证协议与错误处理，未连接真实云厂商/模型账号；`users`、`search`、`stats` 等内存数据仍是单 worker 视图；未实现项见 12.1 最后一列与第 10 节。
