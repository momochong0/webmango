//! webmango-rust：用于和 Go 版 webmango 做量化对比的最小 Rust 对照实现。
//!
//! 对照范围（与 Go 示例应用 `example/blog` 的同名接口保持一致）：
//! - `GET  /api/ping`            JSON 健康检查
//! - `GET  /api/hello/{name}`    路由参数
//! - `GET  /api/articles`       常驻内存数据 + 查询参数 + JSON 列表
//! - `GET  /api/articles/{id}`  路由参数 + 404 错误
//! - `POST /api/articles`       请求体 JSON 反序列化 + 共享状态写入
//! - 全局 CORS 响应头（对应 Go 版全局中间件）
//! - Ctrl-C 优雅退出
//!
//! 没有实现（Go 版已实现）：多进程 supervisor、插件、DI 容器、Session、
//! 视图模板、静态文件、WebSocket、自定义进程、文件监控热重载、CLI 等。
//! 这正是两者开发成本差异的一部分。

use std::{
    env,
    net::SocketAddr,
    sync::{Arc, RwLock},
    time::{SystemTime, UNIX_EPOCH},
};

use axum::{
    extract::{Path, Query, State},
    http::{header, HeaderValue, StatusCode},
    middleware::{self, Next},
    response::{IntoResponse, Response},
    routing::get,
    Json, Router,
};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

#[derive(Clone)]
struct AppState {
    articles: Arc<RwLock<Vec<Article>>>,
}

#[derive(Clone, Serialize)]
struct Article {
    id: u64,
    title: String,
    summary: String,
    content: String,
    author: String,
    created_at: u64,
}

#[derive(Deserialize)]
struct ListQuery {
    page: Option<usize>,
    size: Option<usize>,
}

#[derive(Deserialize)]
struct CreateArticle {
    title: String,
    #[serde(default)]
    summary: String,
    #[serde(default)]
    content: String,
    #[serde(default)]
    author: String,
}

fn seed_state() -> AppState {
    let mut items = Vec::with_capacity(25);
    for id in (1..=25).rev() {
        items.push(Article {
            id,
            title: format!("webmango 示例文章 #{id}"),
            summary: format!("这是第 {id} 篇示例文章，用于演示路由、JSON 响应与常驻内存数据。"),
            content: format!("正文内容 {id}：webmango 是一个 webman 风格的常驻内存多进程框架。"),
            author: "webmango".to_string(),
            created_at: 1_700_000_000 + id,
        });
    }
    AppState {
        articles: Arc::new(RwLock::new(items)),
    }
}

fn ok(data: Value) -> Json<Value> {
    Json(json!({ "code": 0, "message": "ok", "data": data }))
}

fn error(status: StatusCode, message: &str) -> Response {
    (
        status,
        Json(json!({ "code": status.as_u16(), "message": message, "data": Value::Null })),
    )
        .into_response()
}

async fn ping() -> Json<Value> {
    let pid = std::process::id();
    let secs = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    let hostname = env::var("COMPUTERNAME")
        .or_else(|_| env::var("HOSTNAME"))
        .unwrap_or_else(|_| "unknown".to_string());
    Json(json!({
        "code": 0,
        "message": "pong",
        "data": {
            "time": secs,
            "pid": pid,
            "worker_id": 0,
            "worker_count": 1,
            "runtime": "rust",
            "hostname": hostname,
        }
    }))
}

async fn hello(Path(name): Path<String>) -> Json<Value> {
    Json(json!({
        "code": 0,
        "message": format!("hello {name}"),
        "data": { "name": name }
    }))
}

async fn articles_list(
    State(state): State<AppState>,
    Query(q): Query<ListQuery>,
) -> Json<Value> {
    let page = q.page.unwrap_or(1).max(1);
    let size = q.size.unwrap_or(10).clamp(1, 100);
    let guard = state.articles.read().unwrap();
    let total = guard.len();
    let start = (page - 1).saturating_mul(size);
    let items: Vec<Article> = if start >= total {
        Vec::new()
    } else {
        guard[start..(start + size).min(total)].to_vec()
    };
    ok(json!({ "items": items, "total": total, "page": page, "size": size }))
}

async fn article_show(State(state): State<AppState>, Path(id): Path<u64>) -> Response {
    let guard = state.articles.read().unwrap();
    match guard.iter().find(|a| a.id == id) {
        Some(article) => ok(json!({ "article": article })).into_response(),
        None => error(StatusCode::NOT_FOUND, "文章不存在"),
    }
}

async fn article_create(
    State(state): State<AppState>,
    Json(req): Json<CreateArticle>,
) -> Response {
    if req.title.trim().is_empty() {
        return error(StatusCode::BAD_REQUEST, "title 不能为空");
    }
    let mut guard = state.articles.write().unwrap();
    let id = guard.iter().map(|a| a.id).max().unwrap_or(0) + 1;
    let article = Article {
        id,
        title: req.title,
        summary: req.summary,
        content: req.content,
        author: if req.author.is_empty() {
            "anonymous".to_string()
        } else {
            req.author
        },
        created_at: SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs())
            .unwrap_or(0),
    };
    // 列表按最新在前展示
    guard.insert(0, article.clone());
    (StatusCode::CREATED, ok(json!(article))).into_response()
}

async fn fallback() -> Response {
    error(StatusCode::NOT_FOUND, "路由不存在")
}

/// 全局中间件：等价于 Go 版的 `middleware.global: [cors, access_log, static]` 中的 CORS 部分。
async fn cors_middleware(req: axum::extract::Request, next: Next) -> Response {
    let mut res = next.run(req).await;
    let headers = res.headers_mut();
    headers.insert(header::ACCESS_CONTROL_ALLOW_ORIGIN, HeaderValue::from_static("*"));
    headers.insert(header::VARY, HeaderValue::from_static("Origin"));
    res
}

#[tokio::main]
async fn main() {
    let listen = env::var("WEBMANGO_RUST_LISTEN").unwrap_or_else(|_| "127.0.0.1:8788".to_string());
    let state = seed_state();

    let app = Router::new()
        .route("/api/ping", get(ping))
        .route("/api/hello/{name}", get(hello))
        .route("/api/articles", get(articles_list).post(article_create))
        .route("/api/articles/{id}", get(article_show))
        .fallback(fallback)
        .layer(middleware::from_fn(cors_middleware))
        .with_state(state);

    let addr: SocketAddr = listen.parse().expect("WEBMANGO_RUST_LISTEN 不是合法的监听地址");
    let listener = tokio::net::TcpListener::bind(addr)
        .await
        .unwrap_or_else(|e| panic!("监听 {addr} 失败: {e}"));
    println!("webmango-rust 已监听 http://{addr} (pid={})", std::process::id());

    axum::serve(listener, app)
        .with_graceful_shutdown(async {
            let _ = tokio::signal::ctrl_c().await;
        })
        .await
        .expect("HTTP 服务异常退出");
}
