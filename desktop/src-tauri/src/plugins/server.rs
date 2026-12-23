//! 桌面端连接哪台服务器（「安装包、自动更新与下载页」）。
//!
//! 地址由安装包写进注册表（HKLM\Software\IMWorkbench 的 ServerUrl），改地址要管理员重装；
//! 没有时用编译时的 IM_SERVER_URL。页面加载前注入 window.__IM_SERVER__，连接层据此拼接口和长连接的地址。
//! 开发时页面来自 Vite，由它代理到本机服务端，不注入。

use tauri::utils::config::Csp;

/// 安装包写的键（64 位）。
pub const KEY: &str = r"Software\IMWorkbench";
pub const VALUE: &str = "ServerUrl";

/// 整理成 `https://主机[:端口]`；不是这种地址时返回 None。
/// 只有本机可以用 http：令牌和密码不能明文过网线。
pub fn normalize(raw: &str) -> Option<String> {
    let url = raw.trim().trim_end_matches('/').to_ascii_lowercase();
    let (scheme, host) = url.split_once("://")?;
    let (name, port) = match host.strip_prefix('[') {
        Some(rest) => {
            let (addr, tail) = rest.split_once(']')?;
            addr.parse::<std::net::Ipv6Addr>().ok()?;
            (addr, if tail.is_empty() { None } else { Some(tail.strip_prefix(':')?) })
        }
        None => {
            let (name, port) = host.split_once(':').map_or((host, None), |(n, p)| (n, Some(p)));
            if name.is_empty() || !name.chars().all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '-')) {
                return None;
            }
            (name, port)
        }
    };
    if port.is_some_and(|p| !p.chars().all(|c| c.is_ascii_digit()) || p.parse::<u16>().map_or(true, |n| n == 0)) {
        return None;
    }
    let local = matches!(name, "localhost" | "127.0.0.1" | "::1");
    (scheme == "https" || scheme == "http" && local).then_some(url.clone())
}

/// 本机配置的服务器地址；没有配置或写得不对时是 None。
pub fn configured() -> Option<String> {
    #[cfg(windows)]
    let machine = super::autostart::get_machine(KEY, VALUE).unwrap_or_else(|e| {
        log::warn!("读服务器地址失败：{e}");
        None
    });
    #[cfg(not(windows))]
    let machine: Option<String> = None;
    let raw = machine.filter(|v| !v.trim().is_empty()).or_else(|| option_env!("IM_SERVER_URL").map(String::from))?;
    let url = normalize(&raw);
    if url.is_none() {
        log::error!("服务器地址不对：{raw}");
    }
    url
}

/// 页面的安全策略（tauri.conf.json 的 csp）只写了自己和 Tauri 的地址，运行时加上服务器：页面连不到别的地方。
pub fn allow(csp: &mut Option<Csp>, server: &str) {
    if let Some(Csp::DirectiveMap(map)) = csp {
        let connect = map.entry("connect-src".into()).or_default();
        connect.push(server);
        connect.push(server.replacen("http", "ws", 1));
        // 应用图标不用登录，<img> 直接取
        map.entry("img-src".into()).or_default().push(server);
    }
}

/// 页面脚本运行前执行的脚本。
pub fn init_script(server: Option<&str>) -> String {
    server.map(|url| format!("window.__IM_SERVER__ = {};", serde_json::Value::from(url))).unwrap_or_default()
}
