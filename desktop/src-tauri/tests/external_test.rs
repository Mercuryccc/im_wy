//! 「工作台 · 工作台页」：用系统默认浏览器打开网址前的校验。只测校验，不会真的打开浏览器。

use im_desktop::plugins::external::{allowed, checked, MAX_LEN};

fn rejected(why: &str, urls: &[&str]) {
    for url in urls {
        assert!(checked(url).is_err(), "{why}：不该放行 {url:?}");
    }
}

#[test]
fn opens_http_and_https_as_reparsed() {
    let same = [
        "https://im.example/sso/workbench?code=wl_3q2Zk8-_x&app_id=5",
        "http://sso.example:8080/a/b?q=1#top",
        "https://[fd00::1]/",
    ];
    for url in same {
        assert_eq!(checked(url).as_deref(), Ok(url));
    }
    // 交给系统的是解析后重新生成的地址，不是原文：引号、空格、反斜杠、中文都已转码或改写
    assert_eq!(checked("HTTPS://IM.Example").as_deref(), Ok("https://im.example/"));
    assert_eq!(
        checked(r#"https://im.example/a b?x=" --flag"#).as_deref(),
        Ok("https://im.example/a%20b?x=%22%20--flag")
    );
    assert_eq!(checked(r"https://im.example\..\x").as_deref(), Ok("https://im.example/x"));
    let chinese = checked("https://im.example/工作台").unwrap();
    assert!(chinese.is_ascii() && chinese.starts_with("https://im.example/%E5"), "{chinese}");
}

#[test]
fn rejects_other_protocols() {
    rejected("file 协议", &["file:///C:/docs/a.txt", "file://server/share/a.txt", "FILE:///C:/docs/a.txt"]);
    rejected("脚本", &["javascript:void(0)", "JavaScript://im.example/x", "data:text/plain,x"]);
    rejected("自定义协议", &["im-app:open", "mailto:a@im.example", "ftp://im.example/a", "tauri://localhost/"]);
}

#[test]
fn rejects_local_and_unc_paths() {
    rejected("本地路径", &[r"C:\docs\a.txt", "C:/docs/a.txt", "a.txt", r"..\a.txt", "/docs/a.txt"]);
    rejected("UNC 路径", &[r"\\server\share\a.txt", "//server/share/a.txt", r"\\?\C:\docs\a.txt"]);
}

#[test]
fn rejects_missing_host_and_credentials() {
    rejected("没有主机名", &["", " ", "https://", "https:", "http://?a=1", "https://:443/", "im.example"]);
    rejected("主机名不对", &["https://a b/", "https://im.example:99999/", "https://[::1/"]);
    rejected(
        "带用户名口令",
        &[
            "https://user@im.example/",
            "https://user:pw@im.example/",
            "https://:pw@im.example/",
            "https://im.example@other.example/",
        ],
    );
}

#[test]
fn rejects_control_characters() {
    // 换行和制表符解析器会悄悄去掉，要在解析前拒绝
    rejected(
        "控制字符",
        &[
            "https://im.example/\r\nx",
            "https://im.exa\tmple/",
            "https://im.example/\0",
            "\u{1}https://im.example/",
            "https://im.example/\u{7f}",
            "https://im.example/\u{85}",
        ],
    );
}

#[test]
fn rejects_too_long_before_and_after_encoding() {
    let base = "https://im.example/";
    let fits = format!("{base}{}", "a".repeat(MAX_LEN - base.len()));
    assert_eq!(checked(&fits).as_deref(), Ok(fits.as_str()));
    rejected("原文过长", &[&format!("{fits}a")]);
    // 原文没超，转码后超了：一个汉字 3 字节，转码后 9 个字符
    let chinese = format!("{base}{}", "台".repeat(400));
    assert!(chinese.len() < MAX_LEN);
    rejected("转码后过长", &[&chinese]);
}

/// 地址里可能有登录码：拒绝的原因里不带地址的任何部分。
#[test]
fn errors_never_contain_the_address() {
    let long = format!("https://im.example/?code=wl_secret{}", "a".repeat(MAX_LEN));
    for url in [
        "file:///wl_secret",
        "wl_secret",
        "https://wl_secret@im.example/",
        "https://im.example/wl_secret\n",
        "https://wl_secret:99999/",
        "https://?code=wl_secret",
        &long,
    ] {
        match checked(url) {
            Err(e) => assert!(!e.contains("wl_") && !e.contains("im.example"), "{e}"),
            Ok(_) => panic!("不该放行 {url:?}"),
        }
    }
}

#[test]
fn only_the_main_window_may_open() {
    assert!(allowed("main"));
    for label in ["capture-0", "traymenu", "notify", "", "Main", "main2"] {
        assert!(!allowed(label), "{label}");
    }
}
