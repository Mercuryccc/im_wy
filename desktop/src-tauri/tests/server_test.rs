//! 「安装包、自动更新与下载页」：服务器地址、版本号、只运行一个程序。

use im_desktop::plugins::server::normalize;

#[test]
fn 服务器地址只收_https_主机和端口() {
    for (raw, want) in [
        (" https://IM.local/ ", "https://im.local"),
        ("https://192.0.2.10:8443", "https://192.0.2.10:8443"),
        ("http://localhost:8080", "http://localhost:8080"),
        ("http://127.0.0.1", "http://127.0.0.1"),
    ] {
        assert_eq!(normalize(raw).as_deref(), Some(want), "{raw}");
    }
    for bad in [
        "", "im.local", "http://im.local", "ftp://im.local", "https://", "https://im.local/path", "https://im.local?x=1",
        "https://user:pw@im.local", "https://im.local:", "https://im.local:0", "https://im.local:99999", "https://im.local:+80",
        "https://im local", "https://im.local\";alert(1)//", "https://[2001:db8::1]:8443", "https://[2001:db8::1]", "http://[::1]:8080", "https://localhost@im.local",
    ] {
        assert_eq!(normalize(bad), None, "{bad}");
    }
}

#[test]
fn 页面只能连自己和配置的服务器() {
    use im_desktop::plugins::server::{allow, init_script};
    let conf: serde_json::Value = serde_json::from_str(include_str!("../tauri.conf.json")).unwrap();
    let mut csp = serde_json::from_value(conf["app"]["security"]["csp"].clone()).unwrap();
    allow(&mut csp, "https://im.local:8443");
    let text = csp.unwrap().to_string();
    let connect = text.split(';').map(str::trim).find(|d| d.starts_with("connect-src")).unwrap();
    assert_eq!(connect, "connect-src 'self' blob: ipc: http://ipc.localhost https://im.local:8443 wss://im.local:8443");
    assert!(text.contains("img-src 'self' blob: data: https://im.local:8443"), "{text}");
    assert_eq!(init_script(Some("https://im.local")), r#"window.__IM_SERVER__ = "https://im.local";"#);
    assert_eq!(init_script(None), "");
}

/// 版本号写在三处（前端显示和上报、安装包、程序），必须一致：升级和最低版本都按它判断。
#[test]
fn 版本号三处一致() {
    let version = |text: &str| serde_json::from_str::<serde_json::Value>(text).unwrap()["version"].as_str().unwrap().to_owned();
    let program = env!("CARGO_PKG_VERSION");
    assert_eq!(version(include_str!("../tauri.conf.json")), program, "tauri.conf.json");
    assert_eq!(version(include_str!("../../../web/apps/client/package.json")), program, "web/apps/client/package.json");
}

#[cfg(windows)]
#[test]
fn 第二个程序占不到名字_并能通知第一个() {
    use im_desktop::plugins::instance::claim;
    let name = format!(r"Local\IMWorkbench.test.{}", std::process::id());
    let first = claim(&name, true).unwrap().expect("第一个");
    assert!(!first.wait(0), "还没有人通知");
    assert!(claim(&name, false).unwrap().is_none());
    assert!(!first.wait(0), "开机自启碰上已经开着的，不通知");
    assert!(claim(&name, true).unwrap().is_none());
    assert!(first.wait(1000));
    assert!(!first.wait(0), "一次通知只唤醒一次");
    drop(first);
    assert!(claim(&name, true).unwrap().is_some(), "退出后名字空出来");
}

/// 以管理员身份运行时建的事件，普通权限的程序可能打不开：也算已经在运行，不能再起一个。
#[cfg(windows)]
#[test]
fn 名字被占着但没有权限打开时_算已经在运行() {
    use im_desktop::plugins::instance::{claim, event};
    let name = format!(r"Local\IMWorkbench.test.denied.{}", std::process::id());
    // 空的权限表：谁都打不开
    let _first = event(&name, "D:P").unwrap();
    assert!(claim(&name, true).unwrap().is_none());
}

/// 正式用的权限：普通用户能等、能通知，不能做别的。
#[cfg(windows)]
#[test]
fn 登录的用户都能通知已经开着的程序() {
    use im_desktop::plugins::instance::{claim, event, USERS};
    let name = format!(r"Local\IMWorkbench.test.user.{}", std::process::id());
    // 去掉系统和管理员两项，只留给登录用户的那一项
    let (first, _) = event(&name, USERS).unwrap();
    assert!(claim(&name, true).unwrap().is_none());
    assert!(first.wait(1000), "通知到了");
}
