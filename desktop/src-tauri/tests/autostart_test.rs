//! 「托盘常驻、通知与开机自启」：开机自启的命令行和启动项。

use std::path::Path;

use im_desktop::plugins::autostart::{command_line, points_to, FLAG};

#[test]
fn autostart_command_line_points_to_this_program() {
    let exe = Path::new(r"C:\Program Files\IM Workbench\im-desktop.exe");
    let cmd = command_line(exe);
    assert_eq!(cmd, format!("\"{}\" {FLAG}", exe.display()));
    assert!(points_to(&cmd, exe));
    assert!(points_to(&cmd.to_uppercase(), exe), "路径不分大小写");
    assert!(!points_to(r#""D:\old\im-desktop.exe" --autostart"#, exe), "换了安装位置算没开");
    assert!(points_to(r"C:\IM\im-desktop.exe --autostart", Path::new(r"C:\IM\im-desktop.exe")));
}

/// 读写启动项：只在 CI（windows-latest）上跑，用单独的测试键，不碰真正的启动项；
/// 开发机上跳过，免得改动开发者的注册表。
#[cfg(windows)]
#[test]
fn registry_value_roundtrip_on_ci() {
    use im_desktop::plugins::autostart::{delete, get, set};
    if std::env::var_os("CI").is_none() {
        eprintln!("不在 CI 上，跳过注册表读写");
        return;
    }
    let key = r"Software\IMWorkbenchTest\Run";
    let name = "roundtrip";
    delete(key, name).unwrap();
    assert_eq!(get(key, name).unwrap(), None);
    set(key, name, r#""C:\路径 有空格\im.exe" --autostart"#).unwrap();
    assert_eq!(get(key, name).unwrap().as_deref(), Some(r#""C:\路径 有空格\im.exe" --autostart"#));
    delete(key, name).unwrap();
    delete(key, name).unwrap();
    assert_eq!(get(key, name).unwrap(), None);
}
